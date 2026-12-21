// fetch_npc_images.go
// 给 Boss 抓官方精灵图，下载到本地 frontend/public/bosses/，回填 npcs.image_url；
// 同时从灾厄页面 wikitext 的 {{npc infobox}} 补全 type（Boss / Enemy …，原来灾厄 NPC 的 type 是空的）。
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_npc_images.go
//
// 设计要点（改之前先读）：
//  1. 只给「type 含 boss（不区分大小写）」的 NPC 下载图片，非 Boss 不浪费空间；
//  2. 脚本会自动幂等补 npcs.image_url 列（应用启动时也会补），不用先手跑 SQL；
//  3. 原版：Cargo API `NPCs.image` 直接给文件链接（如 Eye of Cthulhu (Phase 1).gif），按 npcid 分批查；
//  4. 灾厄：wiki 无 NPC Cargo 表，批量抓 prop=revisions 解析第一块 {{npc infobox}}：
//     image / imagealt / 缺省用页面名.png（如 Calamitas Clone.png），共享文件（如 Moon Lord.png）
//     在 calamitymod 域名会 404，自动回退 terraria.wiki.gg 下载；
//  5. 下载到 frontend/public/bosses/<source>_<id>_<slug>.<ext>，库里存 /bosses/xxx；
//     本地文件已存在且非空就跳过下载（可中断续跑），DB 更新幂等；
//  6. 改完图片后要重新 wails3 build 才会打进 exe；
//  7. 前缀 fni 避免与其他 scripts 脚本的包级标识符重名。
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
	fniVanillaAPI  = "https://terraria.wiki.gg/api.php"
	fniCalamityAPI = "https://calamitymod.wiki.gg/api.php"
	fniUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	fniOutDir      = "frontend/public/bosses"
	fniURLPrefix   = "/bosses/"
	fniBatchSize   = 20
	fniPauseMs     = 400
	fniMaxBytes    = 5 << 20
)

type fniNPC struct {
	ID        int
	Source    string
	SourceID  string // 原版 = npcid；灾厄 = wiki 页面名
	Name      string
	NameZH    string
	Type      string
	ImageURL  string
	SourceURL string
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
	if err := fniEnsureColumn(db); err != nil {
		log.Fatal("补 npcs.image_url 列失败:", err)
	}
	if err := os.MkdirAll(fniOutDir, 0o755); err != nil {
		log.Fatal("创建目录失败:", err)
	}

	client := &http.Client{Timeout: 40 * time.Second}
	upd, err := db.Prepare("UPDATE npcs SET image_url=?, type=CASE WHEN ?<>'' THEN ? ELSE type END WHERE id=?")
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer upd.Close()

	// ===== 灾厄：抓 type + 图片 =====
	calRows, err := fniLoad(db, "SELECT id,source_id,name,name_zh,COALESCE(type,''),COALESCE(image_url,'') "+
		"FROM npcs WHERE source='calamity' AND (type='' OR (LOWER(type) LIKE '%boss%' AND image_url='')) ORDER BY id")
	if err != nil {
		log.Fatal("读取灾厄 NPC 失败:", err)
	}
	fmt.Printf("灾厄待处理 NPC：%d 个\n", len(calRows))
	calBossOK, calBossFail, calTypeOnly, calNoPage := 0, 0, 0, 0
	for start := 0; start < len(calRows); start += fniBatchSize {
		end := start + fniBatchSize
		if end > len(calRows) {
			end = len(calRows)
		}
		batch := calRows[start:end]
		pages := fniFetchCalamityWikitext(client, batch)
		for _, n := range batch {
			pg, ok := pages[n.SourceID]
			if !ok || strings.TrimSpace(pg.Text) == "" {
				calNoPage++
				continue
			}
			typ := fniParseType(pg.Text)
			if typ != "" {
				if _, err := upd.Exec(n.ImageURL, typ, typ, n.ID); err != nil {
					log.Printf("  [UPDATE 失败] %s: %v", n.SourceID, err)
				}
			}
			if !strings.Contains(strings.ToLower(typ), "boss") {
				calTypeOnly++
				continue
			}
			imgURL := ""
			if n.ImageURL == "" {
				cands := fniCalamityImageCandidates(pg.Text, pg.FinalTitle)
				imgURL = fniDownloadFirst(client, "calamity", n.ID, cands)
				if imgURL == "" {
					calBossFail++
					fmt.Printf("  [Boss 无图] %s（候选：%s）\n", pg.FinalTitle, strings.Join(cands, ", "))
					continue
				}
			} else {
				imgURL = n.ImageURL
			}
			if _, err := upd.Exec(imgURL, typ, typ, n.ID); err != nil {
				log.Printf("  [UPDATE 失败] %s: %v", pg.FinalTitle, err)
				continue
			}
			calBossOK++
		}
		fmt.Printf("  灾厄 %d/%d 批：Boss 图 %d，无图 %d，仅补 type %d，无页面 %d\n",
			end/fniBatchSize+1, (len(calRows)+fniBatchSize-1)/fniBatchSize, calBossOK, calBossFail, calTypeOnly, calNoPage)
		if end < len(calRows) {
			time.Sleep(fniPauseMs * time.Millisecond)
		}
	}

	// ===== 原版：只处理 type 已含 boss 的 =====
	vanRows, err := fniLoad(db, "SELECT id,source_id,name,name_zh,COALESCE(type,''),COALESCE(image_url,'') "+
		"FROM npcs WHERE source='vanilla' AND LOWER(type) LIKE '%boss%' AND image_url='' ORDER BY id")
	if err != nil {
		log.Fatal("读取原版 Boss 失败:", err)
	}
	fmt.Printf("原版待填图 Boss：%d 个\n", len(vanRows))
	vanOK, vanFail := 0, 0
	for start := 0; start < len(vanRows); start += fniBatchSize {
		end := start + fniBatchSize
		if end > len(vanRows) {
			end = len(vanRows)
		}
		batch := vanRows[start:end]
		files := fniFetchVanillaImages(client, batch)
		for _, n := range batch {
			file := files[n.SourceID]
			if file == "" {
				vanFail++
				fmt.Printf("  [原版无图] %s\n", n.Name)
				continue
			}
			imgURL := fniDownloadFirst(client, "vanilla", n.ID, []string{file})
			if imgURL == "" {
				vanFail++
				fmt.Printf("  [下载失败] %s（%s）\n", n.Name, file)
				continue
			}
			if _, err := upd.Exec(imgURL, "", "", n.ID); err != nil {
				log.Printf("  [UPDATE 失败] %s: %v", n.Name, err)
				continue
			}
			vanOK++
		}
		fmt.Printf("  原版 %d/%d 批：成功 %d，失败 %d\n",
			end/fniBatchSize+1, (len(vanRows)+fniBatchSize-1)/fniBatchSize, vanOK, vanFail)
		if end < len(vanRows) {
			time.Sleep(fniPauseMs * time.Millisecond)
		}
	}

	fmt.Printf("\n完成：灾厄 Boss 出图 %d、无图 %d；原版 Boss 出图 %d、失败 %d。\n", calBossOK, calBossFail, vanOK, vanFail)
	fmt.Printf("图片目录：%s（已存的会跳过；新图需重新 wails3 build 才打进 exe）\n", fniOutDir)
}

func fniEnsureColumn(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.COLUMNS " +
		"WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='npcs' AND COLUMN_NAME='image_url'").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec("ALTER TABLE npcs ADD COLUMN image_url VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'NPC样图(本地 /bosses/...)'")
	return err
}

func fniLoad(db *sql.DB, query string) ([]fniNPC, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fniNPC
	for rows.Next() {
		var n fniNPC
		if err := rows.Scan(&n.ID, &n.SourceID, &n.Name, &n.NameZH, &n.Type, &n.ImageURL); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ===== 灾厄 wikitext =====

type fniCalamityPage struct {
	Text       string
	FinalTitle string
}

type fniRevResp struct {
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

// fniFetchCalamityWikitext 批量抓 wikitext，按原始 source_id 返回（处理 normalized + redirects）。
func fniFetchCalamityWikitext(client *http.Client, batch []fniNPC) map[string]fniCalamityPage {
	out := make(map[string]fniCalamityPage)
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

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fniCalamityAPI+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  灾厄请求构造失败：%v", err)
		return out
	}
	req.Header.Set("User-Agent", fniUA)
	req.Header.Set("Referer", "https://calamitymod.wiki.gg/")
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("  灾厄请求失败：%v", err)
		return out
	}
	var data fniRevResp
	err = json.NewDecoder(resp.Body).Decode(&data)
	resp.Body.Close()
	if err != nil {
		log.Printf("  灾厄 JSON 解析失败：%v", err)
		return out
	}
	if data.Error != nil {
		log.Printf("  灾厄 API 错误 %s: %s", data.Error.Code, data.Error.Info)
		return out
	}

	// 最终标题规范化 → 原始 source_id
	normToOrig := make(map[string]string, len(batch))
	for _, n := range batch {
		normToOrig[fniNorm(n.SourceID)] = n.SourceID
	}
	for _, nz := range data.Query.Normalized {
		if orig, ok := normToOrig[fniNorm(nz.From)]; ok {
			normToOrig[fniNorm(nz.To)] = orig
		}
	}
	for _, r := range data.Query.Redirects {
		if orig, ok := normToOrig[fniNorm(r.From)]; ok {
			normToOrig[fniNorm(r.To)] = orig
		}
	}
	for _, pg := range data.Query.Pages {
		if pg.Missing || len(pg.Revisions) == 0 {
			continue
		}
		orig, ok := normToOrig[fniNorm(pg.Title)]
		if !ok {
			continue
		}
		out[orig] = fniCalamityPage{Text: pg.Revisions[0].Slots.Main.Content, FinalTitle: pg.Title}
	}
	return out
}

func fniNorm(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "_"))
}

var (
	fniInfoboxRe = regexp.MustCompile(`(?is)\{\{\s*npc infobox\b(.*?)\n\}\}`)
	fniTypeRe    = regexp.MustCompile(`(?im)^\s*\|\s*type\s*=\s*([^\n]*)$`)
	fniImageRe   = regexp.MustCompile(`(?im)^\s*\|\s*image\s*=\s*([^\n]*)$`)
	fniImgAltRe  = regexp.MustCompile(`(?im)^\s*\|\s*imagealt\s*=\s*([^\n]*)$`)
	fniFileRe    = regexp.MustCompile(`\[\[\s*File:([^|\]]+)`)
	fniCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	fniLinkRe    = regexp.MustCompile(`\[\[(?:[^|\]]*\|)?([^\]]+)\]\]`)
)

func fniFirstInfobox(raw string) string {
	m := fniInfoboxRe.FindStringSubmatch(raw)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// fniParseType 从第一块 npc infobox 取 type（如 Boss / Enemy）。
func fniParseType(raw string) string {
	block := fniFirstInfobox(raw)
	if block == "" {
		return ""
	}
	m := fniTypeRe.FindStringSubmatch(block)
	if len(m) < 2 {
		return ""
	}
	v := fniCleanField(m[1])
	if r := []rune(v); len(r) > 60 {
		v = string(r[:60])
	}
	return v
}

func fniCleanField(s string) string {
	s = fniCommentRe.ReplaceAllString(s, "")
	if i := strings.IndexAny(s, "<\n"); i >= 0 {
		s = s[:i]
	}
	s = fniLinkRe.ReplaceAllString(s, "$1")
	return strings.TrimSpace(s)
}

// fniParseImageFile 取 infobox 的 image / imagealt 里的文件名（没有就返回空，由调用方用页面名兜底）。
func fniParseImageFile(block string, re *regexp.Regexp) string {
	m := re.FindStringSubmatch(block)
	if len(m) < 2 {
		return ""
	}
	v := fniCommentRe.ReplaceAllString(m[1], "")
	if fm := fniFileRe.FindStringSubmatch(v); len(fm) > 1 {
		return strings.TrimSpace(fm[1])
	}
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, "{{") || strings.Contains(v, "[[") {
		return ""
	}
	return v
}

// fniCalamityImageCandidates 返回按优先级排列的候选文件名：显式 image/imagealt 优先，再试页面名 png/gif。
func fniCalamityImageCandidates(raw, finalTitle string) []string {
	block := fniFirstInfobox(raw)
	var cands []string
	if block != "" {
		for _, re := range []*regexp.Regexp{fniImageRe, fniImgAltRe} {
			if f := fniParseImageFile(block, re); f != "" {
				cands = append(cands, f)
				break
			}
		}
	}
	for _, ext := range []string{".png", ".gif"} {
		cands = append(cands, strings.TrimSpace(finalTitle)+ext)
	}
	// 去重并保持顺序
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

// ===== 原版 Cargo 图片 =====

type fniCargoResp struct {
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

// fniFetchVanillaImages 按 npcid 批量查 Cargo NPCs.image，返回 npcid → 文件名。
func fniFetchVanillaImages(client *http.Client, batch []fniNPC) map[string]string {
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

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fniVanillaAPI+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  原版请求构造失败：%v", err)
		return out
	}
	req.Header.Set("User-Agent", fniUA)
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("  原版请求失败：%v", err)
		return out
	}
	var data fniCargoResp
	err = json.NewDecoder(resp.Body).Decode(&data)
	resp.Body.Close()
	if err != nil {
		log.Printf("  原版 JSON 解析失败：%v", err)
		return out
	}
	if data.Error != nil {
		log.Printf("  原版 API 错误 %s: %s", data.Error.Code, data.Error.Info)
		return out
	}
	for _, r := range data.CargoQuery {
		if m := fniFileRe.FindStringSubmatch(r.Title.Image); len(m) > 1 {
			out[r.Title.NpcID] = strings.TrimSpace(m[1])
		}
	}
	return out
}

// ===== 下载 =====

func fniDownloadFirst(client *http.Client, source string, id int, candidates []string) string {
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
		stem := fniSlug(strings.TrimSuffix(base, path.Ext(base)))
		if stem == "" {
			stem = fmt.Sprintf("npc_%d", id)
		}
		if len(stem) > 60 {
			stem = stem[:60]
		}
		local := fmt.Sprintf("%s_%d_%s%s", source, id, stem, ext)
		outPath := filepath.Join(fniOutDir, local)
		if st, err := os.Stat(outPath); err == nil && st.Size() > 0 {
			return fniURLPrefix + local
		}
		escaped := url.PathEscape(base)
		for _, host := range hosts {
			req, err := http.NewRequest(http.MethodGet, host+escaped, nil)
			if err != nil {
				continue
			}
			req.Header.Set("User-Agent", fniUA)
			req.Header.Set("Referer", strings.TrimSuffix(host, "images/"))
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			ct := resp.Header.Get("Content-Type")
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
				resp.Body.Close()
				continue
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, fniMaxBytes+1))
			resp.Body.Close()
			if err != nil || len(body) == 0 || len(body) > fniMaxBytes {
				continue
			}
			if err := os.WriteFile(outPath, body, 0o644); err != nil {
				log.Printf("  [写入失败] %s: %v", outPath, err)
				continue
			}
			return fniURLPrefix + local
		}
	}
	return ""
}

func fniSlug(s string) string {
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
