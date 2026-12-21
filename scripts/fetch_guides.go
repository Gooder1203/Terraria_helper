// 阶段 6 第一趟：从中文Terraria Wiki 抓 Guide：命名空间攻略页，切块写入 document 表
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_guides.go
// 设计：extracts API 直接给干净中文纯文本，按空行切段；每段一条 Document
package main

import (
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
	guidesAPIURL   = "https://terraria.wiki.gg/zh/api.php"
	guidesUA       = "TerrariaHelper/0.8 (personal study project)"
	guidesNS       = "10000" //Guide：命名空间在中文站的编号
	titlesPerBatch = 20      //每次拿正文的页数（titles=A|B|C）
	guidesMinLen   = 40      //段落最短字节数，太短的碎段丢弃
	guidesPauseMs  = 400     //请求间隔，别把 wiki 打太狠
)

// allpagesResp 对应 list=allpages 的返回
type allpagesResp struct {
	Query struct {
		AllPages []struct {
			Title string `json:"title"`
		} `json:"allpages"`
	} `json:"query"`
	Continue struct {
		APContinue string `json:"apcontinue"`
	} `json:"continue"`
}

// extractResp 对应 prop=extracts 的返回，pages 的 key 是 pageid
type extractResp struct {
	Query struct {
		Pages map[string]struct {
			Title   string `json:"title"`
			Extract string `json:"extract"`
		} `json:"pages"`
	} `json:"query"`
}

// getJSON 通用GET + JSON 反序列化
func getJSON(client *http.Client, params url.Values, target interface{}) error {
	params.Set("format", "json")
	req, err := http.NewRequest("GET", guidesAPIURL+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", guidesUA)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(target)
}

// fetchAllGuideTitles 分页拿全部攻略标题
func fetchAllGuideTitles(client *http.Client) ([]string, error) {
	var titles []string
	var cont string
	for {
		p := url.Values{}
		p.Set("action", "query")
		p.Set("list", "allpages")
		p.Set("apnamespace", guidesNS)
		p.Set("aplimit", "100")
		if cont != "" {
			p.Set("apcontinue", cont)
		}
		var out allpagesResp
		if err := getJSON(client, p, &out); err != nil {
			return nil, err
		}
		for _, pg := range out.Query.AllPages {
			titles = append(titles, pg.Title)
		}
		cont = out.Continue.APContinue
		if cont == "" {
			break
		}
		fmt.Printf(" 已列标题%d篇...\n", len(titles))
		time.Sleep(time.Duration(guidesPauseMs) * time.Millisecond)
	}
	return titles, nil
}

// fetchExtracts 逐篇拿正文，返回「标题 → 纯文本」
// 注意：此 wiki 的 prop=extracts 每次请求实际只返回 1 篇正文，
// 即使传多个 titles 或写大 exlimit 也无效，所以必须一篇一个请求。
// redirects=1 让英文别名跟随到真正的中文页标题。
func fetchExtracts(client *http.Client, titles []string) (map[string]string, error) {
	result := make(map[string]string)
	for _, title := range titles {
		p := url.Values{}
		p.Set("action", "query")
		p.Set("prop", "extracts")
		p.Set("explaintext", "1")
		p.Set("redirects", "1")
		p.Set("titles", title)

		var out extractResp
		if err := getJSON(client, p, &out); err != nil {
			return nil, err
		}
		for _, pg := range out.Query.Pages {
			if pg.Extract != "" {
				result[pg.Title] = pg.Extract
			}
		}
		time.Sleep(time.Duration(guidesPauseMs) * time.Millisecond)
	}
	return result, nil
}

// splitChunks 按空行切段，丢弃过短或纯标题的碎段
func splitChunks(extract string) []string {
	paras := strings.Split(extract, "\n\n")
	var chunks []string
	for _, para := range paras {
		s := strings.TrimSpace(para)
		if len([]rune(s)) < guidesMinLen {
			continue
		}
		chunks = append(chunks, s)
	}
	return chunks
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

	//建表：幂等，重跑不炸
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS documents (
		id INT AUTO_INCREMENT PRIMARY KEY,
		title VARCHAR(255) NOT NULL,
		chunk_no INT NOT NULL DEFAULT 0,
		content TEXT NOT NULL,
		source_url VARCHAR(512) NOT NULL DEFAULT '',
		source VARCHAR(32) NOT NULL DEFAULT 'vanilla',
		UNIQUE KEY uq_doc (source, title, chunk_no)
	) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`)
	if err != nil {
		log.Fatal("建表失败：", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	titles, err := fetchAllGuideTitles(client)
	if err != nil {
		log.Fatal("列标题失败：", err)
	}
	fmt.Printf("Guide：命名空间共%d篇攻略页\n", len(titles))

	// 一次抓一批，切块入库
	stmt, err := db.Prepare(`INSERT INTO documents (title,chunk_no,content,source_url,source) VALUES (?,?,?,?,'vanilla') ON DUPLICATE KEY UPDATE content=VALUES(content),source_url=VALUES(source_url)`)
	if err != nil {
		log.Fatal("准备 INSERT失败：", err)
	}
	defer stmt.Close()

	totalPages, totalChunks := 0, 0
	for i := 0; i < len(titles); i += titlesPerBatch {
		end := i + titlesPerBatch
		if end > len(titles) {
			end = len(titles)
		}
		batch := titles[i:end]
		extracts, err := fetchExtracts(client, batch)
		if err != nil {
			log.Printf(" 批次%d抓取失败，跳过：%v", i/titlesPerBatch+1, err)
			continue
		}
		for title, extract := range extracts {
			chunks := splitChunks(extract)
			sourceURL := "https://terraria.wiki.gg/zh/wiki/" + url.PathEscape(strings.ReplaceAll(strings.TrimPrefix(title, "Guide:"), " ", "_"))
			for n, chunk := range chunks {
				if _, err := stmt.Exec(title, n, chunk, sourceURL); err != nil {
					log.Printf(" [块失败]%s#%d：%v", title, n, err)
					continue
				}
				totalChunks++
			}
			if len(chunks) > 0 {
				totalPages++
			}
		}
		fmt.Printf(" 进度%d/%d，已入库 %d 页 / %d 块\n", end, len(titles), totalPages, totalChunks)
		time.Sleep(time.Duration(guidesPauseMs) * time.Millisecond)
	}
	fmt.Printf("\n完成：%d 篇攻略，%d 个文本块已写入 documents 表。\n", totalPages, totalChunks)
}
