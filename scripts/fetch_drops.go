// 从中文 Terraria Wiki 抓 Drops（idfromnpc = 1）,写入 drops 表（source=‘vanilla’）
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_drops.go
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

	_ "github.com/go-sql-driver/mysql"
)

const (
	dropsAPIURL  = "https://terraria.wiki.gg/zh/api.php"
	dropUA       = "TerrariaHelper/0.5 (personal study project; contact: local)"
	dropsLimit   = 500
	dropsPauseMs = 500
)

type cargoDrop struct {
	NameRaw  string `json:"nameraw"`
	ID       string `json:"id"` //NPC 的 id ————千万别把它放到fields第一位，会全空
	Item     string `json:"item"`
	Quantity string `json:"quantity"`
	Rate     string `json:"rate"`
	Normal   string `json:"normal"`
	Expert   string `json:"expert"`
	Master   string `json:"master"`
}

type dropsResp struct {
	CargoQuery []struct {
		Title cargoDrop `json:"title"`
	} `json:"cargoquery"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量TERRARIA_DSN未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("数据库连接失败：", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("Ping 失败：", err)
	}

	//1.加载 items 映射：物品英文名 → 内部id
	rows, err := db.Query(`SELECT id,name FROM items WHERE source = 'vanilla'`)
	if err != nil {
		log.Fatal("加载 items 映射失败：", err)
	}
	byName := map[string]int64{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			log.Fatal(err)
		}
		byName[name] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}

	//1-b 通配名兜底 （drops 里 Any 开头很少，但保持一致）
	alias := map[string]string{
		"Any Iron Bar":       "Iron Bar",
		"Any Wood":           "Wood",
		"Any Adamantite Bar": "Adamantite Bar",
		"Any Cobalt Bar":     "Cobalt Bar",
		"Any Gold Bar":       "Gold Bar",
		"Any Stone Block":    "Stone Block",
		"Any Torch":          "Torch",
	}
	for from, to := range alias {
		if id, ok := byName[to]; ok {
			byName[from] = id
		}
	}

	//2.加载 npcs 映射：npcid → 内部id
	rows2, err := db.Query(`SELECT id,source_id FROM npcs WHERE source='vanilla'`)
	if err != nil {
		log.Fatal("加载 npcs 映射失败：", err)
	}
	byNPCID := map[string]int64{}
	for rows2.Next() {
		var id int64
		var sid string
		if err := rows2.Scan(&id, &sid); err != nil {
			log.Fatal(err)
		}
		byNPCID[sid] = id
	}
	rows2.Close()
	if err := rows2.Err(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("映射就绪：items %d 键,npcs %d 键\n", len(byName), len(byNPCID))

	//3.幂等清理
	if _, err := db.Exec(`DELETE FROM drops WHERE source='vanilla'`); err != nil {
		log.Fatal("清理 drops 失败：", err)
	}

	//4. prepare
	stmt, err := db.Prepare(`INSERT INTO drops (source,npc_id,item_id,quantity_min,quantity_max,rate_text,normal,expert,master)
 								VALUES ('vanilla',?,?,?,?,?,?,?,?)`)
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	client := &http.Client{Timeout: 30 * time.Second}
	inserted, skipped := 0, 0
	missingItem := map[string]int{}
	missingNPC := map[string]int{}
	for offset := 0; ; offset += dropsLimit {
		batch, err := fetchDropsBatch(client, offset)
		if err != nil {
			log.Fatalf("offset=%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, d := range batch {
			if d.ID == "" || strings.HasPrefix(d.ID, "-") {
				skipped++ //空 id 或负数 id （变体NPC），npcs 表里没有
				continue
			}
			npcID, ok := byNPCID[d.ID]
			if !ok {
				missingNPC[d.NameRaw+"("+d.ID+")"]++
				skipped++
				continue
			}
			itemID, ok := byName[d.Item]
			if !ok {
				missingItem[d.Item]++
				skipped++
				continue
			}
			qmin, qmax := parseQuantity(d.Quantity)
			if _, err := stmt.Exec(npcID, itemID, qmin, qmax, cleanRate(d.Rate),
				d.Normal, d.Expert, d.Master); err != nil {
				log.Printf(" [失败]%s->%s：%v", d.NameRaw, d.Item, err)
				continue
			}
			inserted++
		}
		fmt.Printf("offset=%d,本批%d条,累计插入%d条,跳过%d\n",
			offset, len(batch), inserted, skipped)
		time.Sleep(time.Duration(dropsPauseMs) * time.Millisecond)
	}
	fmt.Printf("完成：插入%d条，跳过 %d 条。\n", inserted, skipped)
	fmt.Println("===掉落物对不上===")
	for name, n := range missingItem {
		fmt.Printf(" %q：%d次\n", name, n)
	}
	fmt.Println("===NPC 对不上===")
	for name, n := range missingNPC {
		fmt.Printf(" %q：%d次\n", name, n)
	}
}

// fetchDropsBatch 抓一批掉落
func fetchDropsBatch(client *http.Client, offset int) ([]cargoDrop, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "Drops")
	//关键：id必须放在 nameraw 后面，放第一位会全部返回空字符串
	q.Set("fields", "Drops.nameraw,,Drops.id,Drops.item,Drops.quantity,Drops.rate,Drops.normal,Drops.expert,Drops.master")
	q.Set("where", "Drops.isfromnpc = 1")
	q.Set("limit", strconv.Itoa(dropsLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		dropsAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", dropUA)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data dropsResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败：%w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API错误%s：%s", data.Error.Code, data.Error.Info)
	}
	rows := make([]cargoDrop, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}

// parseQuantity 解析"1"/"5-20"/"1-2" → 最小、最大
func parseQuantity(s string) (int, int) {
	s = strings.ReplaceAll(s, "–", "-") // en dash 转普通横杠
	parts := strings.Split(s, "-")
	min, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	if len(parts) > 1 {
		max, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		if max > 0 {
			return min, max
		}
	}
	if min == 0 {
		min = 1
	}
	return min, min
}

// cleanRate 去掉 rate 里 HTML 标签，取第一个百分比或分数
func cleanRate(s string) string {
	tag := regexp.MustCompile(`<[^>]*>`)
	s = tag.ReplaceAllString(s, "")
	link := regexp.MustCompile(`\[\[([^\|]*\|)?([^\]]*)\]\]`)
	s = link.ReplaceAllString(s, "$2")
	pct := regexp.MustCompile(`\d+/\d+|\d+(?:\.\d+)?%`)
	if m := pct.FindString(s); m != "" {
		return m
	}
	if len(s) > 100 {
		s = s[:100]
	}
	return s
}
