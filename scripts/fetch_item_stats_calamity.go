// fetch_item_stats_calamity.go
// 从灾厄英文 wiki 的 {{item infobox}} 抓武器数值，回填本地 items 表（source='calamity'）。
// 补 damage/defense/rare/crit/knockback/use_time/damage_type —— 灾厄没有 Cargo Items 表，
// 数值只写在 wikitext 的 infobox 里（已验证 Roxcalibur 的 infobox 含全部字段）。
//
// 用法：
//   $env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//   go run ./scripts/fetch_item_stats_calamity.go
//
// 设计要点：
//   1. 按英文名匹配（= items.source_id），用 prop=revisions 批量抓 wikitext（每批 20）
//   2. 处理 MediaWiki 的规范化（空格↔下划线）和重定向（redirects=1），避免像配图脚本那样漏一批
//   3. 正则抠 infobox 字段；damage 可能是 {{dv|普通|专家|...}}，取第一个值
//   4. sell 不填——灾厄是 {{value|金|银|铜}} 模板，格式复杂且原版脚本已用 Cargo 填过，这里不硬编
//   5. 只 UPDATE 这 7 列，不碰其他字段——幂等可重跑
//   6. 前缀 isc 避免与其他 scripts 脚本的包级标识符重名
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
	iscAPIURL    = "https://calamitymod.wiki.gg/api.php"
	iscUserAgent = "TerrariaHelper/0.10 (personal study project; contact: local)"
	iscBatchSize = 20  // wikitext 比 imageinfo 大，每批小一点
	iscPauseMs   = 500 // 请求间隔，对公共 wiki 友好
)

var (
	// 单行字段：| damage = 180   注意值里可能带 {{dv|...}} 或 <br>，先取整行再用专门的规则清
	iscFieldRe = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?im)^\s*\|\s*` + name + `\s*=\s*([^\n]*)$`)
	}
	iscDamageRe   = iscFieldRe("damage")
	iscDefenseRe  = iscFieldRe("defense")
	iscKnockRe    = iscFieldRe("knockback")
	iscCritRe     = iscFieldRe("critical")
	iscUseRe      = iscFieldRe("use")
	iscRareRe     = iscFieldRe("rare")
	iscDmgTypeRe  = iscFieldRe("damagetype")
	iscDvFirstRe  = regexp.MustCompile(`\{\{dv\|([^|}]+)`) // {{dv|750000|...}} → 750000
	iscNumberRe   = regexp.MustCompile(`[0-9][0-9,]*(?:\.[0-9]+)?`)
	iscInfoboxRe  = regexp.MustCompile(`(?is)\{\{\s*item infobox\b(.*?)\n\}\}`) // 截取 infobox 块
)

// iscItem 本地 items 表里待填数值的灾厄物品
type iscItem struct {
	ID   int
	Name string // = source_id = 英文名
}

// iscStats 从 infobox 抠出的数值（能抠到几个算几个）
type iscStats struct {
	Damage, Defense, Rare, Crit, Knockback, UseTime int
	DamageType                                       string
}

// iscRevisionsResp 对应 prop=revisions&formatversion=2 的返回
type iscRevisionsResp struct {
	Query struct {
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
		Normalized []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"normalized"`
		Redirects []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"redirects"`
	} `json:"query"`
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
		log.Fatal("连接数据库失败:", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("数据库 Ping 失败:", err)
	}

	items, err := iscLoadItems(db)
	if err != nil {
		log.Fatal("读取 items 失败:", err)
	}
	fmt.Printf("待填数值的灾厄物品：%d 个\n", len(items))
	if len(items) == 0 {
		fmt.Println("没有需要处理的记录，退出。")
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	statsMap := make(map[string]iscStats) // key: 物品英文名, value: 抠出的数值
	for start := 0; start < len(items); start += iscBatchSize {
		end := start + iscBatchSize
		if end > len(items) {
			end = len(items)
		}
		batch := items[start:end]
		iscFetchBatch(client, batch, statsMap)
		fmt.Printf("  第 %d-%d 批：累计拿到 %d 条数值\n", start+1, end, len(statsMap))
		if end < len(items) {
			time.Sleep(time.Duration(iscPauseMs) * time.Millisecond)
		}
	}

	// 回填：只更新抠到至少一个数值的行
	stmt, err := db.Prepare(`UPDATE items SET damage=?, defense=?, rare=?, crit=?, knockback=?, use_time=?, damage_type=? WHERE id=?`)
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated, missing := 0, 0
	for _, it := range items {
		st, ok := statsMap[it.Name]
		if !ok || !st.hasAny() {
			missing++
			continue
		}
		if _, err := stmt.Exec(st.Damage, st.Defense, st.Rare, st.Crit, st.Knockback, st.UseTime, st.DamageType, it.ID); err != nil {
			log.Printf("  [失败] %s: %v", it.Name, err)
			continue
		}
		updated++
	}
	fmt.Printf("\n完成：更新 %d 条，跳过 %d 条（无页面/无 infobox/无数值）。\n", updated, missing)
	fmt.Println("sell 未填：灾厄用 {{value}} 模板，格式复杂，不硬编。")
}

func (s iscStats) hasAny() bool {
	return s.Damage > 0 || s.Defense > 0 || s.Rare > 0 || s.Crit > 0 || s.Knockback > 0 || s.UseTime > 0 || s.DamageType != ""
}

func iscLoadItems(db *sql.DB) ([]iscItem, error) {
	rows, err := db.Query("SELECT id, source_id FROM items WHERE source='calamity' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []iscItem
	for rows.Next() {
		var it iscItem
		if err := rows.Scan(&it.ID, &it.Name); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// iscFetchBatch 抓一批 wikitext，抠数值写进 out。
// 关键：处理 normalized（空格↔下划线）和 redirects（重定向页）。
func iscFetchBatch(client *http.Client, batch []iscItem, out map[string]iscStats) {
	titles := make([]string, len(batch))
	for i, it := range batch {
		titles[i] = it.Name
	}
	q := url.Values{}
	q.Set("action", "query")
	q.Set("prop", "revisions")
	q.Set("rvprop", "content")
	q.Set("rvslots", "main")
	q.Set("redirects", "1")
	q.Set("titles", strings.Join(titles, "|"))
	q.Set("format", "json")
	q.Set("formatversion", "2")

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, iscAPIURL+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  构造请求失败：%v", err)
		return
	}
	req.Header.Set("User-Agent", iscUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("  请求失败：%v", err)
		return
	}
	var data iscRevisionsResp
	err = json.NewDecoder(resp.Body).Decode(&data)
	resp.Body.Close()
	if err != nil {
		log.Printf("  解析 JSON 失败：%v", err)
		return
	}
	if data.Error != nil {
		log.Printf("  API 错误 %s: %s", data.Error.Code, data.Error.Info)
		return
	}

	// 建立「最终页标题(规范化) → 原始物品名」映射
	// normalized: 请求名→规范名；redirects: 规范名→重定向目标
	finalToName := make(map[string]string, len(batch))
	normToName := make(map[string]string, len(batch))
	for _, it := range batch {
		normToName[iscNorm(it.Name)] = it.Name
	}
	for _, n := range data.Query.Normalized {
		if name, ok := normToName[iscNorm(n.From)]; ok {
			normToName[iscNorm(n.To)] = name
		}
	}
	for _, r := range data.Query.Redirects {
		if name, ok := normToName[iscNorm(r.From)]; ok {
			finalToName[iscNorm(r.To)] = name
			delete(normToName, iscNorm(r.From))
		}
	}
	for k, name := range normToName {
		finalToName[k] = name
	}

	for _, pg := range data.Query.Pages {
		if pg.Missing || len(pg.Revisions) == 0 {
			continue
		}
		name, ok := finalToName[iscNorm(pg.Title)]
		if !ok {
			continue
		}
		raw := pg.Revisions[0].Slots.Main.Content
		st := iscParseInfobox(raw)
		if st.hasAny() {
			out[name] = st
		}
	}
}

// iscNorm 统一标题：小写 + 空格转下划线
func iscNorm(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", "_"))
}

// iscParseInfobox 从 wikitext 的 {{item infobox}} 块里抠数值
func iscParseInfobox(raw string) iscStats {
	var st iscStats
	m := iscInfoboxRe.FindStringSubmatch(raw)
	if len(m) < 2 {
		return st
	}
	block := m[1]

	st.Damage = iscParseNum(iscDamageRe, block)
	st.Defense = iscParseNum(iscDefenseRe, block)
	st.Rare = iscParseNum(iscRareRe, block)
	st.Crit = iscParseNum(iscCritRe, block)
	st.Knockback = iscParseNum(iscKnockRe, block)
	st.UseTime = iscParseNum(iscUseRe, block)

	if v := iscFieldValue(iscDmgTypeRe, block); v != "" {
		st.DamageType = strings.TrimSpace(v)
	}
	return st
}

// iscParseNum 从字段值里取第一个数字；处理 {{dv|750000|...}} 取第一个
func iscParseNum(re *regexp.Regexp, block string) int {
	v := iscFieldValue(re, block)
	if v == "" {
		return 0
	}
	if dv := iscDvFirstRe.FindStringSubmatch(v); len(dv) >= 2 {
		v = dv[1]
	}
	num := iscNumberRe.FindString(v)
	if num == "" {
		return 0
	}
	n, err := strconv.Atoi(strings.ReplaceAll(num, ",", ""))
	if err != nil {
		return 0
	}
	return n
}

// iscFieldValue 取正则第一个捕获组（字段值）
func iscFieldValue(re *regexp.Regexp, block string) string {
	m := re.FindStringSubmatch(block)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}
