// 从中文 Terraria Wiki 抓 NPCs 表，写入本地 npcs 表（source = 'vanilla'）
// v0.7 新增：life/defense/damage 各抓普通/专家/大师三档，从 npcstat HTML 解析
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_npcs.go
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
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql" //空导入：向 database/sql 注册 mysql 驱动
)

const (
	npcsAPIURL    = "https://terraria.wiki.gg/zh/api.php"
	npcsUserAgent = "TerrariaHelper/0.7 (personal study project; contact: local)"
	npcsLimit     = 500
	npcsPauseMs   = 500
)

type cargoNPC struct {
	NpcID       string `json:"npcid"`
	NameRaw     string `json:"nameraw"`
	NameZH      string `json:"_pageName"`
	Type        string `json:"type"`
	Environment string `json:"environment"`
	Life        string `json:"life"`
	Defense     string `json:"defense"`
	Damage      string `json:"damage"`
}

type npcsResp struct {
	CargoQuery []struct {
		Title cargoNPC `json:"title"`
	} `json:"cargoquery"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("连接数据库失败：", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("Ping 失败：", err)
	}

	stmt, err := db.Prepare(`INSERT INTO npcs
		(source,source_id,name,name_zh,type,environment,stage,source_url,
		 life,defense,damage,life_expert,life_master,defense_expert,defense_master,damage_expert,damage_master)
		VALUES ('vanilla',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE name=VALUES(name),
		name_zh = VALUES(name_zh),
		type = VALUES(type), environment = VALUES(environment), stage = VALUES(stage),
		life = VALUES(life), defense = VALUES(defense), damage = VALUES(damage),
		life_expert = VALUES(life_expert), life_master = VALUES(life_master),
		defense_expert = VALUES(defense_expert), defense_master = VALUES(defense_master),
		damage_expert = VALUES(damage_expert), damage_master = VALUES(damage_master)`)
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	client := &http.Client{Timeout: 30 * time.Second}
	// 阶段不能写死：从中文 Wiki 页面分类判定「困难模式独有 NPC」
	hardmode, err := fetchHardmodeTitles(client)
	if err != nil {
		log.Printf(" [警告] 获取 NPC 阶段分类失败，将全部按困难模式前处理：%v", err)
	}
	inserted, skipped := 0, 0
	for offset := 0; ; offset += npcsLimit {
		batch, err := fetchNPCBatch(client, offset)
		if err != nil {
			log.Fatalf("offset=%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, n := range batch {
			if n.NpcID == "" {
				skipped++
				continue
			}
			sourceURL := "https://terraria.wiki.gg/wiki/" + strings.ReplaceAll(n.NameRaw, " ", "_")
			l := cleanStats(n.Life)
			d := cleanStats(n.Defense)
			a := cleanStats(n.Damage)
			stage := "pre-hardmode"
			if hardmode[strings.TrimSpace(n.NameZH)] {
				stage = "hardmode"
			}
			if _, err := stmt.Exec(n.NpcID, n.NameRaw, n.NameZH, n.Type, n.Environment, stage, sourceURL,
				l[0], d[0], a[0], l[1], l[2], d[1], d[2], a[1], a[2]); err != nil {
				log.Printf(" [失败] %s: %v", n.NameRaw, err)
				continue
			}
			inserted++
		}
		fmt.Printf("offset=%d, 本批%d条，累计插入%d，跳过%d\n",
			offset, len(batch), inserted, skipped)
		time.Sleep(time.Duration(npcsPauseMs) * time.Millisecond)
	}
	fmt.Printf("完成：插入%d 条，跳过 %d 条。\n", inserted, skipped)
}

// fetchNPCBatch 抓一批 NPC
func fetchNPCBatch(client *http.Client, offset int) ([]cargoNPC, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "NPCs")
	q.Set("fields", "NPCs.npcid,NPCs.nameraw,NPCs._pageName,NPCs.type,NPCs.environment,NPCs.life,NPCs.defense,NPCs.damage")
	q.Set("where", "NPCs.npcid > 0")
	q.Set("limit", strconv.Itoa(npcsLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		npcsAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", npcsUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data npcsResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败：%w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API 错误 %s：%s", data.Error.Code, data.Error.Info)
	}
	rows := make([]cargoNPC, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}

var (
	classRe = regexp.MustCompile(`class="([^"]*)"`)
	numRe   = regexp.MustCompile(`[0-9][0-9,]*`)
)

// cleanStats 从 npcstat HTML 里抠三档数值，返回 [普通,专家,大师]。
// class 含 m-normal/m-expert/m-master 分别对应三档；m-all 表示三档同值。
// 按 class 出现位置切段，每段取第一个数字；空串返回三个 0。
func cleanStats(s string) [3]int {
	var out [3]int
	if s == "" {
		return out
	}
	type hit struct {
		pos  int
		mode int // 0=普通 1=专家 2=大师 3=all
	}
	var hits []hit
	for _, loc := range classRe.FindAllStringSubmatchIndex(s, -1) {
		classes := strings.Fields(s[loc[2]:loc[3]])
		for _, c := range classes {
			mode := -1
			switch c {
			case "m-normal":
				mode = 0
			case "m-expert":
				mode = 1
			case "m-master":
				mode = 2
			case "m-all":
				mode = 3
			}
			if mode >= 0 {
				hits = append(hits, hit{loc[0], mode})
				break
			}
		}
	}
	for i, h := range hits {
		end := len(s)
		if i+1 < len(hits) {
			end = hits[i+1].pos
		}
		m := numRe.FindString(s[h.pos:end])
		if m == "" {
			continue
		}
		m = strings.ReplaceAll(m, ",", "")
		n, _ := strconv.Atoi(m)
		if h.mode == 3 {
			out = [3]int{n, n, n}
		} else {
			if out[h.mode] == 0 {
				out[h.mode] = n
			}
		}
	}
	// 兜底：整串没有任何 m- 标记（纯数字或纯文本），取第一个数字当普通模式
	if len(hits) == 0 && out[0] == 0 {
		m := numRe.FindString(s)
		if m != "" {
			m = strings.ReplaceAll(m, ",", "")
			out[0], _ = strconv.Atoi(m)
		}
	}
	return out
}

// fetchHardmodeTitles 从中文 Wiki 分类「Category:困难模式独有 NPC」取全部困难模式页面名。
// 注意 MediaWiki 分类接口可能返回 clcontinue，必须翻完分页，否则部分页面会被截断漏判。
func fetchHardmodeTitles(client *http.Client) (map[string]bool, error) {
	type npcPage struct {
		Title      string `json:"title"`
		Categories []struct {
			Title string `json:"title"`
		} `json:"categories"`
	}
	type catResp struct {
		Query struct {
			Pages map[string]npcPage `json:"pages"`
		} `json:"query"`
		Continue struct {
			CategoriesContinue string `json:"clcontinue"`
		} `json:"continue"`
	}

	var names []string
	seen := map[string]bool{}
	for offset := 0; ; offset += 500 {
		q := url.Values{}
		q.Set("action", "cargoquery")
		q.Set("tables", "NPCs")
		q.Set("fields", "NPCs._pageName")
		q.Set("limit", "500")
		q.Set("offset", strconv.Itoa(offset))
		q.Set("format", "json")
		req, _ := http.NewRequest("GET", npcsAPIURL+"?"+q.Encode(), nil)
		req.Header.Set("User-Agent", npcsUserAgent)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var payload struct {
			CargoQuery []struct {
				Title struct{ PageName string `json:"_pageName"` } `json:"title"`
			} `json:"cargoquery"`
		}
		err = json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(payload.CargoQuery) == 0 {
			break
		}
		for _, r := range payload.CargoQuery {
			n := strings.TrimSpace(r.Title.PageName)
			if n != "" && !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	hardmode := make(map[string]bool)
	for i := 0; i < len(names); i += 20 {
		end := i + 20
		if end > len(names) {
			end = len(names)
		}
		batch := names[i:end]
		clContinue := ""
		for {
			q := url.Values{}
			q.Set("action", "query")
			q.Set("prop", "categories")
			q.Set("cllimit", "max")
			q.Set("redirects", "1")
			q.Set("format", "json")
			q.Set("titles", strings.Join(batch, "|"))
			if clContinue != "" {
				q.Set("clcontinue", clContinue)
			}
			req, _ := http.NewRequest("GET", npcsAPIURL+"?"+q.Encode(), nil)
			req.Header.Set("User-Agent", npcsUserAgent)
			resp, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			var parsed catResp
			err = json.NewDecoder(resp.Body).Decode(&parsed)
			resp.Body.Close()
			if err != nil {
				return nil, err
			}
			for _, p := range parsed.Query.Pages {
				for _, c := range p.Categories {
					if c.Title == "Category:困难模式独有 NPC" {
						hardmode[p.Title] = true
						break
					}
				}
			}
			if parsed.Continue.CategoriesContinue == "" {
				break
			}
			clContinue = parsed.Continue.CategoriesContinue
			time.Sleep(150 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return hardmode, nil
}
