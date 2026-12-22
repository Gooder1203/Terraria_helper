// fetch_fargo.go —— 从 Fargo's Mods Wiki (fargosmods.wiki.gg) 抓 Items + Recipes，
// 灌入现有 items / recipes / recipe_ingredients 表（source='fargo'），沿用灾厄的 source 单表方案。
//
// 架构说明见 docs/Fargo数据接入调研.md。关键点：
//   1. Cargo fields 一次不能超过 4~5 个字段，否则 wiki 抛 MWException → 分 4 批抓 Items，按 _pageName 合并
//   2. 字段是 critical（不是 crit）；internal_name 的 API key 带空格 "internal name"
//   3. 分页用 offset（limit 上限 500，返回体无 continue 字段）
//   4. Items.image 是 [[File:xxx.png]] wikitext → 提取文件名 → imageinfo API 转真实 URL
//   5. 配方分隔符 ‡ (U+2021)，与灾厄 parseIngs 完全兼容
//   6. 幂等：items 用 ON DUPLICATE KEY UPDATE；recipes/ingredients 先按 source='fargo' 删除再插
//
// 用法：
//   $env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//   go run ./scripts/fetch_fargo.go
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
	fargoAPIURL    = "https://fargosmods.wiki.gg/api.php"
	fargoUA        = "TerrariaHelper/0.6 (personal study project; contact: local)"
	fargoLimit     = 500
	fargoPauseMs   = 400
	fargoImageBatch = 50
)

// ---------- 中间结构 ----------

type fargoItem struct {
	PageName     string
	Name         string
	InternalName string // 内部类名，作为 source_id（比页面名稳定）
	ImageFile    string // 从 image wikitext 提取的文件名
	Tooltip      string
	Type1        string
	Type2        string
	Damage       int
	Defense      int
	Knockback    int
	UseTime      int
	Rare         int
	Sell         int64 // 铜币数
	Crit         int
	DamageType   string
	ImageURL     string
}

type fargoRecipe struct {
	Page    string
	Result  string
	Amount  int
	Station string
	Ings    string
}

type fargoIngredient struct {
	Name  string
	Count int
}

// ---------- 正则 ----------

var (
	fargoFileRe    = regexp.MustCompile(`\[\[File:([^\]|]+)`)
	fargoWikiLinkRe = regexp.MustCompile(`\[\[([^\]\|#]+)`)
	fargoHTMLRe    = regexp.MustCompile(`<[^>]*>`)
	fargoDataInfoRe = regexp.MustCompile(`data-info="(\d+)"`)
	fargoNumRe     = regexp.MustCompile(`\d+`)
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

	fmt.Println("=== 第1步：抓 Items（分 4 批字段）===")
	items := fetchFargoItems(client)
	fmt.Printf("Items 去重后 %d 条\n", len(items))

	fmt.Println("=== 第2步：抓 Recipes ===")
	recipes := fetchFargoRecipes(client)
	fmt.Printf("Recipes 抓到 %d 条（已过滤噪声）\n", len(recipes))

	// 关键：Fargo 的 Items 表只有 797 条官方物品页，但配方里大量引用原版物品
	// （Chlorophyte Bar / Mana Crystal / Bottle）和本 mod 无独立页的物品（Corruption Renewal）。
	// 这些名字在 Items 表里查不到 → 必须像灾厄那样从配方里补灌成 stub，
	// 否则配方材料映射命中率只有 14%。
	fmt.Println("=== 第3步：从 Recipes 补灌遗漏物品名 ===")
	items = addStubItemsFromRecipes(items, recipes)

	fmt.Println("=== 第4步：解析图片文件名 → imageinfo URL ===")
	fillFargoImageURLs(client, items)

	fmt.Println("=== 第5步：灌 items ===")
	itemIDMap := insertFargoItems(db, items)

	fmt.Println("=== 第6步：灌 recipes / recipe_ingredients ===")
	insertFargoRecipes(db, recipes, itemIDMap)

	fmt.Println("=== 全部完成 ===")
}

// ==================== 通用 Cargo 查询 ====================

// cargoRows 用 map 承载动态字段（因为 fields 分批，每批 key 不同）
func cargoRows(client *http.Client, table, fields string, offset int) ([]map[string]string, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", table)
	q.Set("fields", fields)
	q.Set("limit", strconv.Itoa(fargoLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")

	var rows []map[string]string
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ { // wiki.gg 偶发 MWException，重试
		lastErr = nil
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
			fargoAPIURL+"?"+q.Encode(), nil)
		req.Header.Set("User-Agent", fargoUA)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(fargoPauseMs*(attempt+1)) * time.Millisecond)
			continue
		}
		var data struct {
			CargoQuery []struct {
				Title map[string]string `json:"title"`
			} `json:"cargoquery"`
			Error *struct {
				Code string `json:"code"`
				Info string `json:"info"`
			} `json:"error"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&data)
		resp.Body.Close()
		if decErr != nil {
			lastErr = decErr
			time.Sleep(time.Duration(fargoPauseMs*(attempt+1)) * time.Millisecond)
			continue
		}
		if data.Error != nil {
			lastErr = fmt.Errorf("API %s: %s", data.Error.Code, data.Error.Info)
			time.Sleep(time.Duration(fargoPauseMs*(attempt+1)) * time.Millisecond)
			continue
		}
		rows = make([]map[string]string, 0, len(data.CargoQuery))
		for _, r := range data.CargoQuery {
			rows = append(rows, r.Title)
		}
		return rows, nil
	}
	return nil, lastErr
}

// ==================== 第1步：抓 Items ====================

func fetchFargoItems(client *http.Client) []*fargoItem {
	byPage := map[string]*fargoItem{}

	// 每批字段 ≤ 5，按 _pageName 合并。internal_name 的 API key 是 "internal name"（带空格）
	batches := []string{
		"_pageName,name,internal_name,image,tooltip",
		"_pageName,type,type2,type3,damagetype",
		"_pageName,damage,defense,knockback,usetime",
		"_pageName,rare,sell,critical",
	}
	for bi, fields := range batches {
		for offset := 0; ; offset += fargoLimit {
			rows, err := cargoRows(client, "Items", fields, offset)
			if err != nil {
				log.Fatalf("Items 批次%d offset=%d 失败：%v", bi, offset, err)
			}
			if len(rows) == 0 {
				break
			}
			for _, r := range rows {
				page := strings.TrimSpace(r["_pageName"])
				if page == "" {
					continue
				}
				it := byPage[page]
				if it == nil {
					it = &fargoItem{PageName: page}
					byPage[page] = it
				}
				applyFargoItemRow(it, r)
			}
			fmt.Printf("  Items 批次%d offset=%d：%d 条，累计 %d\n", bi+1, offset, len(rows), len(byPage))
			time.Sleep(fargoPauseMs * time.Millisecond)
		}
	}

	out := make([]*fargoItem, 0, len(byPage))
	for _, it := range byPage {
		if it.Name == "" {
			it.Name = it.PageName
		}
		if it.InternalName == "" {
			it.InternalName = it.PageName // 兜底：没内部名就用页面名
		}
		if m := fargoFileRe.FindStringSubmatch(it.ImageFile); m != nil {
			it.ImageFile = strings.TrimSpace(m[1])
		}
		out = append(out, it)
	}
	return out
}

func applyFargoItemRow(it *fargoItem, r map[string]string) {
	if v := strings.TrimSpace(r["name"]); v != "" {
		it.Name = v
	}
	if v := strings.TrimSpace(r["internal name"]); v != "" {
		it.InternalName = v
	}
	if v := strings.TrimSpace(r["image"]); v != "" {
		it.ImageFile = v
	}
	if v := strings.TrimSpace(r["tooltip"]); v != "" {
		it.Tooltip = v
	}
	if v := strings.TrimSpace(r["type"]); v != "" {
		it.Type1 = v
	}
	if v := strings.TrimSpace(r["type2"]); v != "" && it.Type1 != "" {
		it.Type1 += " / " + v
	} else if v != "" {
		it.Type1 = v
	}
	if v := strings.TrimSpace(r["damagetype"]); v != "" {
		it.DamageType = v
	}
	// 关键：本函数每批都会调用，某批没有的字段 r[key] 是空串，Atoi("")=0 会覆盖前批已设的值。
	// 所以每个数值字段都必须「非空才赋值」。
	if v := strings.TrimSpace(r["damage"]); v != "" {
		it.Damage, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["defense"]); v != "" {
		it.Defense, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["knockback"]); v != "" {
		it.Knockback, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["usetime"]); v != "" {
		it.UseTime, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["rare"]); v != "" {
		it.Rare, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["critical"]); v != "" {
		it.Crit, _ = strconv.Atoi(v)
	}
	if v := strings.TrimSpace(r["sell"]); v != "" {
		it.Sell = parseFargoSell(v)
	}
}

// parseFargoSell：从 HTML 金币 span 里取 data-info（铜币数）。
// 样本有多个 data-info（金/银/铜分开）：<span data-info="0"></span><span data-info="2"></span>...
// 取所有 data-info 按位权求和：第 1 个是铜、第 2 个是银(×100)、第 3 个是金(×10000)、第 4 个是铂(×1000000)
func parseFargoSell(s string) int64 {
	all := fargoDataInfoRe.FindAllStringSubmatch(s, -1)
	if len(all) == 0 {
		return 0
	}
	weights := []int64{1, 100, 10000, 1000000}
	var total int64
	for i, m := range all {
		v, _ := strconv.ParseInt(m[1], 10, 64)
		w := int64(1)
		if i < len(weights) {
			w = weights[i]
		}
		total += v * w
	}
	return total
}

// ==================== 第2步：图片 URL ====================

func fillFargoImageURLs(client *http.Client, items []*fargoItem) {
	// 收集所有文件名
	names := make([]string, 0, len(items))
	for _, it := range items {
		if it.ImageFile != "" {
			names = append(names, it.ImageFile)
		}
	}

	urlByFile := map[string]string{}
	for start := 0; start < len(names); start += fargoImageBatch {
		end := start + fargoImageBatch
		if end > len(names) {
			end = len(names)
		}
		batch := names[start:end]

		q := url.Values{}
		q.Set("action", "query")
		titles := make([]string, 0, len(batch))
		for _, f := range batch {
			titles = append(titles, "File:"+f)
		}
		q.Set("titles", strings.Join(titles, "|"))
		q.Set("prop", "imageinfo")
		q.Set("iiprop", "url")
		q.Set("redirects", "1")
		q.Set("format", "json")
		q.Set("formatversion", "2")

		var data struct {
			Query struct {
				Pages []struct {
					Title     string `json:"title"`
					Missing   bool   `json:"missing"`
					ImageInfo []struct {
						URL string `json:"url"`
					} `json:"imageinfo"`
				} `json:"pages"`
				Redirects []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"redirects"`
			} `json:"query"`
		}
		for attempt := 0; attempt < 3; attempt++ {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
				fargoAPIURL+"?"+q.Encode(), nil)
			req.Header.Set("User-Agent", fargoUA)
			resp, err := client.Do(req)
			if err != nil {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			err = json.NewDecoder(resp.Body).Decode(&data)
			resp.Body.Close()
			if err == nil {
				break
			}
		}

		// redirects：title 可能变成规范化后的名字，建映射回原始索引
		redirectMap := map[string]string{}
		for _, rd := range data.Query.Redirects {
			redirectMap[rd.To] = rd.From
		}
		for _, p := range data.Query.Pages {
			if p.Missing || len(p.ImageInfo) == 0 {
				continue
			}
			file := strings.TrimPrefix(p.Title, "File:")
			if orig, ok := redirectMap[file]; ok {
				file = strings.TrimPrefix(orig, "File:")
			}
			urlByFile[file] = p.ImageInfo[0].URL
		}
		fmt.Printf("  imageinfo 批次 %d-%d：解析到 %d 个 URL（累计 %d）\n",
			start, end, len(data.Query.Pages), len(urlByFile))
		time.Sleep(fargoPauseMs * time.Millisecond)
	}

	hit := 0
	for _, it := range items {
		if u, ok := urlByFile[it.ImageFile]; ok {
			it.ImageURL = u
			hit++
		}
	}
	fmt.Printf("  物品图命中 %d/%d\n", hit, len(items))
}

// ==================== 第3步：抓 Recipes ====================

func fetchFargoRecipes(client *http.Client) []fargoRecipe {
	var out []fargoRecipe
	for offset := 0; ; offset += fargoLimit {
		rows, err := cargoRows(client, "Recipes", "_pageName,result,amount,station,ings", offset)
		if err != nil {
			log.Fatalf("Recipes offset=%d 失败：%v", offset, err)
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			result := strings.TrimSpace(r["result"])
			if result == "" || strings.HasPrefix(r["_pageName"], "Module:") {
				continue
			}
			amount, _ := strconv.Atoi(strings.TrimSpace(r["amount"]))
			if amount <= 0 {
				amount = 1
			}
			out = append(out, fargoRecipe{
				Page:    r["_pageName"],
				Result:  result,
				Amount:  amount,
				Station: strings.TrimSpace(r["station"]),
				Ings:    r["ings"],
			})
		}
		fmt.Printf("  Recipes offset=%d：本批 %d 条，累计 %d\n", offset, len(rows), len(out))
		time.Sleep(fargoPauseMs * time.Millisecond)
	}
	return out
}

// ==================== 第3步：从 Recipes 补灌遗漏物品 ====================

// addStubItemsFromRecipes：把配方 result/ings 里出现但 Items 表没有的名字补成 stub。
// 用页面显示名当 source_id（兜底 stable key），属性全 0，等后续脚本回填。
func addStubItemsFromRecipes(items []*fargoItem, recipes []fargoRecipe) []*fargoItem {
	known := map[string]bool{}
	for _, it := range items {
		known[it.PageName] = true
		known[it.Name] = true
		known[it.InternalName] = true
	}
	added := 0
	for _, r := range recipes {
		if !known[r.Result] {
			known[r.Result] = true
			items = append(items, &fargoItem{
				PageName: r.Result, Name: r.Result, InternalName: r.Result,
			})
			added++
		}
		for _, ing := range parseFargoIngs(r.Ings) {
			if ing.Name != "" && !known[ing.Name] {
				known[ing.Name] = true
				items = append(items, &fargoItem{
					PageName: ing.Name, Name: ing.Name, InternalName: ing.Name,
				})
				added++
			}
		}
	}
	fmt.Printf("  补灌 stub 物品 %d 条（总 %d）\n", added, len(items))
	return items
}

// ==================== 第4步：灌 items ====================

func insertFargoItems(db *sql.DB, items []*fargoItem) map[string]int64 {
	// 幂等：ON DUPLICATE KEY UPDATE 覆盖（source,source_id 唯一键）
	stmt, err := db.Prepare(`INSERT INTO items
		(source,source_id,name,name_zh,type,stage,description,image_url,source_url,
		 damage,defense,rare,sell,crit,knockback,use_time,damage_type)
		VALUES ('fargo',?,?,'','','',?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
		 name=VALUES(name),type=VALUES(type),description=VALUES(description),
		 image_url=VALUES(image_url),source_url=VALUES(source_url),
		 damage=VALUES(damage),defense=VALUES(defense),rare=VALUES(rare),
		 sell=VALUES(sell),crit=VALUES(crit),knockback=VALUES(knockback),
		 use_time=VALUES(use_time),damage_type=VALUES(damage_type)`)
	if err != nil {
		log.Fatal("准备 items INSERT 失败：", err)
	}
	defer stmt.Close()

	for _, it := range items {
		sourceURL := "https://fargosmods.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(it.PageName, " ", "_"))
		desc := cleanFargoTooltip(it.Tooltip)
		_, err := stmt.Exec(it.InternalName, it.Name, desc, it.ImageURL, sourceURL,
			it.Damage, it.Defense, it.Rare, it.Sell, it.Crit, it.Knockback, it.UseTime, it.DamageType)
		if err != nil {
			log.Printf("  [item 失败] %s：%v", it.Name, err)
		}
	}

	// 读回「source_id / name / name_zh → 内部 id」多键映射。
	// 配方的 ings 用的是页面显示名（如 Chlorophyte Bar），而 source_id 存的是 internal_name，
	// 两者不同，所以必须把 name 也作为键；否则配方材料大面积对不上。
	rows, err := db.Query("SELECT id,source_id,name FROM items WHERE source='fargo'")
	if err != nil {
		log.Fatal("加载 items 映射失败：", err)
	}
	defer rows.Close()
	m := map[string]int64{}
	for rows.Next() {
		var id int64
		var sid, name string
		if err := rows.Scan(&id, &sid, &name); err != nil {
			log.Fatal(err)
		}
		if sid != "" {
			m[sid] = id
		}
		if name != "" {
			m[name] = id
		}
	}
	fmt.Printf("  items 映射 %d 键（含 source_id + name 双键）\n", len(m))
	return m
}

// cleanFargoTooltip：去 wiki 链接 / HTML / 粗体标记，保留可读文本
func cleanFargoTooltip(s string) string {
	s = fargoWikiLinkRe.ReplaceAllString(s, "$1")
	s = fargoHTMLRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "'''", "")
	s = strings.ReplaceAll(s, "''", "")
	s = strings.ReplaceAll(s, "<br/>", " ")
	s = strings.TrimSpace(s)
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

// ==================== 第5步：灌 recipes ====================

func insertFargoRecipes(db *sql.DB, recipes []fargoRecipe, byName map[string]int64) {
	// 先清旧数据（幂等）
	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE ri FROM recipe_ingredients ri
		JOIN recipes r ON r.id=ri.recipe_id WHERE r.source='fargo'`); err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec("DELETE FROM recipes WHERE source='fargo'"); err != nil {
		log.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}

	rStmt, err := db.Prepare(`INSERT INTO recipes
		(source,result_item_id,result_count,station,version) VALUES ('fargo',?,?,?,'')`)
	if err != nil {
		log.Fatal("准备 recipes INSERT 失败：", err)
	}
	defer rStmt.Close()
	iStmt, err := db.Prepare("INSERT INTO recipe_ingredients (recipe_id,item_id,count) VALUES (?,?,?)")
	if err != nil {
		log.Fatal("准备 ingredients INSERT 失败：", err)
	}
	defer iStmt.Close()

	inserted, skipped := 0, 0
	for _, r := range recipes {
		// result 可能是页面显示名，也可能是内部名；两边都试
		resultID, ok := byName[r.Result]
		if !ok {
			skipped++
			continue
		}
		res, err := rStmt.Exec(resultID, r.Amount, r.Station)
		if err != nil {
			log.Printf("  [配方失败] %s：%v", r.Result, err)
			continue
		}
		recipeID, _ := res.LastInsertId()
		for _, ing := range parseFargoIngs(r.Ings) {
			if itemID, ok := byName[ing.Name]; ok {
				iStmt.Exec(recipeID, itemID, ing.Count)
			}
		}
		inserted++
	}
	fmt.Printf("  recipes：插入 %d 条，跳过 %d 条\n", inserted, skipped)
}

// parseFargoIngs：‡名‡数量^‡名‡数量 → [{名,数量}...]，与灾厄 parseIngs 相同
func parseFargoIngs(s string) []fargoIngredient {
	var out []fargoIngredient
	for _, part := range strings.Split(s, "^") {
		seg := strings.Split(strings.TrimSpace(part), "\u2021")
		if len(seg) < 3 || strings.TrimSpace(seg[1]) == "" {
			continue
		}
		name := strings.TrimSpace(seg[1])
		cnt, _ := strconv.Atoi(strings.TrimSpace(seg[2]))
		if cnt <= 0 {
			cnt = 1
		}
		out = append(out, fargoIngredient{Name: name, Count: cnt})
	}
	return out
}
