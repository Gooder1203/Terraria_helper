// localize_item_images.go
// 把 items.image_url 里的外链图片（terraria.wiki.gg / calamitymod.wiki.gg）下载到
// 本地 frontend/public/items/，并把数据库里的 image_url 改成 /items/xxx.png。
// 目的：离线可用、秒开，不再依赖 wiki.gg 防盗链。
//
// 用法：
//
//	$env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/localize_item_images.go
//
// 设计要点（改之前先读）：
//  1. 只处理 image_url LIKE 'http%' 的外链；已经本地化的（/images/、/items/）跳过，幂等可重跑。
//  2. 文件名 = 源前缀 + URL 末段文件名（sanitize 掉 Windows 非法字符），同名冲突追加 _<id>。
//  3. 本地文件已存在且非空 → 不重复下载，只补 UPDATE（支持中断后续跑）。
//  4. 下载校验：HTTP 200 + Content-Type image/* + 非空 + 大小上限 5MB；失败保留原外链，重跑可重试。
//  5. 遇到 HTTP 404 时走 MediaWiki API（redirects=1 + 复数/扩展名变体 + 搜索兜底）找真实文件，
//     解决 wiki 改文件名导致的死链（如 Fallen_Star.png → Fallen_Star.gif）。
//  6. 8 个并发 worker 加速，每 250 条打印一次进度。
//  7. 前缀 lii 避免与其他 scripts 脚本的包级标识符重名。
//  8. 图片下载到 frontend/public/items 后，需要重新 `wails3 build` 才会打进 exe。
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	liiOutDir    = "frontend/public/items"
	liiURLPrefix = "/items/"
	liiWorkers   = 8
	liiMaxBytes  = 5 << 20 // 5MB 上限，防止异常大文件
	liiUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

	// wiki.gg 的 WAF 规则（实测）：titles 里 ≥5 个候选且含单引号 → 固定 403；
	// ≤4 个候选、或 5 个但无引号 → 200。所以候选要分批查（每批 ≤4）。
	// liiAPIGet 里的重试只用于偶发限流，解决不了这条规则。
	liiAPIBatchSize  = 3               // 每批候选数，留余量
	liiAPIRetry      = 4               // 遇到 403/429 最多重试次数
	liiAPIRetryDelay = 2 * time.Second // 退避基数，第 n 次重试等待 n*base
)

// liiAPIMu 串行化 MediaWiki API 请求，避免并发触发限流
var liiAPIMu sync.Mutex

type liiItem struct {
	ID       int
	Source   string
	Name     string
	ImageURL string
	FileName string
}

// liiSanitize 只保留跨平台安全的文件名字符，空格转下划线，去掉首尾的 . _ -
func liiSanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "._-")
}

// liiAssignNames 给每条记录算一个稳定的本地文件名，并解决同名冲突
func liiAssignNames(items []liiItem) {
	used := make(map[string]bool)
	for i := range items {
		raw := items[i].ImageURL
		base := ""
		if u, err := url.Parse(raw); err == nil {
			base = path.Base(u.Path)
			if dec, err := url.PathUnescape(base); err == nil {
				base = dec
			}
		}
		if base == "" || base == "." || base == "/" {
			base = fmt.Sprintf("item_%d", items[i].ID)
		}

		ext := strings.ToLower(path.Ext(base))
		switch ext {
		case ".png", ".gif", ".jpg", ".jpeg", ".webp":
		default:
			ext = ".png" // 没扩展名按 png 处理
		}

		stem := strings.TrimSuffix(base, path.Ext(base))
		stem = liiSanitize(stem)
		if stem == "" {
			stem = fmt.Sprintf("item_%d", items[i].ID)
		}
		if len(stem) > 80 {
			stem = stem[:80]
		}

		prefix := liiSanitize(items[i].Source)
		if prefix == "" {
			prefix = "wiki"
		}

		name := prefix + "_" + stem + ext
		if used[name] {
			name = fmt.Sprintf("%s_%d%s", prefix+"_"+stem, items[i].ID, ext)
		}
		used[name] = true
		items[i].FileName = name
	}
}

// liiBaseFromURL 从图片 URL 里取末段文件名（去掉 query 版本号）
func liiBaseFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	base := path.Base(u.Path)
	if dec, err := url.PathUnescape(base); err == nil {
		base = dec
	}
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}

// liiAPIResponse 对应 MediaWiki query 的 JSON（formatversion=2）
type liiAPIImageInfo struct {
	URL string `json:"url"`
}

type liiAPIResponsePage struct {
	Title     string            `json:"title"`
	ImageInfo []liiAPIImageInfo `json:"imageinfo"`
}

type liiAPIRedirect struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type liiAPIResponse struct {
	Query struct {
		Pages     []liiAPIResponsePage `json:"pages"`
		Redirects []liiAPIRedirect     `json:"redirects"`
	} `json:"query"`
}

// liiNormTitle 把 File 标题统一成小写、空格形式，便于匹配重定向
func liiNormTitle(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(s, "File:"), "_", " "))
}

func liiAPIGet(client *http.Client, host string, params url.Values) (*liiAPIResponse, error) {
	params.Set("format", "json")
	params.Set("formatversion", "2")
	apiURL := "https://" + host + "/api.php?" + params.Encode()

	// 串行化：wiki.gg 对并发 API 请求直接 403，排队后稳定 200
	liiAPIMu.Lock()
	defer liiAPIMu.Unlock()

	var lastErr error
	for attempt := 0; attempt <= liiAPIRetry; attempt++ {
		if attempt > 0 {
			// 第一次 403 后等 2s，再 4s、6s、8s，给 WAF 冷却时间
			time.Sleep(time.Duration(attempt) * liiAPIRetryDelay)
		}
		req, err := http.NewRequest(http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", liiUserAgent)
		req.Header.Set("Referer", "https://"+host+"/")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("API HTTP %d", resp.StatusCode)
			// 只有限流类错误才重试，其他状态码（如 404）直接返回
			if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
				return nil, lastErr
			}
			continue
		}
		if readErr != nil {
			lastErr = readErr
			continue
		}
		var out liiAPIResponse
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}
	return nil, lastErr
}

// liiResolveURL 404 时找图片的真实文件：重定向 + 复数/扩展名/(item) 变体 + 搜索兜底
func liiResolveURL(client *http.Client, rawURL, itemName string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	base := liiBaseFromURL(rawURL)
	if base == "" {
		return "", fmt.Errorf("无法从 URL 取文件名")
	}
	stem := strings.TrimSuffix(base, path.Ext(base))

	candidates := []string{"File:" + base}
	if strings.HasSuffix(strings.ToLower(stem), "s") && len(stem) > 3 {
		sing := stem[:len(stem)-1]
		candidates = append(candidates, "File:"+sing+".png", "File:"+sing+".gif")
	}
	candidates = append(candidates,
		"File:"+stem+".gif", "File:"+stem+".jpg",
		"File:"+stem+" (item).png", "File:"+stem+" (item).gif")

	// 分批查：wiki.gg WAF 对「≥5 候选 + 含单引号」的 titles 固定 403。
	// 汇总各批的 pages/redirects 后统一匹配，保持原来的匹配顺序。
	var allPages []liiAPIResponsePage
	var allRedirects []liiAPIRedirect
	for start := 0; start < len(candidates); start += liiAPIBatchSize {
		end := start + liiAPIBatchSize
		if end > len(candidates) {
			end = len(candidates)
		}
		apiResp, err := liiAPIGet(client, u.Host, url.Values{
			"action":    {"query"},
			"titles":    {strings.Join(candidates[start:end], "|")},
			"prop":      {"imageinfo"},
			"iiprop":    {"url"},
			"redirects": {"1"},
		})
		if err != nil {
			return "", err
		}
		allPages = append(allPages, apiResp.Query.Pages...)
		allRedirects = append(allRedirects, apiResp.Query.Redirects...)
	}
	for _, cand := range candidates {
		final := cand
		for _, rd := range allRedirects {
			if liiNormTitle(rd.From) == liiNormTitle(cand) {
				final = rd.To
				break
			}
		}
		for _, p := range allPages {
			if liiNormTitle(p.Title) == liiNormTitle(final) && len(p.ImageInfo) > 0 && p.ImageInfo[0].URL != "" {
				return p.ImageInfo[0].URL, nil
			}
		}
	}

	// 兜底：搜命名空间 6（File:），只接受标题包含物品名首词的候选，避免搜到无关图
	searchResp, err := liiAPIGet(client, u.Host, url.Values{
		"action":       {"query"},
		"generator":    {"search"},
		"gsrsearch":    {itemName},
		"gsrnamespace": {"6"},
		"gsrlimit":     {"5"},
		"prop":         {"imageinfo"},
		"iiprop":       {"url"},
	})
	if err != nil {
		return "", err
	}
	words := strings.Fields(strings.ToLower(itemName))
	key := ""
	if len(words) > 0 {
		key = strings.TrimSuffix(words[0], "s")
	}
	if len(key) < 3 {
		return "", fmt.Errorf("API 未找到对应图片")
	}
	for _, p := range searchResp.Query.Pages {
		if len(p.ImageInfo) > 0 && p.ImageInfo[0].URL != "" && strings.Contains(strings.ToLower(p.Title), key) {
			return p.ImageInfo[0].URL, nil
		}
	}
	return "", fmt.Errorf("API 未找到对应图片")
}

// liiResolvedName 用重定向后的真实文件名生成本地名，带 r<id> 后缀避免和主流程撞名
func liiResolvedName(source string, id int, rawURL string) string {
	base := liiBaseFromURL(rawURL)
	ext := strings.ToLower(path.Ext(base))
	switch ext {
	case ".png", ".gif", ".jpg", ".jpeg", ".webp":
	default:
		ext = ".png"
	}
	stem := liiSanitize(strings.TrimSuffix(base, path.Ext(base)))
	if stem == "" {
		stem = fmt.Sprintf("item_%d", id)
	}
	if len(stem) > 80 {
		stem = stem[:80]
	}
	prefix := liiSanitize(source)
	if prefix == "" {
		prefix = "wiki"
	}
	return fmt.Sprintf("%s_%s_r%d%s", prefix, stem, id, ext)
}

// liiDownload 下载单张图片到 dst（先写 .tmp 再改名，避免中断留下半张图）
func liiDownload(client *http.Client, rawURL, dst string) (int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", liiUserAgent)
	req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); ct != "" && !strings.HasPrefix(ct, "image/") {
		return 0, fmt.Errorf("非图片 Content-Type: %s", ct)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, liiMaxBytes+1))
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, fmt.Errorf("空响应")
	}
	if len(data) > liiMaxBytes {
		return 0, fmt.Errorf("超过 %d 字节上限", liiMaxBytes)
	}

	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return int64(len(data)), nil
}

func liiLoadItems(db *sql.DB) ([]liiItem, error) {
	rows, err := db.Query("SELECT id, COALESCE(source,''), COALESCE(name,''), image_url " +
		"FROM items WHERE image_url LIKE 'http%' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []liiItem
	for rows.Next() {
		var it liiItem
		if err := rows.Scan(&it.ID, &it.Source, &it.Name, &it.ImageURL); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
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

	if err := os.MkdirAll(liiOutDir, 0o755); err != nil {
		log.Fatal("创建输出目录失败:", err)
	}

	items, err := liiLoadItems(db)
	if err != nil {
		log.Fatal("读取 items 失败:", err)
	}
	fmt.Printf("待本地化的外链物品图：%d 张（输出目录 %s）\n", len(items), liiOutDir)
	if len(items) == 0 {
		fmt.Println("没有需要处理的外链图片，退出。")
		return
	}

	liiAssignNames(items)

	stmt, err := db.Prepare("UPDATE items SET image_url = ? WHERE id = ?")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	client := &http.Client{Timeout: 30 * time.Second}

	jobs := make(chan liiItem)
	var wg sync.WaitGroup

	var downloaded, existed, updated, failed, resolved int64
	var processed int64

	for w := 0; w < liiWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				localName := it.FileName
				dst := filepath.Join(liiOutDir, localName)
				needDownload := true
				if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
					needDownload = false
					atomic.AddInt64(&existed, 1) // 上次已下好，本次只补数据库
				}

				if needDownload {
					if _, err := liiDownload(client, it.ImageURL, dst); err != nil {
						// 404 多半是 wiki 改过文件名，走 API 找重定向后的真实文件
						if !strings.Contains(err.Error(), "HTTP 404") {
							atomic.AddInt64(&failed, 1)
							log.Printf("  [失败] %s (%s): %v", it.Name, it.ImageURL, err)
							continue
						}
						realURL, rerr := liiResolveURL(client, it.ImageURL, it.Name)
						if rerr != nil {
							atomic.AddInt64(&failed, 1)
							log.Printf("  [失败] %s (%s): 404 且 API 未找到替代图 (%v)", it.Name, it.ImageURL, rerr)
							continue
						}
						localName = liiResolvedName(it.Source, it.ID, realURL)
						dst = filepath.Join(liiOutDir, localName)
						if _, err := liiDownload(client, realURL, dst); err != nil {
							atomic.AddInt64(&failed, 1)
							log.Printf("  [失败] %s (替代图 %s): %v", it.Name, realURL, err)
							continue
						}
						atomic.AddInt64(&resolved, 1)
						log.Printf("  [已修复] %s -> %s", it.Name, realURL)
					}
					atomic.AddInt64(&downloaded, 1)
				}

				if _, err := stmt.Exec(liiURLPrefix+localName, it.ID); err != nil {
					atomic.AddInt64(&failed, 1)
					log.Printf("  [更新失败] %s -> %s: %v", it.Name, localName, err)
					continue
				}
				atomic.AddInt64(&updated, 1)

				if n := atomic.AddInt64(&processed, 1); n%250 == 0 {
					fmt.Printf("进度：已处理 %d / %d 条\n", n, len(items))
				}
			}
		}()
	}

	for _, it := range items {
		jobs <- it
	}
	close(jobs)
	wg.Wait()

	fmt.Printf("\n完成：更新 %d 条（新下载 %d，其中 404 自动修复 %d；复用已有文件 %d），失败 %d 条。\n",
		updated, downloaded, resolved, existed, failed)
	if failed > 0 {
		fmt.Println("失败条目仍保留原外链，重新运行本脚本会自动重试。")
	}
	fmt.Println("下一步：在项目根目录重新跑 wails3 build，把 public/items 打进 exe。")
}
