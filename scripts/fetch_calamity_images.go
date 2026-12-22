// fetch_calamity_images.go
// 从灾厄 wiki (calamitymod.wiki.gg) 抓取物品图标 URL，回填本地 items.image_url 列。
// 补上 fetch_images.go 覆盖不到的灾厄物品——原版脚本只从 terraria.wiki.gg 抓图，
// 灾厄物品在原版 wiki 里不存在，所以入库时 image_url 一直是空的。
//
// 用法：
//
//	$env:TERRARIA_DSN = "root:你的密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_calamity_images.go
//
// 设计要点：
//  1. 灾厄 wiki 没有 Items Cargo 表，改用 MediaWiki 的 imageinfo 按文件名直查
//     （已验证：titles=File:Ashes of Annihilation.png&prop=imageinfo&iiprop=url 能拿到 URL）
//  2. 两轮：先试 .png，查不到的再试 .gif（灾厄不少物品是 gif 动画）
//  3. 只 UPDATE image_url，不碰其他字段——可重复运行（幂等）
//  4. 带 User-Agent，否则 wiki.gg 返回 MWException
//  5. 只处理 source='calamity' 的物品，不误伤原版图
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	ciAPIURL    = "https://calamitymod.wiki.gg/api.php"
	ciUserAgent = "TerrariaHelper/0.1 (personal study project; contact: local)"
	ciBatchSize = 50 // MediaWiki 匿名查询 titles 上限
)

// ciItem 本地 items 表里待填图片的灾厄物品
type ciItem struct {
	ID   int
	Name string
}

// imageInfoResponse 对应 prop=imageinfo 的返回（formatversion=2）
type imageInfoResponse struct {
	Query struct {
		Pages []struct {
			Title     string `json:"title"`
			ImageInfo []struct {
				URL string `json:"url"`
			} `json:"imageinfo"`
		} `json:"pages"`
	} `json:"query"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("连接数据库失败:", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("数据库 Ping 失败:", err)
	}

	// 1. 读出所有还没有图片的灾厄物品
	items, err := loadCalamityItems(db)
	if err != nil {
		log.Fatal("读取 items 失败:", err)
	}
	fmt.Printf("待填图的灾厄物品：%d 个\n", len(items))
	if len(items) == 0 {
		fmt.Println("没有需要处理的记录，退出。")
		return
	}

	// 2. 两轮查询：先 .png，没查到的再 .gif
	imageURLs := make(map[string]string) // key: 物品名, value: 图片 URL
	client := &http.Client{Timeout: 30 * time.Second}
	fmt.Println("第一轮：查 .png")
	pngMissing := fetchByExt(client, items, ".png", imageURLs)
	if len(pngMissing) > 0 {
		fmt.Printf("第二轮：对 %d 个未命中的查 .gif\n", len(pngMissing))
		fetchByExt(client, pngMissing, ".gif", imageURLs)
	}

	// 3. 回填数据库
	stmt, err := db.Prepare("UPDATE items SET image_url = ? WHERE id = ?")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated, missing := 0, 0
	for _, it := range items {
		u, ok := imageURLs[it.Name]
		if !ok || u == "" {
			fmt.Printf("  [跳过] %-32s (灾厄 wiki 无对应图标)\n", it.Name)
			missing++
			continue
		}
		// 去掉 ?d6fa4f 这类版本号 query，静态图片直链不带也能访问
		if i := strings.Index(u, "?"); i >= 0 {
			u = u[:i]
		}
		if _, err := stmt.Exec(u, it.ID); err != nil {
			log.Printf("  [失败] %s: %v", it.Name, err)
			continue
		}
		updated++
	}
	fmt.Printf("\n完成：更新 %d 条，跳过 %d 条。\n", updated, missing)
	if missing > 0 {
		fmt.Println("提示：跳过的是灾厄 wiki 上找不到物品图标的条目，属正常现象。")
	}
	fmt.Println("内联图逻辑无需改动——回填后前端会自动给这些物品插图。")
}

// loadCalamityItems 读取 source='calamity' 且 image_url 为空的物品
func loadCalamityItems(db *sql.DB) ([]ciItem, error) {
	rows, err := db.Query("SELECT id, name FROM items " +
		"WHERE source='calamity' AND (image_url IS NULL OR image_url='') ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []ciItem
	for rows.Next() {
		var it ciItem
		if err := rows.Scan(&it.ID, &it.Name); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// fetchByExt 按给定扩展名批量查图片 URL，把查到的写进 out，返回没查到的物品供下一轮
func fetchByExt(client *http.Client, items []ciItem, ext string, out map[string]string) []ciItem {
	var missing []ciItem
	for start := 0; start < len(items); start += ciBatchSize {
		end := start + ciBatchSize
		if end > len(items) {
			end = len(items)
		}
		batch := items[start:end]

		// 构造 File:xxx.png 标题列表；用规范化名字做返回匹配（MediaWiki 会把空格↔下划线互换）
		titleToName := make(map[string]string, len(batch))
		titles := make([]string, len(batch))
		for i, it := range batch {
			// 部分灾厄武器名带冒号（如 "P-LSR: Aerial Tracker"），但 wiki 上的图片
			// 文件名去掉了冒号（"P-LSR Aerial Tracker.png"）。拼 File: 标题时同步去掉，
			// 否则这类物品永远抓不到图。normalizeTitle 也用同一规则，保证返回名能匹配。
			fname := strings.ReplaceAll(it.Name, ":", "")
			t := "File:" + strings.ReplaceAll(fname, " ", "_") + ext
			titles[i] = t
			titleToName[normalizeTitle(t)] = it.Name
		}

		q := url.Values{}
		q.Set("action", "query")
		q.Set("titles", strings.Join(titles, "|"))
		q.Set("prop", "imageinfo")
		q.Set("iiprop", "url")
		q.Set("format", "json")
		q.Set("formatversion", "2")

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ciAPIURL+"?"+q.Encode(), nil)
		if err != nil {
			log.Printf("  第 %d-%d 批构造请求失败：%v", start+1, end, err)
			missing = append(missing, batch...)
			continue
		}
		req.Header.Set("User-Agent", ciUserAgent)

		resp, err := client.Do(req)
		if err != nil {
			log.Printf("  第 %d-%d 批请求失败：%v", start+1, end, err)
			missing = append(missing, batch...)
			continue
		}
		var data imageInfoResponse
		err = json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if err != nil {
			log.Printf("  第 %d-%d 批解析 JSON 失败：%v", start+1, end, err)
			missing = append(missing, batch...)
			continue
		}
		if data.Error != nil {
			log.Printf("  第 %d-%d 批 API 错误 %s: %s", start+1, end, data.Error.Code, data.Error.Info)
			missing = append(missing, batch...)
			continue
		}

		// 收集本批查到的（formatversion=2 下 missing 页没有 imageinfo，直接跳过）
		found := make(map[string]bool, len(batch))
		for _, pg := range data.Query.Pages {
			if len(pg.ImageInfo) == 0 || pg.ImageInfo[0].URL == "" {
				continue
			}
			name, ok := titleToName[normalizeTitle(pg.Title)]
			if !ok {
				continue
			}
			out[name] = pg.ImageInfo[0].URL
			found[name] = true
		}
		for _, it := range batch {
			if !found[it.Name] {
				missing = append(missing, it)
			}
		}

		fmt.Printf("  第 %d-%d 批（%s）：命中 %d/%d\n", start+1, end, ext, len(found), len(batch))
		if end < len(items) {
			time.Sleep(500 * time.Millisecond) // 限速，别把公共 wiki 打爆
		}
	}
	return missing
}

// normalizeTitle 统一标题格式，便于请求名和返回名匹配
func normalizeTitle(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, " ", "_"))
	return strings.ReplaceAll(s, ":", "")
}
