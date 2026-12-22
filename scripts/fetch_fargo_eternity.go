// fetch_fargo_eternity.go —— 抓 Fargo 永恒模式（Eternity Mode）35 个页面的正文，
// 清洗后切块入 documents（source='fargo_eternity'），复用 search_guides 检索链路。
//
// 为什么走 documents 而非 npcs 数值列：
//   永恒模式改的是机制（攻击模式、debuff、阶段转换），不是简单的数值倍率，
//   硬塞进 npcs 的 life/damage 列会丢失信息且容易误导。叙事型知识走 RAG 更合适。
//
// 设计要点：
//  1. action=query&list=search 找 intitle:"Eternity Mode" 的页面（35 个）
//  2. action=parse&prop=wikitext 逐页抓原文（extracts 在该 wiki 不可靠）
//  3. 清洗：去掉导航/信息框模板、保留 == 小节标题与正文、去内链标记/HTML
//  4. 按 == 小节切块，每块 ≤1200 字符；标题注入中英关键词便于 LIKE 命中
//  5. 幂等：UNIQUE(source,title,chunk_no) + ON DUPLICATE KEY UPDATE
//
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_fargo_eternity.go
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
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
	feAPIURL  = "https://fargosmods.wiki.gg/api.php"
	feUA      = "TerrariaHelper/0.6 (personal study project; contact: local)"
	fePauseMs = 400
	feMaxChunk = 1200
	feMinLen  = 40
)

var (
	feWikiLinkRe  = regexp.MustCompile(`\[\[([^\]\|#]+)(?:\|([^\]]+))?\]\]`)
	feHTMLRe      = regexp.MustCompile(`<[^>]*>`)
	feEntityRe    = regexp.MustCompile(`&#(\d+);|&#x([0-9a-fA-F]+);|&[a-z]+;`)
	feQuoteRe     = regexp.MustCompile(`'{2,}`)
	feSectionRe   = regexp.MustCompile(`^==+\s*(.+?)\s*==+\s*$`)
	feHeaderRe    = regexp.MustCompile(`\{\{[^}]*\}\}`) // 简单模板（嵌套不完美，够用）
	feTmplWithVal = regexp.MustCompile(`\{\{[^|}]*\|([^}]*)\}\}`) // {{TrueMasomode|80%}} → 80%
	feTmplPlain   = regexp.MustCompile(`\{\{[^}]*\}\}`)            // 无参数模板 → 删
)

type fePage struct {
	Title string
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	client := &http.Client{Timeout: 30 * time.Second}

	fmt.Println("=== 第1步：搜索永恒模式页面 ===")
	pages := searchEternityPages(client)
	fmt.Printf("找到 %d 个页面\n", len(pages))

	fmt.Println("=== 第2步：清旧数据（幂等）===")
	if _, err := db.Exec("DELETE FROM documents WHERE source='fargo_eternity'"); err != nil {
		log.Fatal(err)
	}

	stmt, err := db.Prepare(`INSERT INTO documents (title,chunk_no,content,source_url,source)
		VALUES (?,?,?,?,'fargo_eternity')
		ON DUPLICATE KEY UPDATE content=VALUES(content),source_url=VALUES(source_url)`)
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	totalChunks := 0
	for i, p := range pages {
		wikitext := fetchPageWikitext(client, p.Title)
		if wikitext == "" {
			fmt.Printf("  [%d/%d] %s：抓不到正文，跳过\n", i+1, len(pages), p.Title)
			continue
		}
		chunks := splitAndClean(wikitext)
		sourceURL := "https://fargosmods.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(p.Title, " ", "_"))
		// 标题埋中英关键词，便于 search_guides 的 LIKE 命中
		title := "Fargo永恒模式 " + p.Title
		for ci, chunk := range chunks {
			if _, err := stmt.Exec(title, ci+1, chunk, sourceURL); err != nil {
				log.Printf("  [写入失败] %s chunk%d：%v", p.Title, ci+1, err)
			}
		}
		totalChunks += len(chunks)
		fmt.Printf("  [%d/%d] %s：%d 块\n", i+1, len(pages), p.Title, len(chunks))
		time.Sleep(fePauseMs * time.Millisecond)
	}
	fmt.Printf("完成：%d 个页面，%d 个文档块\n", len(pages), totalChunks)
}

// searchEternityPages：找标题含 Eternity Mode 的页面
func searchEternityPages(client *http.Client) []fePage {
	q := url.Values{}
	q.Set("action", "query")
	q.Set("list", "search")
	q.Set("srsearch", `intitle:"Eternity Mode"`)
	q.Set("srlimit", "50")
	q.Set("format", "json")

	var out []fePage
	for {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
			feAPIURL+"?"+q.Encode(), nil)
		req.Header.Set("User-Agent", feUA)
		resp, err := client.Do(req)
		if err != nil {
			log.Fatal(err)
		}
		var data struct {
			Query struct {
				Search []struct {
					Title string `json:"title"`
				} `json:"search"`
			} `json:"query"`
			Continue struct {
				SROffset int `json:"sroffset"`
				Continue string `json:"continue"`
			} `json:"continue"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			resp.Body.Close()
			log.Fatal(err)
		}
		resp.Body.Close()
		for _, s := range data.Query.Search {
			out = append(out, fePage{Title: s.Title})
		}
		if data.Continue.Continue == "" {
			break
		}
		q.Set("sroffset", strconv.Itoa(data.Continue.SROffset))
	}
	return out
}

// fetchPageWikitext：取页面原始 wikitext
func fetchPageWikitext(client *http.Client, title string) string {
	q := url.Values{}
	q.Set("action", "parse")
	q.Set("page", title)
	q.Set("prop", "wikitext")
	q.Set("format", "json")
	q.Set("formatversion", "2")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		feAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", feUA)
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := client.Do(req)
		if err != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		var data struct {
			Parse struct {
				Wikitext string `json:"wikitext"`
			} `json:"parse"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if err == nil && data.Parse.Wikitext != "" {
			return data.Parse.Wikitext
		}
		time.Sleep(300 * time.Millisecond)
	}
	return ""
}

// splitAndClean：按 == 小节切块，清洗 wikitext
func splitAndClean(wikitext string) []string {
	// 1. 干掉 npc infobox 模板（{{npc infobox ...}} 跨多行，用简单深度扫描）
	wikitext = stripTemplateBlocks(wikitext, "npc infobox")
	wikitext = stripTemplateBlocks(wikitext, "flexstart")
	wikitext = stripTemplateBlocks(wikitext, "flexend")

	lines := strings.Split(wikitext, "\n")
	var chunks []string
	var cur strings.Builder
	curHeader := ""
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if len([]rune(s)) >= feMinLen {
			chunks = append(chunks, s)
		}
		cur.Reset()
	}

	for _, line := range lines {
		if m := feSectionRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			flush()
			curHeader = cleanInline(m[1])
			cur.WriteString("【" + curHeader + "】\n")
			continue
		}
		// 跳过模板行、空导航行
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "{{") || strings.HasPrefix(t, "|") ||
			strings.HasPrefix(t, "!") || strings.HasPrefix(t, "[[Category:") {
			continue
		}
		cleaned := cleanInline(line)
		if cleaned == "" {
			continue
		}
		cur.WriteString(cleaned + "\n")
		if len([]rune(cur.String())) >= feMaxChunk {
			flush()
		}
	}
	flush()
	return chunks
}

// stripTemplateBlocks：按 {{模板名 ...}} 深度扫描整块删除（支持嵌套）
func stripTemplateBlocks(s, name string) string {
	needle := "{{" + name
	var out strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], needle) {
			// 找到匹配的大括号块
			d := 0
			start := i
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
			_ = start
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// cleanInline：清洗行内 wiki 标记
func cleanInline(s string) string {
	// [[A|B]] → B；[[A]] → A。用回调处理 $2 为空的情况。
	s = feWikiLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := feWikiLinkRe.FindStringSubmatch(m)
		if len(parts) >= 3 && parts[2] != "" {
			return parts[2]
		}
		if len(parts) >= 2 {
			return parts[1]
		}
		return m
	})
	s = html.UnescapeString(s)
	s = feEntityRe.ReplaceAllString(s, "")
	s = feHTMLRe.ReplaceAllString(s, "")
	s = feQuoteRe.ReplaceAllString(s, "")
	// 行内残留的 {{模板|值}} → 取第一个值（如 {{TrueMasomode|80%}} → 80%）
	s = feTmplWithVal.ReplaceAllString(s, "$1")
	s = feTmplPlain.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	return s
}
