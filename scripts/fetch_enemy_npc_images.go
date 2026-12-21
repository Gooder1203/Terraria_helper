// fetch_enemy_npc_images.go
// 给「非 Boss」NPC（小怪、宝袋、宝匣、城镇 NPC 等）补抓样图，下载到本地
// frontend/public/npcs/，回填 npcs.image_url。Boss 样图仍由 fetch_npc_images.go
// 负责（/bosses/），本脚本只处理 image_url 为空的普通 NPC，幂等可重复运行。
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_enemy_npc_images.go
//
// 设计要点：
//  1. 原版：Cargo API `NPCs.image` 按 npcid 批量拿到 [[File:xxx.gif]]，直接下载；
//  2. 灾厄：wiki 没有 NPC Cargo 表，批量抓 wikitext，从 npc infobox / item infobox
//     的 image / imagealt 字段取文件名，取不到再用页面名 .png/.gif 兜底；
//  3. 下载优先 calamitymod.wiki.gg，404 再回退 terraria.wiki.gg；
//  4. 本地文件已存在且非空就跳过下载（可中断续跑），DB 只 UPDATE image_url；
//  5. 前缀 fne 避免与其他 scripts 脚本的包级标识符重名。
package main

import (
	"context"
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
	fneVanillaAPI  = "https://terraria.wiki.gg/api.php"
	fneCalamityAPI = "https://calamitymod.wiki.gg/api.php"
	fneUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	fneOutDir      = "frontend/public/npcs"
	fneURLPrefix   = "/npcs/"
	fneBatchSize   = 20
	fnePauseMs     = 220
	fneMaxBytes    = 8 << 20
)

type fneNPC struct {
	ID       int
	Source   string
	SourceID string
	Name     string
	NameZH   string
	Type     string
	ImageURL string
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
	if err := os.MkdirAll(fneOutDir, 0o755); err != nil {
		log.Fatal("创建目录失败:", err)
	}

	client := &http.Client{Timeout: 40 * time.Second}

	// 只处理没有样图的 NPC；Boss 通常由 fetch_npc_images.go 抓过，这里顺带兜底也无妨。
	rows, err := db.Query("SELECT id,source,source_id,name,name_zh,COALESCE(type,''),COALESCE(image_url,'') " +
		"FROM npcs WHERE image_url='' ORDER BY source,id")
	if err != nil {
		log.Fatal("读取 NPC 失败:", err)
	}
	var all []fneNPC
	for rows.Next() {
		var n fneNPC
		if err := rows.Scan(&n.ID, &n.Source, &n.SourceID, &n.Name, &n.NameZH, &n.Type, &n.ImageURL); err != nil {
			rows.Close()
			log.Fatal("扫描 NPC 失败:", err)
		}
		all = append(all, n)
	}
	rows.Close()
	fmt.Printf("待处理 NPC：%d 个（原版 %d / 灾厄 %d）\n", len(all),
		countSource(all, "vanilla"), countSource(all, "calamity"))

	upd, err := db.Prepare("UPDATE npcs SET image_url=? WHERE id=? AND image_url=''")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer upd.Close()

	ok, fail := 0, 0
	batchNo := 0
	flush := func(batch []fneNPC) {
		if len(batch) == 0 {
			return
		}
		batchNo++
		var urls map[string]string // source_id -> 样图 URL（本地路径）
		if batch[0].Source == "vanilla" {
			urls = fneFetchVanilla(client, batch)
		} else {
			urls = fneFetchCalamity(client, batch)
		}
		for _, n := range batch {
			u := urls[n.SourceID]
			if u == "" {
				fail++
				continue
			}
			if _, err := upd.Exec(u, n.ID); err != nil {
				log.Printf("  [UPDATE 失败] %s: %v", n.Name, err)
				fail++
				continue
			}
			ok++
		}
		fmt.Printf("  批 %d：成功 %d，失败 %d（累计）\n", batchNo, ok, fail)
		time.Sleep(fnePauseMs * time.Millisecond)
	}
	// 按 source 分组后再分批，避免一批里混着原版和灾厄导致用错 API
	for _, src := range []string{"vanilla", "calamity"} {
		var group []fneNPC
		for _, n := range all {
			if n.Source == src {
				group = append(group, n)
			}
		}
		for start := 0; start < len(group); start += fneBatchSize {
			end := start + fneBatchSize
			if end > len(group) {
				end = len(group)
			}
			flush(group[start:end])
		}
	}
	fmt.Printf("\n完成：出图 %d、失败 %d（失败的多为 wiki 无对应页面/样图）。\n", ok, fail)
	fmt.Printf("图片目录：%s（新图需重新构建前端并打包进 exe）\n", fneOutDir)
}

func countSource(list []fneNPC, source string) int {
	n := 0
	for _, x := range list {
		if x.Source == source {
			n++
		}
	}
	return n
}

// ===== 原版：Cargo NPCs.image =====

type fneCargoResp struct {
	CargoQuery []struct {
		Title struct {
			NpcID string `json:"npcid"`
			Image string `json:"image"`
		} `json:"title"`
	} `json:"cargoquery"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

var fneFileRe = regexp.MustCompile(`\[\[\s*File:([^|\]]+)`)

func fneFetchVanilla(client *http.Client, batch []fneNPC) map[string]string {
	out := make(map[string]string)
	ids := make([]string, 0, len(batch))
	for _, n := range batch {
		if _, err := fmt.Sscanf(n.SourceID, "%d", new(int)); err == nil {
			ids = append(ids, n.SourceID)
		}
	}
	if len(ids) == 0 {
		return out
	}
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "NPCs")
	q.Set("fields", "NPCs.npcid,NPCs.image")
	q.Set("where", "NPCs.npcid IN ("+strings.Join(ids, ",")+")")
	q.Set("limit", "50")
	q.Set("format", "json")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fneVanillaAPI+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  原版请求构造失败：%v", err)
		return out
	}
	req.Header.Set("User-Agent", fneUA)
	// wiki.gg 对无 Accept/Referer 的请求返回反爬挑战页（HTML），必须带这两个头
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://terraria.wiki.gg/")
	// wiki 偶发限流返回 HTML（invalid character '<'），重试几次并退避
	var data fneCargoResp
	ok := false
	for attempt := 0; attempt < 5; attempt++ {
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("  原版请求失败（第 %d 次）：%v", attempt+1, err)
			time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
			continue
		}
		data = fneCargoResp{}
		err = json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if err == nil {
			ok = true
			break
		}
		log.Printf("  原版 JSON 解析失败（第 %d 次）：%v", attempt+1, err)
		time.Sleep(time.Duration(1200*(attempt+1)) * time.Millisecond)
	}
	if !ok {
		return out
	}
	for _, r := range data.CargoQuery {
		if m := fneFileRe.FindStringSubmatch(r.Title.Image); len(m) > 1 {
			out[r.Title.NpcID] = fneDownload(client, "vanilla", mustInt(r.Title.NpcID), []string{strings.TrimSpace(m[1])})
		}
	}
	return out
}

// ===== 灾厄：wikitext infobox + 页面名兜底 =====

type fneRevResp struct {
	Query struct {
		Pages []struct {
			Title     string `json:"title"`
			Missing   bool   `json:"missing"`
			Revisions []struct {
				Slots struct {
					Main struct {
						Content string `json:"content"`
					} `json:"main"`
				} `json:"slots"`
			} `json:"revisions"`
		} `json:"pages"`
		Normalized []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"normalized"`
		Redirects []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"redirects"`
	} `json:"query"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

func fneFetchCalamity(client *http.Client, batch []fneNPC) map[string]string {
	out := make(map[string]string)
	titles := make([]string, len(batch))
	for i, n := range batch {
		titles[i] = n.SourceID
	}
	q := url.Values{}
	q.Set("action", "query")
	q.Set("prop", "revisions")
	q.Set("rvprop", "content")
	q.Set("rvslots", "main")
	q.Set("redirects", "1")
	q.Set("titles", strings.Join(titles, "|"))
	q.Set("format", "json")
	q.Set("formatversion", "2")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fneCalamityAPI+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  灾厄请求构造失败：%v", err)
		return out
	}
	req.Header.Set("User-Agent", fneUA)
	req.Header.Set("Referer", "https://calamitymod.wiki.gg/")
	req.Header.Set("Accept", "application/json")
	var data fneRevResp
	ok := false
	for attempt := 0; attempt < 5; attempt++ {
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("  灾厄请求失败（第 %d 次）：%v", attempt+1, err)
			time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
			continue
		}
		data = fneRevResp{}
		err = json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if err == nil {
			ok = true
			break
		}
		log.Printf("  灾厄 JSON 解析失败（第 %d 次）：%v", attempt+1, err)
		time.Sleep(time.Duration(1200*(attempt+1)) * time.Millisecond)
	}
	if !ok {
		return out
	}

	normToOrig := make(map[string]string, len(batch))
	for _, n := range batch {
		normToOrig[fneNorm(n.SourceID)] = n.SourceID
	}
	for _, nz := range data.Query.Normalized {
		if orig, ok := normToOrig[fneNorm(nz.From)]; ok {
			normToOrig[fneNorm(nz.To)] = orig
		}
	}
	for _, r := range data.Query.Redirects {
		if orig, ok := normToOrig[fneNorm(r.From)]; ok {
			normToOrig[fneNorm(r.To)] = orig
		}
	}
	pages := make(map[string]string) // orig -> wikitext
	for _, pg := range data.Query.Pages {
		if pg.Missing || len(pg.Revisions) == 0 {
			continue
		}
		orig, ok := normToOrig[fneNorm(pg.Title)]
		if !ok {
			continue
		}
		pages[orig] = pg.Revisions[0].Slots.Main.Content
	}
	for _, n := range batch {
		raw := pages[n.SourceID]
		cands := fneImageCandidates(raw, n.SourceID)
		out[n.SourceID] = fneDownload(client, "calamity", n.ID, cands)
	}
	return out
}

func fneNorm(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "_"))
}

var (
	fneImageRe   = regexp.MustCompile(`(?im)^\s*\|\s*(?:image|imagealt)\s*=\s*([^\n]*)$`)
	fneCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	fneLinkRe    = regexp.MustCompile(`\[\[(?:[^|\]]*\|)?([^\]]+)\]\]`)
)

// fneImageCandidates 从任意 infobox 的 image/imagealt 取文件名，再补页面名 png/gif。
func fneImageCandidates(raw, title string) []string {
	var cands []string
	for _, m := range fneImageRe.FindAllStringSubmatch(raw, 8) {
		v := fneCommentRe.ReplaceAllString(m[1], "")
		if i := strings.IndexAny(v, "<\n"); i >= 0 {
			v = v[:i]
		}
		v = strings.TrimSpace(fneLinkRe.ReplaceAllString(v, "$1"))
		if v != "" && !strings.Contains(v, "{{") {
			cands = append(cands, v)
		}
	}
	for _, ext := range []string{".png", ".gif"} {
		cands = append(cands, strings.TrimSpace(title)+ext)
	}
	seen := map[string]bool{}
	out := cands[:0]
	for _, c := range cands {
		k := strings.ToLower(c)
		if c == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

// ===== 下载 =====

func fneDownload(client *http.Client, source string, id int, candidates []string) string {
	hosts := []string{"https://terraria.wiki.gg/images/"}
	if source == "calamity" {
		hosts = []string{"https://calamitymod.wiki.gg/images/", "https://terraria.wiki.gg/images/"}
	}
	for _, file := range candidates {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		base := strings.ReplaceAll(filepath.Base(strings.ReplaceAll(file, "\\", "/")), " ", "_")
		ext := strings.ToLower(path.Ext(base))
		if ext != ".png" && ext != ".gif" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
			ext = ".png"
		}
		stem := fneSlug(strings.TrimSuffix(base, path.Ext(base)))
		if stem == "" {
			stem = fmt.Sprintf("npc_%d", id)
		}
		if len(stem) > 60 {
			stem = stem[:60]
		}
		local := fmt.Sprintf("%s_%d_%s%s", source, id, stem, ext)
		outPath := filepath.Join(fneOutDir, local)
		if st, err := os.Stat(outPath); err == nil && st.Size() > 0 {
			return fneURLPrefix + local
		}
		escaped := url.PathEscape(base)
		for _, host := range hosts {
			req, err := http.NewRequest(http.MethodGet, host+escaped, nil)
			if err != nil {
				continue
			}
			req.Header.Set("User-Agent", fneUA)
			req.Header.Set("Referer", strings.TrimSuffix(host, "images/"))
			req.Header.Set("Accept", "image/avif,image/webp,image/png,image/gif,image/*,*/*;q=0.8")
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			ct := resp.Header.Get("Content-Type")
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
				resp.Body.Close()
				continue
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, fneMaxBytes+1))
			resp.Body.Close()
			if err != nil || len(body) == 0 || len(body) > fneMaxBytes {
				continue
			}
			if err := os.WriteFile(outPath, body, 0o644); err != nil {
				log.Printf("  [写入失败] %s: %v", outPath, err)
				continue
			}
			return fneURLPrefix + local
		}
	}
	return ""
}

func fneSlug(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	lastUnderscore := true
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func mustInt(s string) int {
	var n int
	fmt.Sscanf(s, "%d", &n)
	return n
}
