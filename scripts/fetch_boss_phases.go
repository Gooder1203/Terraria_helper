// fetch_boss_phases.go
// 从灾厄英文 wiki 的 Boss 页面抓「阶段机制」正文（Behavior / Attacks / 各 Phase / 难度差异 / Final Phase），
// 清洗成纯文本后按 Boss 写入 documents 表（source='calamity_phases'），供 search_guides 检索。
// 解决：数值有 stats_note，但「xx% 血量进二阶段、阶段变化、多出什么技能」在 Boss 页面正文里，库里原来没有。
//
// 用法：
//
//	$env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_boss_phases.go
//
// 设计要点（改之前先读）：
//  1. 只抓 type 含 boss 的灾厄 NPC（source='calamity'），按 source_id（wiki 页面名）批量抓 wikitext（每批 20）。
//  2. 章节：从顶级 == Behavior ==（没有则 Phases / Attacks）开始，到 Notes/Tips/Trivia/Quotes/Summons 等结束，
//     中间的三级小节（Attacks、Phase 1/2/3、Final Phase、In Expert/Revengeance/Death Mode 等）全部保留。
//  3. 模板：{{dv|普通|专家|复仇|大师|死亡}} / {{expert|…}} / {{revengeance|…}} / {{master|…}} / {{death|…}}
//     渲染成可读文本（如「50%（普通）」→「普通 50%」这种带档位名的形式，避免模型把不同难度阈值搞混）；
//     {{item|…}} 取物品名；其余模板剥离。内链、注释、ref、表格转文本。
//  4. 每个 Boss 切成最多 5 块（chunk），title = "Boss阶段机制：中文名（英文名）"，content 每块带所在小节标题；
//     这样 search_guides 检索 Boss 名时最多 6 条结果能拿全该 Boss 的阶段机制。
//  5. 重跑幂等：先 DELETE source='calamity_phases' 再插入（documents 表不存在时自动建）。
//  6. 前缀 fbp 避免与其他 scripts 脚本的包级标识符重名。
//  7. 版本对齐：默认抓 2.0.7.2（本机 CalamityMod.tmod 版本，2025-11-28 发布）当天及之前的页面修订，
//     不抓最新 wiki。原因：wiki 已更新到 2.2.x，机制/数值变了——如神吞钻入传送门进最终阶段的
//     血量在 2.0.7.2 是 60%，最新 wiki 写 65%；跟着最新 wiki 会把新版机制当成本机数据。
//     设环境变量 CALAMITY_WIKI_ASOF=<RFC3339 时间> 可改截止点，设为 latest 抓最新修订。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	fbpAPI    = "https://calamitymod.wiki.gg/api.php"
	fbpUA     = "TerrariaHelper/0.11 (personal study project)"
	fbpBatch  = 20
	fbpPause  = 350 * time.Millisecond
	fbpSource = "calamity_phases"
	fbpMaxChk = 5
	// fbpDefaultAsOf 本机 CalamityMod 2.0.7.2 的发布日期；抓该时间点及之前的页面修订。
	fbpDefaultAsOf = "2025-11-28T23:59:59Z"
)

type fbpNPC struct {
	ID       int
	SourceID string
	Name     string
	NameZH   string
	Type     string
}

type fbpPage struct {
	Title   string
	Content string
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
	if err := fbpEnsureTable(db); err != nil {
		log.Fatal("建 documents 表失败:", err)
	}

	rows, err := db.Query("SELECT id, source_id, name, COALESCE(name_zh,''), COALESCE(type,'') FROM npcs " +
		"WHERE source='calamity' AND source_id<>'' AND LOWER(COALESCE(type,'')) LIKE '%boss%' ORDER BY id")
	if err != nil {
		log.Fatal("读取灾厄 Boss 失败:", err)
	}
	var npcs []fbpNPC
	for rows.Next() {
		var n fbpNPC
		if err := rows.Scan(&n.ID, &n.SourceID, &n.Name, &n.NameZH, &n.Type); err != nil {
			log.Fatal("扫描 NPC 失败:", err)
		}
		npcs = append(npcs, n)
	}
	rows.Close()
	if len(npcs) == 0 {
		log.Fatal("没有 type 含 boss 的灾厄 NPC（请先跑 fetch_npc_images.go 补 type，或检查 npcs.type）")
	}
	fmt.Printf("灾厄 Boss 共 %d 个；页面版本截止：%s（默认对齐本机 2.0.7.2；可用 CALAMITY_WIKI_ASOF=latest 抓最新）\n",
		len(npcs), fbpEffectiveAsOf())

	// 幂等：清掉上次写入的阶段机制文档，再整批重写
	if _, err := db.Exec("DELETE FROM documents WHERE source = ?", fbpSource); err != nil {
		log.Fatal("清理旧阶段机制文档失败:", err)
	}
	ctx := context.Background()
	ins, err := db.PrepareContext(ctx, "INSERT INTO documents (title, chunk_no, content, source_url, source) VALUES (?,?,?,?,?) "+
		"ON DUPLICATE KEY UPDATE content=VALUES(content), source_url=VALUES(source_url)")
	if err != nil {
		log.Fatal("准备 INSERT 失败:", err)
	}
	defer ins.Close()

	client := &http.Client{Timeout: 45 * time.Second}
	okBoss, skipNoSection, skipEmpty, totalChunks := 0, 0, 0, 0
	for start := 0; start < len(npcs); start += fbpBatch {
		end := start + fbpBatch
		if end > len(npcs) {
			end = len(npcs)
		}
		batch := npcs[start:end]
		pages := fbpFetch(client, batch, 2)
		for _, n := range batch {
			pg, ok := pages[n.SourceID]
			if !ok || strings.TrimSpace(pg.Content) == "" {
				fmt.Printf("  [无页面/空] %s\n", n.SourceID)
				skipEmpty++
				continue
			}
			raw := fbpExtract(pg.Content)
			if raw == "" {
				skipNoSection++
				fmt.Printf("  [无机制章节] %s（%s）\n", n.NameZH, n.SourceID)
				continue
			}
			text := fbpClean(raw)
			text = fbpTidy(text)
			if len([]rune(text)) < 120 {
				skipEmpty++
				fmt.Printf("  [清洗后过短] %s（%d 字）\n", n.SourceID, len([]rune(text)))
				continue
			}
			title := fbpTitle(n)
			srcURL := "https://calamitymod.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(pg.Title, " ", "_"))
			chunks := fbpSplitChunks(text, fbpMaxChk)
			for i, c := range chunks {
				if _, err := ins.ExecContext(ctx, title, i, c, srcURL, fbpSource); err != nil {
					log.Printf("  [INSERT 失败] %s: %v", title, err)
					continue
				}
			}
			okBoss++
			totalChunks += len(chunks)
			fmt.Printf("  [OK] %-45s %5d 字 → %d 块\n", n.SourceID, len([]rune(text)), len(chunks))
		}
		if end < len(npcs) {
			time.Sleep(fbpPause)
		}
	}
	fmt.Printf("\n完成：%d 个 Boss 写入 %d 个文本块（source=%s）；无机制章节 %d，无页面/过短 %d。\n",
		okBoss, totalChunks, fbpSource, skipNoSection, skipEmpty)
}

func fbpEnsureTable(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS documents (
		id INT AUTO_INCREMENT PRIMARY KEY,
		title VARCHAR(255) NOT NULL,
		chunk_no INT NOT NULL DEFAULT 0,
		content TEXT NOT NULL,
		source_url VARCHAR(512) NOT NULL DEFAULT '',
		source VARCHAR(32) NOT NULL DEFAULT 'vanilla',
		UNIQUE KEY uq_doc (source, title, chunk_no)
	) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`)
	return err
}

// fbpTitle 文档标题：只用纯中文「首领阶段机制：中文名」。
// 中文回答不应出现英文，英文原名保留在 npcs.name 列供检索/英文模式，不写进标题。
func fbpTitle(n fbpNPC) string {
	zh := strings.TrimSpace(n.NameZH)
	if zh == "" {
		zh = strings.TrimSpace(n.Name)
	}
	return "首领阶段机制：" + zh
}

// ---------- wiki API ----------

type fbpRevisionsResp struct {
	Query struct {
		Normalized []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"normalized"`
		Redirects []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"redirects"`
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
	} `json:"query"`
	Error struct {
		Info string `json:"info"`
	} `json:"error"`
}

// fbpFetch 拉取一批 Boss 页面的 wikitext，返回 请求标题(=source_id) → 页面。
// 为对齐本机游戏版本，每页单独按截止时间取「当时最新的一次修订」（多标题查询不允许 rvstart，
// 只能一页一请求，约 0.35s/页）；截止时间之前的修订不存在时回退最新修订。
func fbpFetch(client *http.Client, npcs []fbpNPC, tries int) map[string]fbpPage {
	out := make(map[string]fbpPage, len(npcs))
	asOf := strings.TrimSpace(os.Getenv("CALAMITY_WIKI_ASOF"))
	if asOf == "" {
		asOf = fbpDefaultAsOf
	}
	for i, n := range npcs {
		if i > 0 {
			time.Sleep(fbpPause)
		}
		pg, ok := fbpFetchOne(client, n.SourceID, asOf, tries)
		if ok {
			out[n.SourceID] = pg
		}
	}
	return out
}

// fbpFetchOne 取单页 wikitext。asOf 为空或 "latest" 时取最新修订；
// 否则取 asOf 之前（含）最近一次修订；该时间点前页面不存在则自动回退最新修订。
func fbpFetchOne(client *http.Client, title, asOf string, tries int) (fbpPage, bool) {
	var lastErr error
	curAsOf := asOf
	for t := 0; t < tries; t++ {
		q := url.Values{}
		q.Set("action", "query")
		q.Set("prop", "revisions")
		q.Set("rvprop", "content")
		q.Set("rvslots", "main")
		q.Set("redirects", "1")
		q.Set("titles", title)
		if curAsOf != "" && curAsOf != "latest" {
			q.Set("rvstart", curAsOf)
			q.Set("rvdir", "older")
			q.Set("rvlimit", "1")
		}
		q.Set("format", "json")
		q.Set("formatversion", "2")
		req, err := http.NewRequest("GET", fbpAPI+"?"+q.Encode(), nil)
		if err != nil {
			lastErr = err
			break
		}
		req.Header.Set("User-Agent", fbpUA)
		r, err := client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(1500 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d", r.StatusCode)
			time.Sleep(1500 * time.Millisecond)
			continue
		}
		var resp fbpRevisionsResp
		if err := json.Unmarshal(body, &resp); err != nil {
			lastErr = err
			time.Sleep(1500 * time.Millisecond)
			continue
		}
		if len(resp.Query.Pages) == 0 {
			return fbpPage{}, false
		}
		p := resp.Query.Pages[0]
		if p.Missing || len(p.Revisions) == 0 {
			// 截止时间早于页面创建：回退抓最新修订（下一次循环仍算一次尝试）
			if curAsOf != "" && curAsOf != "latest" {
				curAsOf = "latest"
				continue
			}
			return fbpPage{}, false
		}
		return fbpPage{Title: p.Title, Content: p.Revisions[0].Slots.Main.Content}, true
	}
	if lastErr != nil {
		log.Printf("  [拉取失败] %s: %v", title, lastErr)
	}
	return fbpPage{}, false
}

// fbpEffectiveAsOf 当前生效的版本截止时间（给日志/说明用）。
func fbpEffectiveAsOf() string {
	if v := strings.TrimSpace(os.Getenv("CALAMITY_WIKI_ASOF")); v != "" {
		return v
	}
	return fbpDefaultAsOf
}

// ---------- 章节抽取 ----------

var fbpWikiLink = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// fbpParseHeading 解析 wiki 标题行（== X ==），返回等号级数（2 就是顶级章节）和标题文本。
// Go 的 regexp 不支持反向引用 \1，所以手写判断。
func fbpParseHeading(line string) (int, string, bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "=") || !strings.HasSuffix(t, "=") {
		return 0, "", false
	}
	n := 0
	for n < len(t) && t[n] == '=' {
		n++
	}
	if n < 2 {
		return 0, "", false
	}
	body := strings.TrimRight(t[n:], "=")
	tail := len(t[n:]) - len(body)
	if tail < n {
		return 0, "", false
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, "", false
	}
	return n, body, true
}

// fbpPlainHeading 把标题里的 wiki 标记去掉，用于判断章节名（Behavior / Notes / In Revengeance Mode…）。
func fbpPlainHeading(s string) string {
	s = fbpWikiLink.ReplaceAllStringFunc(s, func(m string) string {
		inner := fbpWikiLink.FindStringSubmatch(m)[1]
		if i := strings.Index(inner, "|"); i >= 0 {
			return inner[i+1:]
		}
		return inner
	})
	s = strings.ReplaceAll(s, "''", "")
	return strings.TrimSpace(s)
}

// fbpEndSections 抓取到这些顶级章节就停止（后面是攻略/冷知识/召唤表等）。
var fbpEndSections = map[string]bool{
	"notes": true, "tips": true, "trivia": true, "quotes": true, "gallery": true,
	"aftermath": true, "resistances": true, "gearing up": true, "summons": true,
	"enemies": true, "achievements": true, "history": true, "see also": true,
}

// fbpExtract 抽取页面里描述阶段机制的章节原文：从 Behavior（缺省 Phases / Attacks）开始，
// 到 Notes/Tips/Trivia 等结束；中间的子节（Phase 1/2、Final Phase、Expert/Revengeance/Death…）全部保留。
// 页面没有这些章节则返回空。
func fbpExtract(wikitext string) string {
	lines := strings.Split(wikitext, "\n")
	type sec struct {
		start int // 标题所在行
		name  string
	}
	var secs []sec
	for i, l := range lines {
		n, name, ok := fbpParseHeading(l)
		if !ok || n != 2 { // 只看顶级 == 标题
			continue
		}
		secs = append(secs, sec{i, strings.ToLower(fbpPlainHeading(name))})
	}
	startIdx := -1
	for _, want := range []string{"behavior", "phases", "attacks"} {
		for i, s := range secs {
			if s.name == want {
				startIdx = i
				break
			}
		}
		if startIdx >= 0 {
			break
		}
	}
	if startIdx < 0 {
		return ""
	}
	endLine := len(lines)
	for _, s := range secs[startIdx+1:] {
		if fbpEndSections[s.name] {
			endLine = s.start
			break
		}
	}
	if endLine <= secs[startIdx].start {
		return ""
	}
	return strings.Join(lines[secs[startIdx].start:endLine], "\n")
}

// ---------- wikitext 清洗 ----------

var (
	fbpInnerTmplRe = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	fbpRefRe       = regexp.MustCompile(`(?s)<ref[^>]*>.*?</ref>|<ref[^>]*/>`)
	fbpCommentRe   = regexp.MustCompile(`(?s)<!--.*?-->`)
	fbpGalleryRe   = regexp.MustCompile(`(?is)<gallery[^>]*>.*?</gallery>`)
	fbpBrRe        = regexp.MustCompile(`(?i)<br\s*/?>`)
	fbpTagRe       = regexp.MustCompile(`<[^>]+>`)
	fbpExtLinkRe   = regexp.MustCompile(`\[https?://[^\]]*\]`)
	fbpEntityRe    = regexp.MustCompile(`&#(\d+);`)
)

// fbpClean 把机制章节的 wikitext 洗成纯文本。
func fbpClean(s string) string {
	s = fbpCommentRe.ReplaceAllString(s, "")
	s = fbpRefRe.ReplaceAllString(s, "")
	s = fbpGalleryRe.ReplaceAllString(s, "")
	s = fbpBrRe.ReplaceAllString(s, "\n")

	// 1) 模板：从最内层开始反复渲染，直到没有嵌套模板（防死循环上限 60 轮）
	for i := 0; i < 60 && strings.Contains(s, "{{"); i++ {
		next := fbpInnerTmplRe.ReplaceAllStringFunc(s, func(m string) string {
			return fbpRenderTemplate(m[2 : len(m)-2])
		})
		if next == s {
			break
		}
		s = next
	}
	// 残留的孤立花括号（模板不配对的残渣）去掉
	s = strings.ReplaceAll(s, "{{", "")
	s = strings.ReplaceAll(s, "}}", "")

	// 2) 内链：[[File:..]] / [[Category:..]] 删除，其余取显示文本
	s = fbpWikiLink.ReplaceAllStringFunc(s, func(m string) string {
		inner := fbpWikiLink.FindStringSubmatch(m)[1]
		lower := strings.ToLower(inner)
		for _, p := range []string{"file:", "image:", "category:", "media:"} {
			if strings.HasPrefix(lower, p) {
				return ""
			}
		}
		if i := strings.Index(inner, "|"); i >= 0 {
			return inner[i+1:]
		}
		if i := strings.Index(inner, "#"); i >= 0 {
			return inner[:i]
		}
		return inner
	})

	// 3) 外链 [https://... 文本] → 文本（无文本的直接去掉）
	s = fbpExtLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(m[1 : len(m)-1])
		if i := strings.IndexAny(inner, " \t"); i >= 0 {
			return inner[i+1:]
		}
		return ""
	})

	// 4) HTML 标签、实体、粗斜体
	s = fbpTagRe.ReplaceAllString(s, "")
	s = fbpEntityRe.ReplaceAllStringFunc(s, func(m string) string {
		code, _ := strconv.Atoi(fbpEntityRe.FindStringSubmatch(m)[1])
		if code <= 0 || code > 0x10FFFF {
			return m
		}
		return string(rune(code))
	})
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "''", "")

	return s
}

// fbpTidy 把清洗后的文本整理成适合给 LLM 读的样子：标题转【】、表格转行文本、压缩空行。
func fbpTidy(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	inTable := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "{|") {
			inTable = true
			continue
		}
		if strings.HasPrefix(t, "|}") {
			inTable = false
			continue
		}
		if inTable {
			if strings.HasPrefix(t, "|-") || t == "" {
				continue
			}
			if strings.HasPrefix(t, "!") || strings.HasPrefix(t, "|") {
				t = fbpTableRow(t)
				if t == "" {
					continue
				}
				out = append(out, t)
				continue
			}
		}
		// 标题行（2~6 级）→ 【标题】
		if _, name, ok := fbpParseHeading(t); ok {
			if name = strings.TrimSpace(fbpPlainHeading(name)); name != "" {
				out = append(out, "【"+name+"】")
			}
			continue
		}
		out = append(out, strings.TrimRight(l, " \t"))
	}
	// 压缩连续空行
	var sb strings.Builder
	blank := 0
	for _, l := range out {
		if strings.TrimSpace(l) == "" {
			blank++
			if blank > 1 {
				continue
			}
			sb.WriteString("\n")
			continue
		}
		blank = 0
		sb.WriteString(strings.TrimSpace(l))
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// fbpTableRow 把表格行（! 或 | 开头）转成 "单元格；单元格" 文本；去掉 colspan/rowspan 等属性。
func fbpTableRow(t string) string {
	// 先按多单元格分隔符拆（!! 表头多列，|| 数据多列）
	t = strings.ReplaceAll(t, "!!", "||")
	cells := strings.Split(t, "||")
	var parts []string
	for _, c := range cells {
		c = strings.TrimLeft(strings.TrimSpace(c), "!|")
		// 单元格属性（colspan=2 | 文本）：属性里含 "=" 时取竖线后的文本
		if i := strings.Index(c, "|"); i >= 0 && strings.Contains(c[:i], "=") {
			c = c[i+1:]
		}
		c = strings.TrimSpace(c)
		if c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, "；")
}

// fbpSlotNames {{dv}} 前五个位置参数的难度名。
var fbpSlotNames = [5]string{"普通", "专家", "复仇", "大师", "死亡"}

// fbpRenderTemplate 渲染一个（已无嵌套的）模板。
//   - {{dv|普通|专家|复仇|大师|死亡}} → 只出现普通档时直接给值，否则 "普通 50%/复仇 75%"（跳过空位与命名参数）
//   - {{expert|…}}/{{revengeance|…}}/{{master|…}}/{{death|…}}/{{normal|…}} → "专家模式：…"
//   - {{defense damage}} → 防御伤害
//   - {{item|…}}/{{npc|…}}/{{buff|…}}/{{debuff|…}}/{{image|…}} → 第一个非命名参数（物品/怪物/效果名）
//   - 其他模板：丢弃（无信息量或纯样式）
func fbpRenderTemplate(inner string) string {
	parts := strings.Split(inner, "|")
	if len(parts) == 0 {
		return ""
	}
	name := strings.ToLower(strings.TrimSpace(parts[0]))
	name = strings.TrimPrefix(name, "template:")
	// 统一空白
	name = strings.Join(strings.Fields(name), " ")
	args := parts[1:]
	pos := func() []string {
		var out []string
		for _, a := range args {
			a = strings.TrimSpace(a)
			if a == "" || strings.Contains(a, "=") {
				continue
			}
			out = append(out, a)
		}
		return out
	}
	switch name {
	case "dv":
		// 位置位保留难度语义：逐位看，空位/命名参数跳过
		idx := 0
		var vals []string
		var names []string
		firstIsNormal := false
		for _, a := range args {
			a = strings.TrimSpace(a)
			if idx >= 5 {
				break
			}
			if a != "" && !strings.Contains(a, "=") {
				if idx == 0 {
					firstIsNormal = true
				}
				vals = append(vals, a)
				names = append(names, fbpSlotNames[idx])
			}
			idx++
		}
		if len(vals) == 0 {
			return ""
		}
		if len(vals) == 1 && firstIsNormal {
			return vals[0]
		}
		var items []string
		for i := range vals {
			items = append(items, names[i]+" "+vals[i])
		}
		return strings.Join(items, "/")
	case "expert", "revengeance", "master", "death", "normal":
		p := pos()
		if len(p) == 0 {
			return ""
		}
		label := map[string]string{
			"expert": "专家模式", "revengeance": "复仇模式", "master": "大师模式",
			"death": "死亡模式", "normal": "普通模式",
		}[name]
		return label + "：" + p[len(p)-1]
	case "defense damage":
		return "防御伤害"
	case "item", "npc", "buff", "debuff", "image", "itemimage", "npc infobox", "eicons", "icon":
		if name == "eicons" || name == "icon" || name == "itemimage" || name == "image" {
			return ""
		}
		p := pos()
		if len(p) == 0 {
			return ""
		}
		v := p[0]
		// {{item|#Some Anchor}} 这类锚点不是物品名
		if strings.HasPrefix(v, "#") {
			return ""
		}
		return v
	}
	return ""
}

// fbpSplitChunks 把正文切成最多 max 块：优先按行边界累积，单块目标 = max(1200 字, 总字数/max)。
// 这样普通 Boss 1~3 块、超长页面（Exo Mechs 等）也能被 search_guides 一次检索（limit 6）取全。
func fbpSplitChunks(text string, max int) []string {
	total := len([]rune(text))
	size := total / max
	if size < 1200 {
		size = 1200
	}
	lines := strings.Split(text, "\n")
	var chunks []string
	var b strings.Builder
	cur := 0
	flush := func() {
		if s := strings.TrimSpace(b.String()); s != "" {
			chunks = append(chunks, s)
		}
		b.Reset()
		cur = 0
	}
	for _, l := range lines {
		n := len([]rune(l)) + 1
		if cur > 0 && cur+n > size {
			flush()
		}
		b.WriteString(l)
		b.WriteString("\n")
		cur += n
	}
	flush()
	// 行边界导致略超 max 时，把最后几块合并（合并后的块不超过 ~2*size，可接受）
	for len(chunks) > max {
		merged := chunks[len(chunks)-2] + "\n" + chunks[len(chunks)-1]
		chunks = append(chunks[:len(chunks)-2], merged)
	}
	return chunks
}
