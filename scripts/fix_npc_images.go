// fix_npc_images.go
// 补丁：修复 fetch_enemy_npc_images.go 抓不到的原版 NPC 样图。
//
// 根因：旧脚本直接拼 https://terraria.wiki.gg/images/<Cargo里的文件名>，但
//  1. Cargo 表 NPCs.image 里的文件名可能是旧的/重定向名（如 "Crimera (animated).gif"
//     实际文件是 "Crimera.gif"，"Ragged Caster 2.png" 实际是 "Open Coat Ragged Caster.png"）；
//  2. 空格被 url.PathEscape 编成 %20，而 wiki 用的是下划线。
//     两者叠加导致 404，43 个无图 NPC 全部失败。
//
// 本脚本改用 MediaWiki imageinfo API 拿「真实下载 URL」（自动跟随重定向/改名），
// 文件名仍走 Cargo（npcid 精确对应多段 Boss 的身体部位），下载到本地并回填 image_url。
// 命名规则与 fetch_enemy_npc_images.go 一致：{source}_{npcid}_{slug}{ext}。
// 幂等：本地文件已存在且非空则跳过下载，DB 只回填仍为空的 image_url。
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fix_npc_images.go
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
	"regexp"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	fixAPI     = "https://terraria.wiki.gg/api.php"
	fixUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	fixOutDir  = "frontend/public/npcs"
	fixPrefix  = "/npcs/"
	fixMaxByte = 8 << 20
)

var (
	fixFileRe = regexp.MustCompile(`\[\[\s*File:([^|\]]+)`)
	fixSlugRe = regexp.MustCompile(`[^a-z0-9]+`)
)

type fixNPC struct {
	ID       int
	SourceID string
	Name     string
	FileName string // Cargo 拿到的 File: 名
	RealURL  string // imageinfo 拿到的真实下载 URL
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("连接失败:", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("Ping 失败:", err)
	}
	if err := os.MkdirAll(fixOutDir, 0o755); err != nil {
		log.Fatal("建目录失败:", err)
	}

	rows, err := db.Query("SELECT id, source_id, name FROM npcs WHERE source='vanilla' AND image_url='' ORDER BY id")
	if err != nil {
		log.Fatal("读取 NPC 失败:", err)
	}
	var npcs []fixNPC
	for rows.Next() {
		var n fixNPC
		if err := rows.Scan(&n.ID, &n.SourceID, &n.Name); err != nil {
			log.Fatal("扫描失败:", err)
		}
		npcs = append(npcs, n)
	}
	rows.Close()
	fmt.Printf("待补图原版 NPC：%d 个\n", len(npcs))
	if len(npcs) == 0 {
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}

	// 1) Cargo 按 npcid 批量拿 File 名
	ids := make([]string, 0, len(npcs))
	for _, n := range npcs {
		ids = append(ids, n.SourceID)
	}
	fileNames := fixCargoFiles(client, ids)
	for i := range npcs {
		npcs[i].FileName = fileNames[npcs[i].SourceID]
	}
	got := 0
	for _, n := range npcs {
		if n.FileName != "" {
			got++
		}
	}
	fmt.Printf("Cargo 拿到 File 名：%d/%d\n", got, len(npcs))

	// 2) imageinfo 批量拿真实 URL（跟随重定向/改名）
	fixResolveURLs(client, npcs)
	got = 0
	for _, n := range npcs {
		if n.RealURL != "" {
			got++
		}
	}
	fmt.Printf("imageinfo 拿到真实 URL：%d/%d\n", got, len(npcs))

	// 3) 下载 + 回填
	upd, err := db.Prepare("UPDATE npcs SET image_url=? WHERE id=? AND image_url=''")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer upd.Close()
	ok, fail := 0, 0
	for _, n := range npcs {
		if n.RealURL == "" {
			fmt.Printf("  [跳过] %-3s %-24s (无可用图片)\n", n.SourceID, n.Name)
			fail++
			continue
		}
		local := fixDownload(client, n)
		if local == "" {
			fmt.Printf("  [失败] %-3s %-24s (下载失败)\n", n.SourceID, n.Name)
			fail++
			continue
		}
		if _, err := upd.Exec(fixPrefix+local, n.ID); err != nil {
			log.Printf("  [DB失败] %s: %v", n.Name, err)
			fail++
			continue
		}
		fmt.Printf("  [OK]   %-3s %-24s -> %s\n", n.SourceID, n.Name, local)
		ok++
	}
	fmt.Printf("\n完成：补图 %d，跳过/失败 %d。\n", ok, fail)
}

// fixCargoFiles 按 npcid 批量查 Cargo NPCs.image，返回 npcid → File 名
func fixCargoFiles(client *http.Client, ids []string) map[string]string {
	out := map[string]string{}
	for start := 0; start < len(ids); start += 20 {
		end := start + 20
		if end > len(ids) {
			end = len(ids)
		}
		q := url.Values{}
		q.Set("action", "cargoquery")
		q.Set("tables", "NPCs")
		q.Set("fields", "NPCs.npcid,NPCs.image")
		q.Set("where", "NPCs.npcid IN ("+strings.Join(ids[start:end], ",")+")")
		q.Set("limit", "50")
		q.Set("format", "json")
		body := fixGet(client, fixAPI+"?"+q.Encode())
		if body == "" {
			continue
		}
		var d struct {
			CargoQuery []struct {
				Title struct {
					NpcID string `json:"npcid"`
					Image string `json:"image"`
				} `json:"title"`
			} `json:"cargoquery"`
		}
		if json.Unmarshal([]byte(body), &d) != nil {
			continue
		}
		for _, r := range d.CargoQuery {
			if m := fixFileRe.FindStringSubmatch(r.Title.Image); len(m) > 1 {
				out[r.Title.NpcID] = strings.TrimSpace(m[1])
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return out
}

// fixResolveURLs 用 imageinfo（redirects=1）把 File 名解析成真实下载 URL
func fixResolveURLs(client *http.Client, npcs []fixNPC) {
	for start := 0; start < len(npcs); start += 20 {
		end := start + 20
		if end > len(npcs) {
			end = len(npcs)
		}
		batch := npcs[start:end]
		titles := make([]string, 0, len(batch))
		idx := map[string]int{}
		for i, n := range batch {
			if n.FileName == "" {
				continue
			}
			t := "File:" + n.FileName
			titles = append(titles, t)
			idx[fixNormTitle(t)] = i
		}
		if len(titles) == 0 {
			continue
		}
		q := url.Values{}
		q.Set("action", "query")
		q.Set("format", "json")
		q.Set("formatversion", "2")
		q.Set("redirects", "1")
		q.Set("titles", strings.Join(titles, "|"))
		q.Set("prop", "imageinfo")
		q.Set("iiprop", "url")
		body := fixGet(client, fixAPI+"?"+q.Encode())
		if body == "" {
			continue
		}
		var d struct {
			Query struct {
				Pages []struct {
					Title     string `json:"title"`
					Missing   bool   `json:"missing"`
					ImageInfo []struct {
						URL string `json:"url"`
					} `json:"imageinfo"`
				} `json:"pages"`
				Redirects []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"redirects"`
			} `json:"query"`
		}
		if json.Unmarshal([]byte(body), &d) != nil {
			continue
		}
		// pages[].Title 是重定向后的名字，需把 idx 的键也补成重定向后的标题
		for _, rd := range d.Query.Redirects {
			if i, ok := idx[fixNormTitle(rd.From)]; ok {
				idx[fixNormTitle(rd.To)] = i
			}
		}
		for _, pg := range d.Query.Pages {
			i, ok := idx[fixNormTitle(pg.Title)]
			if !ok || pg.Missing || len(pg.ImageInfo) == 0 {
				continue
			}
			batch[i].RealURL = pg.ImageInfo[0].URL
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// fixDownload 下载图片到本地，返回本地文件名（含扩展名）
func fixDownload(client *http.Client, n fixNPC) string {
	u, err := url.Parse(n.RealURL)
	if err != nil {
		return ""
	}
	base := path.Base(u.Path)
	ext := strings.ToLower(path.Ext(base))
	if ext != ".png" && ext != ".gif" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
		ext = ".png"
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	stem = fixSlug(stem)
	if stem == "" {
		stem = fmt.Sprintf("npc_%d", n.ID)
	}
	if len(stem) > 60 {
		stem = stem[:60]
	}
	local := fmt.Sprintf("vanilla_%d_%s%s", n.ID, stem, ext)
	outPath := filepath.Join(fixOutDir, local)
	if st, err := os.Stat(outPath); err == nil && st.Size() > 0 {
		return local
	}
	req, err := http.NewRequest(http.MethodGet, n.RealURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", fixUA)
	req.Header.Set("Referer", "https://terraria.wiki.gg/")
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/gif,image/*,*/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, fixMaxByte+1))
	if err != nil || len(body) == 0 || len(body) > fixMaxByte {
		return ""
	}
	if err := os.WriteFile(outPath, body, 0o644); err != nil {
		return ""
	}
	return local
}

func fixGet(client *http.Client, u string) string {
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", fixUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://terraria.wiki.gg/")
	for attempt := 0; attempt < 4; attempt++ {
		resp, err := client.Do(req)
		if err != nil {
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 200 && len(body) > 0 && body[0] == '{' {
			return string(body)
		}
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}
	return ""
}

func fixNormTitle(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", "_"))
}

func fixSlug(s string) string {
	s = strings.ToLower(s)
	s = fixSlugRe.ReplaceAllString(s, "_")
	return strings.Trim(s, "_")
}
