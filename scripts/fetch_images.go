// fetch_images.go
// 从 Terraria Wiki 的 Cargo API 抓取物品图片文件名，填入本地 items 表的 image_url 列。
//
// 用法：
//   $env:TERRARIA_DSN = "root:你的密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//   go run ./scripts/fetch_images.go
//
// 设计要点：
//   1. 只 UPDATE image_url，不碰其他字段——可重复运行（幂等）
//   2. 按 name 匹配（测试数据的 name 就是 wiki 英文名，如 "Copper Shortsword"）
//   3. 分批查询（每批 50 个），批次间休眠，对公共 wiki 友好
//   4. 必须带 User-Agent，否则 wiki.gg 返回 MWException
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
	apiURL    = "https://terraria.wiki.gg/api.php"
	imageBase = "https://terraria.wiki.gg/images/"
	userAgent = "TerrariaHelper/0.1 (personal study project; contact: local)"
	batchSize = 50 // 每批查询的物品数
)

// cargoRow 对应 API 返回的单条记录结构
type cargoRow struct {
	Title struct {
		Name      string `json:"name"`
		ImageFile string `json:"imagefile"`
	} `json:"title"`
}

type cargoResponse struct {
	CargoQuery []cargoRow `json:"cargoquery"`
	Error      *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

// localItem 本地 items 表里待填图片的记录
type localItem struct {
	ID       int
	Name     string
	SourceID string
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

	// 1. 读出所有还没有图片的物品
	items, err := loadItems(db)
	if err != nil {
		log.Fatal("读取 items 失败:", err)
	}
	fmt.Printf("本地待填物品：%d 个\n", len(items))
	if len(items) == 0 {
		fmt.Println("没有需要处理的记录，退出。")
		return
	}

	// 2. 分批向 wiki 查询图片文件名
	imageFiles := make(map[string]string) // key: wiki 物品名, value: 图片文件名
	client := &http.Client{Timeout: 30 * time.Second}
	for start := 0; start < len(items); start += batchSize {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		batch := items[start:end]
		names := make([]string, len(batch))
		for i, it := range batch {
			names[i] = it.Name
		}

		got, err := fetchBatch(client, names)
		if err != nil {
			log.Printf("第 %d-%d 批查询失败：%v（继续下一批）", start+1, end, err)
		} else {
			for k, v := range got {
				imageFiles[k] = v
			}
		}
		fmt.Printf("  已查 %d/%d 批，累计拿到 %d 个图片名\n",
			end/batchSize+1, (len(items)+batchSize-1)/batchSize, len(imageFiles))
		if end < len(items) {
			time.Sleep(500 * time.Millisecond) // 限速，别把公共 wiki 打爆
		}
	}

	// 3. 构造 URL 并更新数据库
	stmt, err := db.Prepare("UPDATE items SET image_url = ? WHERE id = ?")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated, missing := 0, 0
	for _, it := range items {
		file, ok := imageFiles[it.Name]
		if !ok || file == "" {
			fmt.Printf("  [跳过] %-28s (wiki 无对应图片)\n", it.Name)
			missing++
			continue
		}
		// 空格转下划线，拼成 wiki 图片直链
		fileName := strings.ReplaceAll(file, " ", "_")
		imageURL := imageBase + fileName
		if _, err := stmt.Exec(imageURL, it.ID); err != nil {
			log.Printf("  [失败] %s: %v", it.Name, err)
			continue
		}
		updated++
	}
	fmt.Printf("\n完成：更新 %d 条，跳过 %d 条。\n", updated, missing)
	if missing > 0 {
		fmt.Println("提示：跳过的是测试数据里 wiki 不存在的虚构物品（如木柄），属正常现象。")
	}
}

// loadItems 读取 image_url 为空的物品
func loadItems(db *sql.DB) ([]localItem, error) {
	rows, err := db.Query("SELECT id, name, source_id FROM items WHERE image_url IS NULL OR image_url = '' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []localItem
	for rows.Next() {
		var it localItem
		if err := rows.Scan(&it.ID, &it.Name, &it.SourceID); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// fetchBatch 查一批物品的图片文件名
func fetchBatch(client *http.Client, names []string) (map[string]string, error) {
	// 构造 where 条件：Items.name IN ("A","B",...)
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = `"` + strings.ReplaceAll(n, `"`, `\"`) + `"`
	}

	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "Items")
	q.Set("fields", "Items.name,Items.imagefile")
	q.Set("where", "Items.name IN ("+strings.Join(quoted, ",")+")")
	q.Set("limit", "500")
	q.Set("format", "json")

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, apiURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	// 关键：wiki.gg 拒绝无 User-Agent 的请求，会返回 MWException
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data cargoResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败: %w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API 错误 %s: %s", data.Error.Code, data.Error.Info)
	}

	result := make(map[string]string)
	for _, row := range data.CargoQuery {
		result[row.Title.Name] = row.Title.ImageFile
	}
	return result, nil
}
