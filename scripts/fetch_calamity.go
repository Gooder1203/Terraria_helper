// 从灾厄 Mod Wiki (calamitymod.wiki.gg) 抓 Drops + Recipes，写入本地四张表（source='calamity'）
//
// 与原版脚本的关键差异（详见 docs/项目进展记录.md 决策 6）：
//   1. 灾厄 wiki 没有 Items/NPCs 主表 → 先从 Drops/Recipes 里把页面名去重，灌进 items/npcs
//   2. 灾厄用页面名（Wikitext）而非数字 ID → source_id 存页面名，关系表用内部自增 id 关联
//   3. 材料分隔符是 ‡ (U+2021)，不是原版的 ¦ (U+00A6)
//
// 导入顺序（不可颠倒）：
//   第1趟 抓全部 Drops + Recipes 原始行 → 收集物品名 / NPC 名
//   第2趟 灌 items/npcs 主表 → 建立「页面名 → 内部id」映射
//   第3趟 灌 recipes/drops 关系表（用映射填内部 id）
//
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_calamity.go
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
	calamityAPIURL  = "https://calamitymod.wiki.gg/api.php"
	calamityUA      = "TerrariaHelper/0.6 (personal study project; contact: local)"
	calamityLimit   = 500 // Cargo 单次上限
	calamityPauseMs = 500 // 每批之间限速，对公共 wiki 友好
)

// ---------- 脚本内部临时结构体：只用来接 Cargo JSON，不进 internal/kb ----------

type cargoCalamityDrop struct {
	Page   string `json:"_pageName"`
	Item   string `json:"Item"`
	Npc    string `json:"Npc"`
	Amount string `json:"Amount"`
	Chance string `json:"Chance"`
}

type cargoCalamityRecipe struct {
	Page       string `json:"_pageName"`
	Result     string `json:"result"`
	Amount     string `json:"amount"`
	Station    string `json:"station"`
	Ingredients string `json:"ingredients"`
	Ings       string `json:"ings"`
}

// Cargo 返回统一是 {"cargoquery":[{"title":{...}}]}，两种表共用解析壳
type calamityResp struct {
	CargoQuery []struct {
		Title json.RawMessage `json:"title"`
	} `json:"cargoquery"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

//  ingredient 解析结果：材料名 + 数量
type ingredient struct {
	Name  string
	Count int
}

// ---------- 正则：包级编译一次，别在循环里反复 MustCompile ----------

var (
	wikiLinkRe = regexp.MustCompile(`\[\[([^\]\|#]+)`)          // [[Red Devil]] → Red Devil；跳过 | 别名和 # 锚点
	htmlTagRe  = regexp.MustCompile(`<[^>]*>`)                  // 去 HTML 标签
	entityRe   = regexp.MustCompile(`&#\d+;|&[a-z]+;`)          // 去 &#32; 之类实体
	quoteRe    = regexp.MustCompile(`'{2,}`)                    // 去 ''' 粗体标记
	percentRe  = regexp.MustCompile(`\d+(?:\.\d+)?%|\d+/\d+`)   // 取第一个百分比或分数
	numberRe   = regexp.MustCompile(`[0-9][0-9,]*`)             // 纯数字兜底
)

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

	client := &http.Client{Timeout: 30 * time.Second}

	// ===== 第 1 趟：抓全部 Drops + Recipes 原始行到内存 =====
	fmt.Println("=== 第1趟：抓取原始数据 ===")
	drops := fetchAllDrops(client)
	recipes := fetchAllRecipes(client)
	fmt.Printf("抓到 Drops %d 条，Recipes %d 条\n", len(drops), len(recipes))
	if len(drops) == 0 && len(recipes) == 0 {
		log.Fatal("两个表都没抓到数据，检查网络/API/User-Agent")
	}

	// ===== 第 2 趟：收集页面名去重 → 灌 items / npcs 主表 =====
	fmt.Println("=== 第2趟：灌主表 ===")
	itemNames, npcNames := collectNames(drops, recipes)
	fmt.Printf("去重后：物品名 %d 个，NPC 名 %d 个\n", len(itemNames), len(npcNames))
	itemIDMap := insertItems(db, itemNames)
	npcIDMap := insertNPCs(db, npcNames)

	// ===== 第 3 趟：灌关系表 recipes / drops =====
	fmt.Println("=== 第3趟：灌关系表 ===")
	insertRecipes(db, recipes, itemIDMap)
	insertDrops(db, drops, itemIDMap, npcIDMap)
	fmt.Println("=== 全部完成 ===")
}

// ==================== 第 1 趟：抓取 ====================

func fetchAllDrops(client *http.Client) []cargoCalamityDrop {
	var all []cargoCalamityDrop
	for offset := 0; ; offset += calamityLimit {
		batch, err := fetchCalamityBatch(client, "Drops",
			"_pageName,Item,Npc,Amount,Chance", offset)
		if err != nil {
			log.Fatalf("Drops offset=%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, raw := range batch {
			var d cargoCalamityDrop
			if err := json.Unmarshal(raw, &d); err != nil {
				continue
			}
			all = append(all, d)
		}
		fmt.Printf("  Drops offset=%d，本批 %d 条，累计 %d\n", offset, len(batch), len(all))
		time.Sleep(time.Duration(calamityPauseMs) * time.Millisecond)
	}
	return all
}

func fetchAllRecipes(client *http.Client) []cargoCalamityRecipe {
	var all []cargoCalamityRecipe
	for offset := 0; ; offset += calamityLimit {
		batch, err := fetchCalamityBatch(client, "Recipes",
			"_pageName,result,amount,station,ingredients,ings", offset)
		if err != nil {
			log.Fatalf("Recipes offset=%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, raw := range batch {
			var r cargoCalamityRecipe
			if err := json.Unmarshal(raw, &r); err != nil {
				continue
			}
			all = append(all, r)
		}
		fmt.Printf("  Recipes offset=%d，本批 %d 条，累计 %d\n", offset, len(batch), len(all))
		time.Sleep(time.Duration(calamityPauseMs) * time.Millisecond)
	}
	return all
}

// fetchCalamityBatch 通用分页查询：table/fields 当参数传，两站脚本共用这套逻辑
func fetchCalamityBatch(client *http.Client, table, fields string, offset int) ([]json.RawMessage, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", table)
	q.Set("fields", fields)
	q.Set("limit", strconv.Itoa(calamityLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		calamityAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", calamityUA) // 不带 UA 会被 wiki.gg 拒（MWException）
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data calamityResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败：%w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API 错误 %s：%s", data.Error.Code, data.Error.Info)
	}
	rows := make([]json.RawMessage, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}

// ==================== 第 2 趟：收集名字 + 灌主表 ====================

// collectNames 从原始行里把出现过的物品名/NPC 名去重收集起来。
// 用 map[string]bool 当集合，是 Go 里最轻的去重写法。
func collectNames(drops []cargoCalamityDrop, recipes []cargoCalamityRecipe) ([]string, []string) {
	itemSet, npcSet := map[string]bool{}, map[string]bool{}
	for _, d := range drops {
		if n := strings.TrimSpace(d.Item); n != "" {
			itemSet[n] = true
		}
		if n := cleanNPCName(d.Npc); n != "" {
			npcSet[n] = true
		}
	}
	for _, r := range recipes {
		if n := strings.TrimSpace(r.Result); isRealPage(r.Page, n) {
			itemSet[n] = true
		}
		for _, ing := range parseIngs(r.Ings) {
			if ing.Name != "" {
				itemSet[ing.Name] = true
			}
		}
	}
	return keys(itemSet), keys(npcSet)
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// insertItems 灌 items 主表，返回「页面名 → 内部id」映射（第3趟要用）。
// 灾厄没有 type/stage/description/image/中文名 → 填空；唯一键是 (source, source_id)。
func insertItems(db *sql.DB, names []string) map[string]int64 {
	stmt, err := db.Prepare(`INSERT INTO items
		(source,source_id,name,name_zh,type,stage,description,image_url,source_url)
		VALUES ('calamity',?,?,'','','','','',?)
		ON DUPLICATE KEY UPDATE name=VALUES(name)`)
	if err != nil {
		log.Fatal("准备 items INSERT 失败：", err)
	}
	defer stmt.Close()
	for _, name := range names {
		sourceURL := "https://calamitymod.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(name, " ", "_"))
		// 3 个 ? 依次对应 source_id / name / source_url，其余字段是字面空串
		if _, err := stmt.Exec(name, name, sourceURL); err != nil {
			log.Printf("  [item 失败] %s：%v", name, err)
		}
	}
	return loadNameMap(db, "items")
}

// insertNPCs 灌 npcs 主表。战斗列 int NOT NULL DEFAULT 0，不填就是 0（灾厄无战斗数据）。
func insertNPCs(db *sql.DB, names []string) map[string]int64 {
	stmt, err := db.Prepare(`INSERT INTO npcs
		(source,source_id,name,name_zh,type,environment,spawn_note,stage,source_url)
		VALUES ('calamity',?,?,'','','','','',?)
		ON DUPLICATE KEY UPDATE name=VALUES(name)`)
	if err != nil {
		log.Fatal("准备 npcs INSERT 失败：", err)
	}
	defer stmt.Close()
	for _, name := range names {
		sourceURL := "https://calamitymod.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(name, " ", "_"))
		if _, err := stmt.Exec(name, name, sourceURL); err != nil {
			log.Printf("  [npc 失败] %s：%v", name, err)
		}
	}
	return loadNameMap(db, "npcs")
}

// loadNameMap 从库里读回「name(即 source_id) → 内部 id」，供关系表查询用。
func loadNameMap(db *sql.DB, table string) map[string]int64 {
	rows, err := db.Query(fmt.Sprintf("SELECT id,source_id FROM %s WHERE source='calamity'", table))
	if err != nil {
		log.Fatal("加载映射失败：", err)
	}
	defer rows.Close()
	m := map[string]int64{}
	for rows.Next() {
		var id int64
		var sid string
		if err := rows.Scan(&id, &sid); err != nil {
			log.Fatal(err)
		}
		m[sid] = id
	}
	return m
}

// ==================== 第 3 趟：灌关系表 ====================

func insertRecipes(db *sql.DB, recipes []cargoCalamityRecipe, byName map[string]int64) {
	// 幂等：先清掉旧的灾厄配方及其材料
	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE ri FROM recipe_ingredients ri
		JOIN recipes r ON r.id=ri.recipe_id WHERE r.source='calamity'`); err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM recipes WHERE source='calamity'`); err != nil {
		log.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}

	rStmt, err := db.Prepare(`INSERT INTO recipes
		(source,result_item_id,result_count,station,version) VALUES ('calamity',?,?,?,'')`)
	if err != nil {
		log.Fatal("准备 recipes INSERT 失败：", err)
	}
	defer rStmt.Close()
	iStmt, err := db.Prepare(`INSERT INTO recipe_ingredients (recipe_id,item_id,count) VALUES (?,?,?)`)
	if err != nil {
		log.Fatal("准备 ingredients INSERT 失败：", err)
	}
	defer iStmt.Close()

	inserted, skipped := 0, 0
	for _, r := range recipes {
		if !isRealPage(r.Page, r.Result) {
			skipped++
			continue
		}
		resultID, ok := byName[strings.TrimSpace(r.Result)]
		if !ok {
			skipped++
			continue
		}
		amount, _ := strconv.Atoi(r.Amount)
		if amount == 0 {
			amount = 1
		}
		res, err := rStmt.Exec(resultID, amount, cleanStation(r.Station))
		if err != nil {
			log.Printf("  [配方失败] %s：%v", r.Result, err)
			continue
		}
		recipeID, _ := res.LastInsertId()
		for _, ing := range parseIngs(r.Ings) {
			if itemID, ok := byName[ing.Name]; ok {
				iStmt.Exec(recipeID, itemID, ing.Count)
			}
		}
		inserted++
	}
	fmt.Printf("  recipes：插入 %d 条，跳过 %d 条\n", inserted, skipped)
}

func insertDrops(db *sql.DB, drops []cargoCalamityDrop, byItem map[string]int64, byNPC map[string]int64) {
	if _, err := db.Exec(`DELETE FROM drops WHERE source='calamity'`); err != nil {
		log.Fatal("清理 drops 失败：", err)
	}
	stmt, err := db.Prepare(`INSERT INTO drops
		(source,npc_id,item_id,quantity_min,quantity_max,rate_text,normal,expert,master)
		VALUES ('calamity',?,?,?,?,?,0,0,0)`)
	if err != nil {
		log.Fatal("准备 drops INSERT 失败：", err)
	}
	defer stmt.Close()

	inserted, skipped := 0, 0
	missingNPC := map[string]int{}
	missingItem := map[string]int{}
	for _, d := range drops {
		npcName := cleanNPCName(d.Npc)
		npcID, ok := byNPC[npcName]
		if !ok {
			missingNPC[npcName]++
			skipped++
			continue
		}
		itemID, ok := byItem[strings.TrimSpace(d.Item)]
		if !ok {
			missingItem[d.Item]++
			skipped++
			continue
		}
		qmin, qmax := parseCalamityAmount(d.Amount)
		if _, err := stmt.Exec(npcID, itemID, qmin, qmax, cleanCalamityRate(d.Chance)); err != nil {
			log.Printf("  [掉落失败] %s -> %s：%v", npcName, d.Item, err)
			continue
		}
		inserted++
	}
	fmt.Printf("  drops：插入 %d 条，跳过 %d 条\n", inserted, skipped)
	if len(missingNPC) > 0 {
		fmt.Printf("  NPC 对不上 %d 个，例：", len(missingNPC))
		for name, n := range missingNPC {
			fmt.Printf(" %q(%d)", name, n)
			break
		}
		fmt.Println()
	}
	if len(missingItem) > 0 {
		fmt.Printf("  物品对不上 %d 个，例：", len(missingItem))
		for name, n := range missingItem {
			fmt.Printf(" %q(%d)", name, n)
			break
		}
		fmt.Println()
	}
}

// ==================== 清洗函数（练手重点，正则都在上面编译好了） ====================

// cleanNPCName：[[Red Devil]] → Red Devil；[[Astral Slime]]<br/>(Post-[[File:...]]) → Astral Slime
func cleanNPCName(s string) string {
	m := wikiLinkRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	name := strings.TrimSpace(m[1])
	if strings.HasPrefix(name, "File:") {
		return ""
	}
	return name
}

// cleanCalamityRate：8.33%&#32;/&#32;'''<abbr...>14.29%</abbr>''' → 8.33%
// 改名避免与 fetch_drops.go 的 cleanRate 冲突（两者同为 package main）
func cleanCalamityRate(s string) string {
	s = entityRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = quoteRe.ReplaceAllString(s, "")
	if m := percentRe.FindString(s); m != "" {
		return m
	}
	if len(s) > 100 {
		s = s[:100]
	}
	return s
}

// parseIngs：‡Blood Orb‡5^‡Bottled Water‡1 → [{Blood Orb,5},{Bottled Water,1}]
// 灾厄分隔符是 ‡ (U+2021)，跟原版 ¦ 不同，别复用原版函数。
func parseIngs(s string) []ingredient {
	var out []ingredient
	for _, part := range strings.Split(s, "^") {
		seg := strings.Split(strings.TrimSpace(part), "\u2021")
		if len(seg) < 2 || strings.TrimSpace(seg[1]) == "" {
			continue
		}
		name := strings.TrimSpace(seg[1])
		cnt, _ := strconv.Atoi(strings.TrimSpace(seg[2])) // 段结构是 名‡数量，seg[0]=空
		if cnt == 0 {
			cnt = 1
		}
		out = append(out, ingredient{Name: name, Count: cnt})
	}
	return out
}

// cleanStation："Alchemy Table only" → "Alchemy Table"
func cleanStation(s string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), " only"))
}

// parseCalamityAmount：灾厄 Amount 多为 "1"，也兼容 "1-2"/"5–20"
func parseCalamityAmount(s string) (int, int) {
	s = strings.ReplaceAll(s, "–", "-")
	parts := strings.Split(s, "-")
	min, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	if len(parts) > 1 {
		if max, _ := strconv.Atoi(strings.TrimSpace(parts[1])); max > 0 {
			if min == 0 {
				min = 1
			}
			return min, max
		}
	}
	if min == 0 {
		min = 1
	}
	return min, min
}

// isRealPage 过滤掉真正的噪声行：Module:xxx 模块页 + result 为空的行。
// 注意：Recipes/Living Loom/register 这种「Recipes/ 开头」的【正是真配方】，绝不能过滤！
func isRealPage(page, result string) bool {
	if strings.TrimSpace(result) == "" {
		return false
	}
	if strings.HasPrefix(page, "Module:") {
		return false
	}
	return true
}
