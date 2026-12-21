// 阶段 A：从灾厄英文 wiki 抓 Guide 命名空间攻略页，清洗 wikitext 后切块写入 documents
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_calamity_guides.go
//
// 与 fetch_guides.go 的关键差异：
//  1. 灾厄 wiki 的 prop=extracts 不可靠 → 走 prop=revisions 拿 wikitext 自己清洗
//  2. wikitext 脏：模板 {{...}}、内链 [[...]]、斜体 ”、HTML 实体 &#39;
//  3. 全英文入库，source='calamity_guides'，靠 prompt 让模型翻译后呈现
//
// 所有全局符号带 cg 前缀（calamity guides），避免与 scripts 目录其他 main 文件重名。
package main

import (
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
	cgAPIURL  = "https://calamitymod.wiki.gg/api.php"
	cgUA      = "TerrariaHelper/0.9 (personal study project)"
	cgNS      = "10000" // Guide 命名空间编号（已用 siteinfo 确认）
	cgMinLen  = 60      // 块最短字符数（rune）
	cgPauseMs = 400     // 请求间隔，对公共 wiki 友好
)

// ---------- 响应结构体 ----------

type cgAllPagesResp struct {
	Query struct {
		AllPages []struct {
			Title string `json:"title"`
		} `json:"allpages"`
	} `json:"query"`
	Continue struct {
		APContinue string `json:"apcontinue"`
	} `json:"continue"`
}

type cgRevisionsResp struct {
	Query struct {
		Pages []struct {
			Title     string `json:"title"`
			Revisions []struct {
				Slots struct {
					Main struct {
						Content string `json:"content"`
					} `json:"main"`
				} `json:"slots"`
			} `json:"revisions"`
		} `json:"pages"`
	} `json:"query"`
}

// ---------- 清洗正则（包级编译一次） ----------

var (
	cgSkipTmplRe   = regexp.MustCompile(`(?i)\{\{\s*(?:guide header|#lst|guides|language info|dablink)(?:[\s|}]|$)`)
	cgItemTmplRe   = regexp.MustCompile(`(?i)\{\{item\|([^|}]+)[^}]*\}\}`) // {{item|名字|...}} → 名字
	cgDvTmplRe     = regexp.MustCompile(`(?i)\{\{dv\|([^|}]+)[^}]*\}\}`)   // {{dv|第一值|...}} → 第一值
	cgWikiLinkRe   = regexp.MustCompile(`\[\[([^\]]+)\]\]`)                // [[A|B]] / [[A]] → 显示文本
	cgHtmlEntityRe = regexp.MustCompile(`&#(\d+);`)                        // &#39; → '
	cgBlankLineRe  = regexp.MustCompile(`\n{3,}`)
)

// cgStripTemplates 逐字符扫，按花括号深度跳过整个 {{...}} 模板（支持嵌套）。
func cgStripTemplates(s string) string {
	var out strings.Builder
	depth := 0
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '{' && s[i+1] == '{' {
			if depth == 0 && cgSkipTmplRe.MatchString(s[i:]) {
				// 导航类模板整块跳过
				d := 0
				for i < len(s) {
					if i+1 < len(s) && s[i] == '{' && s[i+1] == '{' {
						d++
						i += 2
						continue
					}
					if i+1 < len(s) && s[i] == '}' && s[i+1] == '}' {
						d--
						i += 2
						if d <= 0 {
							break
						}
						continue
					}
					i++
				}
				continue
			}
			depth++
			i += 2
			continue
		}
		if i+1 < len(s) && s[i] == '}' && s[i+1] == '}' {
			depth--
			i += 2
			continue
		}
		if depth == 0 {
			out.WriteByte(s[i])
		}
		i++
	}
	return out.String()
}

// cgCleanWikitext 把一篇 wikitext 洗成带章节标记的纯文本
func cgCleanWikitext(raw string) string {
	s := raw
	// 1. item 模板先取物品名，dv 模板取第一个（普通模式）值——这两类含正文信息
	s = cgItemTmplRe.ReplaceAllString(s, "$1")
	s = cgDvTmplRe.ReplaceAllString(s, "$1")
	// 2. 剥离剩余模板（导航类丢弃，其余按深度剔除残留花括号）
	s = cgStripTemplates(s)
	// 3. 内链取显示文本；过滤 File / Image / Category
	s = cgWikiLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := cgWikiLinkRe.FindStringSubmatch(m)[1]
		lower := strings.ToLower(inner)
		if strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "image:") || strings.HasPrefix(lower, "category:") {
			return ""
		}
		if i := strings.Index(inner, "|"); i >= 0 {
			return inner[i+1:]
		}
		return inner
	})
	// 4. 斜体/粗体标记、HTML 实体
	s = strings.ReplaceAll(s, "''", "")
	s = cgHtmlEntityRe.ReplaceAllStringFunc(s, func(m string) string {
		code, _ := strconv.Atoi(cgHtmlEntityRe.FindStringSubmatch(m)[1])
		return string(rune(code))
	})
	s = html.UnescapeString(s)
	return cgBlankLineRe.ReplaceAllString(s, "\n\n")
}

// cgSplitChunks 按 == 章节标题切块，保留章节名；单块超长时按空行二次切
func cgSplitChunks(cleaned string) []string {
	const maxRunes = 800
	var chunks []string
	var section string
	var buf strings.Builder

	flush := func() {
		s := strings.TrimSpace(buf.String())
		if len([]rune(s)) >= cgMinLen {
			prefix := ""
			if section != "" {
				prefix = "【" + section + "】\n"
			}
			chunks = append(chunks, prefix+s)
		}
		buf.Reset()
	}

	for _, line := range strings.Split(cleaned, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "==") && strings.HasSuffix(t, "==") {
			flush()
			section = strings.Trim(t, "= ")
			continue
		}
		if t == "" && len([]rune(buf.String())) >= maxRunes {
			flush()
			continue
		}
		buf.WriteString(t)
		buf.WriteString("\n")
		if len([]rune(buf.String())) > maxRunes*2 {
			flush()
		}
	}
	flush()
	return chunks
}

func cgGetJSON(client *http.Client, p url.Values, target interface{}) error {
	p.Set("format", "json")
	p.Set("formatversion", "2")
	req, err := http.NewRequest("GET", cgAPIURL+"?"+p.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", cgUA)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

// cgListTitles 分页列出 Guide 命名空间全部标题
func cgListTitles(client *http.Client) ([]string, error) {
	var titles []string
	var cont string
	for {
		p := url.Values{}
		p.Set("action", "query")
		p.Set("list", "allpages")
		p.Set("apnamespace", cgNS)
		p.Set("aplimit", "100")
		if cont != "" {
			p.Set("apcontinue", cont)
		}
		var out cgAllPagesResp
		if err := cgGetJSON(client, p, &out); err != nil {
			return nil, err
		}
		for _, pg := range out.Query.AllPages {
			titles = append(titles, pg.Title)
		}
		cont = out.Continue.APContinue
		if cont == "" {
			break
		}
		fmt.Printf("  已列标题 %d 篇...\n", len(titles))
		time.Sleep(time.Duration(cgPauseMs) * time.Millisecond)
	}
	return titles, nil
}

// cgFetchWikitext 逐篇取 wikitext（content 在 slots.main.content）
func cgFetchWikitext(client *http.Client, title string) (string, error) {
	p := url.Values{}
	p.Set("action", "query")
	p.Set("prop", "revisions")
	p.Set("rvprop", "content")
	p.Set("rvslots", "main")
	p.Set("redirects", "1")
	p.Set("titles", title)
	var out cgRevisionsResp
	if err := cgGetJSON(client, p, &out); err != nil {
		return "", err
	}
	for _, pg := range out.Query.Pages {
		if len(pg.Revisions) > 0 {
			return pg.Revisions[0].Slots.Main.Content, nil
		}
	}
	return "", nil
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// documents 表已由 fetch_guides.go 建好，这里只用 INSERT（幂等）
	stmt, err := db.Prepare("INSERT INTO documents (title,chunk_no,content,source_url,source) " +
		"VALUES (?,?,?,?,'calamity_guides') " +
		"ON DUPLICATE KEY UPDATE content=VALUES(content),source_url=VALUES(source_url)")
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	client := &http.Client{Timeout: 30 * time.Second}
	titles, err := cgListTitles(client)
	if err != nil {
		log.Fatal("列标题失败：", err)
	}
	fmt.Printf("灾厄 Guide 命名空间共 %d 篇\n", len(titles))

	totalPages, totalChunks := 0, 0
	for i, title := range titles {
		raw, err := cgFetchWikitext(client, title)
		if err != nil {
			log.Printf(" [%d] 抓取失败 %s：%v", i+1, title, err)
			continue
		}
		if raw == "" {
			log.Printf(" [%d] 空页面跳过 %s", i+1, title)
			continue
		}
		chunks := cgSplitChunks(cgCleanWikitext(raw))
		slug := url.PathEscape(strings.ReplaceAll(title, " ", "_"))
		srcURL := "https://calamitymod.wiki.gg/wiki/" + slug
		for n, chunk := range chunks {
			if _, err := stmt.Exec(title, n, chunk, srcURL); err != nil {
				log.Printf("  [块失败] %s#%d：%v", title, n, err)
				continue
			}
			totalChunks++
		}
		if len(chunks) > 0 {
			totalPages++
		}
		fmt.Printf(" 进度 %d/%d：%s → %d 块\n", i+1, len(titles), title, len(chunks))
		time.Sleep(time.Duration(cgPauseMs) * time.Millisecond)
	}
	fmt.Printf("\n完成：%d 篇攻略，%d 个文本块写入 documents（source=calamity_guides）。\n", totalPages, totalChunks)
}
