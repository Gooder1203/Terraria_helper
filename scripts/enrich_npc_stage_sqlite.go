// 从中文 Terraria Wiki 的页面分类回填 data/terraria.db 中原版 NPC 的 stage 字段。
// 判定规则：页面属于「Category:困难模式独有 NPC」→ hardmode，否则 pre-hardmode。
// 背景：早期 scripts/fetch_npcs.go 把所有 NPC 的 stage 写死为 pre-hardmode，
// 导致蛾怪、沼泽怪等困难模式怪被误标成「困难模式前」。
//
// 用法：go run ./scripts/enrich_npc_stage_sqlite.go
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	stageAPI  = "https://terraria.wiki.gg/zh/api.php"
	stageUA   = "TerrariaHelper/0.8 (personal study project; contact: local)"
	stageHard = "Category:困难模式独有 NPC"
)

type npcStageRow struct {
	ID     int64
	NameZH string
	Stage  string
}

type catPage struct {
	Title      string `json:"title"`
	Categories []struct {
		Title string `json:"title"`
	} `json:"categories"`
}

type catResp struct {
	Query struct {
		Pages map[string]catPage `json:"pages"`
	} `json:"query"`
	Continue struct {
		CategoriesContinue string `json:"clcontinue"`
	} `json:"continue"`
}

func main() {
	db, err := sql.Open("sqlite", "data/terraria.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT id,name_zh,stage FROM npcs WHERE source='vanilla' ORDER BY id`)
	if err != nil {
		log.Fatal(err)
	}
	var list []npcStageRow
	for rows.Next() {
		var r npcStageRow
		if err := rows.Scan(&r.ID, &r.NameZH, &r.Stage); err != nil {
			log.Fatal(err)
		}
		list = append(list, r)
	}
	rows.Close()
	fmt.Printf("原版 NPC：%d 条\n", len(list))

	client := &http.Client{Timeout: 30 * time.Second}
	hardmode := make(map[int64]bool)
	missing := 0
	for i := 0; i < len(list); i += 20 {
		end := i + 20
		if end > len(list) {
			end = len(list)
		}
		batch := list[i:end]
		titles := make([]string, 0, len(batch))
		for _, r := range batch {
			titles = append(titles, r.NameZH)
		}
		// 分类接口可能返回 clcontinue，必须翻完所有分页，否则部分页面的分类会被截断漏判
		byTitle := make(map[string]map[string]bool, len(batch))
		clContinue := ""
		for {
			q := url.Values{}
			q.Set("action", "query")
			q.Set("prop", "categories")
			q.Set("cllimit", "max")
			q.Set("redirects", "1")
			q.Set("format", "json")
			q.Set("titles", strings.Join(titles, "|"))
			if clContinue != "" {
				q.Set("clcontinue", clContinue)
			}
			req, _ := http.NewRequest("GET", stageAPI+"?"+q.Encode(), nil)
			req.Header.Set("User-Agent", stageUA)
			resp, err := client.Do(req)
			if err != nil {
				log.Fatalf("批次 %d 请求失败：%v", i, err)
			}
			var parsed catResp
			err = json.NewDecoder(resp.Body).Decode(&parsed)
			resp.Body.Close()
			if err != nil {
				log.Fatalf("批次 %d 解析失败：%v", i, err)
			}
			for _, p := range parsed.Query.Pages {
				if byTitle[p.Title] == nil {
					byTitle[p.Title] = make(map[string]bool)
				}
				for _, c := range p.Categories {
					byTitle[p.Title][c.Title] = true
				}
			}
			if parsed.Continue.CategoriesContinue == "" {
				break
			}
			clContinue = parsed.Continue.CategoriesContinue
			time.Sleep(150 * time.Millisecond)
		}
		for _, r := range batch {
			cats, ok := byTitle[r.NameZH]
			if !ok {
				missing++
				continue
			}
			if cats[stageHard] {
				hardmode[r.ID] = true
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	stmt, err := tx.Prepare(`UPDATE npcs SET stage=? WHERE id=?`)
	if err != nil {
		log.Fatal(err)
	}
	updated, hardCount := 0, 0
	for _, r := range list {
		want := "pre-hardmode"
		if hardmode[r.ID] {
			want = "hardmode"
			hardCount++
		}
		if want == r.Stage {
			continue
		}
		if _, err := stmt.Exec(want, r.ID); err != nil {
			tx.Rollback()
			log.Fatal(err)
		}
		updated++
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("完成：困难模式 %d 条，更新 %d 条，页面未命中 %d 条\n", hardCount, updated, missing)
}
