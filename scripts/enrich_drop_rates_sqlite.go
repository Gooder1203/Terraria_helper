// enrich_drop_rates_sqlite.go —— 从 Wiki 重抓原始掉落字段，把按难度区分的掉率与数量
// 拼进 data/terraria.db 的 drops.rate_text（纯文本方案，不改表结构、不增删行）。
//
// 用法：go run ./scripts/enrich_drop_rates_sqlite.go [db路径]
//
// 只更新已有 drops 行的 rate_text（灾厄行顺带补 normal/expert/master 适用范围），
// 不碰 items/npcs/recipes/documents/user 数据，也不影响内嵌数据库之外的任何文件。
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

	"Terraria_helper/internal/droprate"

	_ "modernc.org/sqlite"
)

const (
	vanillaAPI   = "https://terraria.wiki.gg/zh/api.php"
	calamityAPI  = "https://calamity.wiki.gg/api.php"
	ua           = "TerrariaHelper/0.5 (personal study project; contact: local)"
	cargoLimit   = 500
	cargoPauseMs = 250
)

type rawDrop struct {
	NpcKey   string
	ItemName string
	RateRaw  string
	QtyRaw   string
	Normal   string
	Expert   string
	Master   string
}

type cargoRow struct {
	Title map[string]string `json:"title"`
}

var enrichWikiLinkRe = regexp.MustCompile(`\[\[([^\]\|#]+)`)

func enrichCleanNPCName(s string) string {
	m := enrichWikiLinkRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	if strings.HasPrefix(m[1], "File:") {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func fetchCargo(client *http.Client, api, fields, where string) ([]map[string]string, error) {
	var all []map[string]string
	for offset := 0; ; offset += cargoLimit {
		q := url.Values{}
		q.Set("action", "cargoquery")
		q.Set("tables", "Drops")
		q.Set("fields", fields)
		if where != "" {
			q.Set("where", where)
		}
		q.Set("limit", strconv.Itoa(cargoLimit))
		q.Set("offset", strconv.Itoa(offset))
		q.Set("format", "json")

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, api+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var data struct {
			CargoQuery []cargoRow `json:"cargoquery"`
			Error      *struct {
				Code string `json:"code"`
				Info string `json:"info"`
			} `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if data.Error != nil {
			return nil, fmt.Errorf("Cargo API %s: %s", data.Error.Code, data.Error.Info)
		}
		if len(data.CargoQuery) == 0 {
			break
		}
		for _, row := range data.CargoQuery {
			all = append(all, row.Title)
		}
		if len(data.CargoQuery) < cargoLimit {
			break
		}
		time.Sleep(cargoPauseMs * time.Millisecond)
	}
	return all, nil
}

func loadWikiDrops(client *http.Client) (map[string][]rawDrop, map[string][]rawDrop, error) {
	vanillaRows, err := fetchCargo(client, vanillaAPI,
		"Drops.nameraw,Drops.id,Drops.item,Drops.quantity,Drops.rate,Drops.normal,Drops.expert,Drops.master",
		"Drops.isfromnpc = 1")
	if err != nil {
		return nil, nil, fmt.Errorf("抓原版 Drops 失败：%w", err)
	}
	vanilla := make(map[string][]rawDrop)
	for _, t := range vanillaRows {
		npcKey := strings.TrimSpace(t["id"])
		item := strings.TrimSpace(t["item"])
		if npcKey == "" || item == "" {
			continue
		}
		vanilla[npcKey+"\x00"+item] = append(vanilla[npcKey+"\x00"+item], rawDrop{
			NpcKey: npcKey, ItemName: item, RateRaw: t["rate"], QtyRaw: t["quantity"],
			Normal: t["normal"], Expert: t["expert"], Master: t["master"],
		})
	}
	fmt.Printf("原版 Wiki Drops：%d 行，%d 个 (NPC,物品) 组合\n", len(vanillaRows), len(vanilla))

	calamityRows, err := fetchCargo(client, calamityAPI,
		"Drops._pageName,Drops.Item,Drops.Npc,Drops.Amount,Drops.Chance", "")
	if err != nil {
		return nil, nil, fmt.Errorf("抓灾厄 Drops 失败：%w", err)
	}
	calamity := make(map[string][]rawDrop)
	for _, t := range calamityRows {
		npcKey := enrichCleanNPCName(t["Npc"])
		item := strings.TrimSpace(t["Item"])
		if npcKey == "" || item == "" {
			continue
		}
		calamity[npcKey+"\x00"+item] = append(calamity[npcKey+"\x00"+item], rawDrop{
			NpcKey: npcKey, ItemName: item, RateRaw: t["Chance"], QtyRaw: t["Amount"],
		})
	}
	fmt.Printf("灾厄 Wiki Drops：%d 行，%d 个 (NPC,物品) 组合\n", len(calamityRows), len(calamity))
	return vanilla, calamity, nil
}

func loadNames(db *sql.DB, source string) (map[int64]string, map[int64]string, error) {
	npcKey := "source_id"
	if source == "calamity" {
		npcKey = "name"
	}
	npcByID := map[int64]string{}
	rows, err := db.Query(`SELECT id,`+npcKey+` FROM npcs WHERE source=?`, source)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			return nil, nil, err
		}
		npcByID[id] = strings.TrimSpace(key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	itemByID := map[int64]string{}
	rows, err = db.Query(`SELECT id,name FROM items WHERE source=?`, source)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, nil, err
		}
		itemByID[id] = strings.TrimSpace(name)
	}
	rows.Close()
	return npcByID, itemByID, rows.Err()
}

func pickRaw(list []rawDrop, normal, expert, master int) rawDrop {
	if len(list) == 1 {
		return list[0]
	}
	for _, r := range list {
		n, _ := strconv.Atoi(strings.TrimSpace(r.Normal))
		e, _ := strconv.Atoi(strings.TrimSpace(r.Expert))
		m, _ := strconv.Atoi(strings.TrimSpace(r.Master))
		if n == normal && e == expert && m == master {
			return r
		}
	}
	return list[0]
}

func main() {
	dbPath := "data/terraria.db"
	if len(os.Args) > 1 {
		dbPath = os.Args[1]
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal(err)
	}

	client := &http.Client{Timeout: 40 * time.Second}
	vanillaRaw, calamityRaw, err := loadWikiDrops(client)
	if err != nil {
		log.Fatal(err)
	}

	vanillaNPC, vanillaItem, err := loadNames(db, "vanilla")
	if err != nil {
		log.Fatal(err)
	}
	calamityNPC, calamityItem, err := loadNames(db, "calamity")
	if err != nil {
		log.Fatal(err)
	}

	type dropRow struct {
		ID, NpcID, ItemID                 int64
		Source, RateText                  string
		Normal, Expert, Master            int
	}
	rows, err := db.Query(`SELECT id,source,npc_id,item_id,rate_text,normal,expert,master FROM drops WHERE source IN ('vanilla','calamity') ORDER BY id`)
	if err != nil {
		log.Fatal(err)
	}
	var list []dropRow
	for rows.Next() {
		var d dropRow
		if err := rows.Scan(&d.ID, &d.Source, &d.NpcID, &d.ItemID, &d.RateText, &d.Normal, &d.Expert, &d.Master); err != nil {
			rows.Close()
			log.Fatal(err)
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("现有 drops 行：%d\n", len(list))

	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	stmt, err := tx.Prepare(`UPDATE drops SET rate_text=?,normal=?,expert=?,master=? WHERE id=?`)
	if err != nil {
		log.Fatal(err)
	}
	defer stmt.Close()

	updated, multiDiff, qtyDiff, unmatched, kept := 0, 0, 0, 0, 0
	for _, d := range list {
		src := d.Source

		var npcKey, itemName string
		var candidates []rawDrop
		if src == "vanilla" {
			npcKey, itemName = vanillaNPC[d.NpcID], vanillaItem[d.ItemID]
			candidates = vanillaRaw[npcKey+"\x00"+itemName]
		} else {
			npcKey, itemName = calamityNPC[d.NpcID], calamityItem[d.ItemID]
			candidates = calamityRaw[npcKey+"\x00"+itemName]
		}
		if len(candidates) == 0 || npcKey == "" || itemName == "" {
			unmatched++
			continue
		}
		raw := pickRaw(candidates, d.Normal, d.Expert, d.Master)
		rateText, _, _, mask := droprate.Compose(raw.RateRaw, raw.QtyRaw)
		if rateText == "" {
			unmatched++
			continue
		}
		_, rateHasDiff := droprate.ParseMode(raw.RateRaw)
		_, qtyHasDiff := droprate.ParseMode(raw.QtyRaw)
		if rateHasDiff {
			multiDiff++
		}
		if qtyHasDiff {
			qtyDiff++
		}
		if rateText == d.RateText {
			kept++
			continue
		}
		n, e, m := d.Normal, d.Expert, d.Master
		if src == "calamity" && mask != 0 {
			n, e, m = mask&1, (mask>>1)&1, (mask>>2)&1
		}
		if _, err := stmt.Exec(rateText, n, e, m, d.ID); err != nil {
			tx.Rollback()
			log.Fatal(err)
		}
		updated++
	}
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("完成：更新 %d 条，无需改动 %d 条，未匹配 %d 条；含分难度掉率 %d 条，含分难度数量 %d 条\n",
		updated, kept, unmatched, multiDiff, qtyDiff)
}
