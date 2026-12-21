// fetch_npc_stats_calamity.go
// 从灾厄英文 wiki 的 {{npc infobox}} 抓 Boss/敌怪战斗数值，回填本地 npcs 表（source='calamity'）。
// 补 life/defense/damage 五档（普通/专家/复仇/大师/死亡）——灾厄没有 Cargo NPCs 表，
// 数值只写在 wikitext 的 infobox 里。
//
// 用法：
//
//	$env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_npc_stats_calamity.go
//
// 设计要点（关键，改之前先读）：
//  1. 按 source_id（清洗后的英文页面名，= npcs.source_id）批量抓 wikitext（prop=revisions，每批 20）。
//     处理 normalized（空格↔下划线）和 redirects=1，避免像配图脚本那样漏一批。
//  2. 主数值只取页面里第一块 {{npc infobox}}（= Phase 1）。Calamitas/Hive Mind/Empress of Light
//     等有 Phase 1/2 双 infobox，第一块是标准 {{dv|...}}，第二块多是斜杠血条，避开它。
//     但神明吞噬者、月亮领主等多部位/多阶段 Boss 的防御/伤害分散在后续各部位/阶段块里，
//     所以主块缺防御/伤害时会解析全部块汇总（见 fnscFillParts），逐块一行写入 stats_note。
//  3. life 是 {{dv|normal|expert|revengeance|master|death}} —— 位置参数顺序（NEW 实现）：
//     位置 1=普通 2=专家 3=复仇 4=大师 5=death。用 Phase 2 命名模板交叉核对过
//     （{{master}} 对应位置 4、{{death}} 对应位置 5）。
//     实测 239 个 dv 调用全部是 5 位置、无 legacy 参数，故不做 legacy 分支。
//  4. damage 一个 NPC 列多种攻击、各带一个 {{dv|...}}：取所有 dv 的「对应位置最大值」
//     作为该档 damage（= 最高单击伤害）。
//     灾厄 2.x 以后 Wiki 的 damage 多数只写三档 {{dv|普通|专家||大师}}，复仇/死亡位留空
//     （life 仍然五档全写）。空位不能当 0：按游戏内规则，复仇/死亡伤害缺省时沿用大师档
//     （如 Dragonfolly {{dv|80|160||240}} → 复仇/死亡都是 240；中文灾厄维基导出的
//     游戏 Data 也是 Revenge=Death=Master 数值）。
//     另外 dv 支持 {{dv|75|boost=0}} / boost=0.15 这种写法（模板会自己算专家/大师，
//     复仇/死亡在 boost≠0 时由 expert*(1+boost) / expert*(1+boost*1.6) 推出），也要模拟。
//  5. defense 取第一块里的第一个数字（部分带 Phase 说明，如 "15 (Phase 1)<br/>..."）。
//  6. 只 UPDATE 抠到数值的行，幂等可重跑；不碰 name/中文名等其他字段。
//  7. 前缀 fnsc 避免与其他 scripts 脚本的包级标识符重名。
//  8. 传奇/恶意档由天顶种子触发，infobox 无对应字段，本脚本不处理（见 init_npc_difficulty.sql）。
//  9. 重抓条件：life=0（从没填过）或 damage>0 但复仇/死亡伤害缺 0（老版本脚本抓漏），
//     保证修完解析逻辑后能直接回填老库。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"Terraria_helper/scripts/cnlocalize"

	_ "github.com/go-sql-driver/mysql"
)

const (
	fnscAPIURL    = "https://calamitymod.wiki.gg/api.php"
	fnscUserAgent = "TerrariaHelper/0.11 (personal study project; contact: local)"
	fnscBatchSize = 20
	fnscPauseMs   = 500
)

var (
	// 第一块 {{npc infobox}} 的内容（非贪婪遇第一个 \n}} 停）
	fnscInfoboxRe = regexp.MustCompile(`(?is)\{\{\s*npc infobox\b(.*?)\n\}\}`)
	// 单行字段：| life = 值
	fnscFieldRe = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?im)^\s*\|\s*` + name + `\s*=\s*([^\n]*)$`)
	}
	fnscLifeRe    = fnscFieldRe("life")
	fnscDefenseRe = fnscFieldRe("defense")
	fnscDamageRe  = fnscFieldRe("damage")
	fnscNameRe    = fnscFieldRe("name")
	fnscNameSubRe = fnscFieldRe("namesub")
	// 一个 {{dv|a|b|c|d|e}} 的内容
	fnscDvRe = regexp.MustCompile(`\{\{dv\|([^}]*)\}\}`)
	// 取第一个数字（支持千分位逗号）
	fnscNumberRe = regexp.MustCompile(`[0-9][0-9,]*(?:\.[0-9]+)?`)
)

// fnscNPC 待填数值的灾厄 NPC
type fnscNPC struct {
	ID       int64
	PageName string // = source_id = 英文页面名
	NameZH   string
}

// fnscStats 从 infobox 抠出的五档数值（普通/专家/复仇/大师/死亡）
type fnscStats struct {
	Life, LifeExpert, LifeRevengeance, LifeMaster, LifeDeath           int
	Defense, DefenseExpert, DefenseMaster                              int
	Damage, DamageExpert, DamageRevengeance, DamageMaster, DamageDeath int
	StatsNote                                                          string // 多部位/多阶段 Boss 的部位明细
}

func (s fnscStats) hasAny() bool {
	return s.Life > 0 || s.Defense > 0 || s.Damage > 0 ||
		s.LifeRevengeance > 0 || s.LifeDeath > 0
}

// fnscRevisionsResp 对应 prop=revisions&formatversion=2 的返回
type fnscRevisionsResp struct {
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

	npcs, err := fnscLoadNPCs(db)
	if err != nil {
		log.Fatal("读取 npcs 失败:", err)
	}
	fmt.Printf("待填战斗数值的灾厄 NPC：%d 个\n", len(npcs))
	if len(npcs) == 0 {
		fmt.Println("没有需要处理的记录，退出。")
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	statsMap := make(map[string]fnscStats) // key: 页面名, value: 抠出的数值
	for start := 0; start < len(npcs); start += fnscBatchSize {
		end := start + fnscBatchSize
		if end > len(npcs) {
			end = len(npcs)
		}
		fnscFetchBatch(client, npcs[start:end], statsMap)
		fmt.Printf("  第 %d-%d 批：累计拿到 %d 条数值\n", start+1, end, len(statsMap))
		if end < len(npcs) {
			time.Sleep(time.Duration(fnscPauseMs) * time.Millisecond)
		}
	}

	stmt, err := db.Prepare(`UPDATE npcs SET life=?, defense=?, defense_expert=?, defense_master=?, damage=?, life_expert=?, life_master=?, damage_expert=?, damage_master=?, life_revengeance=?, damage_revengeance=?, life_death=?, damage_death=?, stats_note=? WHERE id=?`)
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated, missing := 0, 0
	for _, npc := range npcs {
		st, ok := statsMap[npc.PageName]
		if !ok || !st.hasAny() {
			missing++
			continue
		}
		if _, err := stmt.Exec(st.Life, st.Defense, st.DefenseExpert, st.DefenseMaster, st.Damage, st.LifeExpert, st.LifeMaster, st.DamageExpert, st.DamageMaster,
			st.LifeRevengeance, st.DamageRevengeance, st.LifeDeath, st.DamageDeath, st.StatsNote, npc.ID); err != nil {
			log.Printf("  [失败] %s: %v", npc.PageName, err)
			continue
		}
		updated++
	}
	fmt.Printf("\n完成：更新 %d 条，跳过 %d 条（无页面/无 infobox/无数值）。\n", updated, missing)
	fmt.Println("说明：五档(普通/专家/复仇/大师/死亡)已全部回填；Wiki 未单列复仇/死亡伤害时沿用大师档；多部位/多阶段 Boss 主信息框缺防御/伤害时，从后续部位/阶段 infobox 汇总：主字段取各部位最大值，stats_note 按阶段/部位逐行写入（生命/防御/伤害）；传奇/恶意档 infobox 无字段，不处理。")
}

// fnscLoadNPCs 读出待填的灾厄 NPC。解析规则改过多次（复仇/死亡伤害回填、防御三档、
// 多部位 Boss 部位明细），旧库单靠缺失条件漏掉「主字段有值但整体/部位不全」的行，
// 这里直接全量重抓 source='calamity'（约 240 条，十几秒），脚本本身幂等 UPDATE。
func fnscLoadNPCs(db *sql.DB) ([]fnscNPC, error) {
	rows, err := db.Query("SELECT id, source_id, name_zh FROM npcs WHERE source='calamity' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fnscNPC
	for rows.Next() {
		var n fnscNPC
		if err := rows.Scan(&n.ID, &n.PageName, &n.NameZH); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// fnscFetchBatch 抓一批 wikitext，抠数值写进 out（处理 normalized/redirects）。
func fnscFetchBatch(client *http.Client, batch []fnscNPC, out map[string]fnscStats) {
	titles := make([]string, len(batch))
	for i, n := range batch {
		titles[i] = n.PageName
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

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fnscAPIURL+"?"+q.Encode(), nil)
	if err != nil {
		log.Printf("  构造请求失败：%v", err)
		return
	}
	req.Header.Set("User-Agent", fnscUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("  请求失败：%v", err)
		return
	}
	var data fnscRevisionsResp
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

	// 建立「最终页标题(规范化) → 原始页面名」映射：normalized 后再 redirects
	finalToName := make(map[string]string, len(batch))
	normToName := make(map[string]string, len(batch))
	for _, n := range batch {
		normToName[fnscNorm(n.PageName)] = n.PageName
	}
	for _, nz := range data.Query.Normalized {
		if name, ok := normToName[fnscNorm(nz.From)]; ok {
			normToName[fnscNorm(nz.To)] = name
		}
	}
	for _, r := range data.Query.Redirects {
		if name, ok := normToName[fnscNorm(r.From)]; ok {
			finalToName[fnscNorm(r.To)] = name
			delete(normToName, fnscNorm(r.From))
		}
	}
	for k, name := range normToName {
		finalToName[k] = name
	}

	for _, pg := range data.Query.Pages {
		if pg.Missing || len(pg.Revisions) == 0 {
			continue
		}
		name, ok := finalToName[fnscNorm(pg.Title)]
		if !ok {
			continue
		}
		raw := pg.Revisions[0].Slots.Main.Content
		st := fnscParseInfobox(raw)
		fnscFillParts(raw, &st) // 多部位/多阶段 Boss：从后续 infobox 补防御/伤害
		if st.hasAny() {
			out[name] = st
		}
	}
}

// fnscNorm 统一标题：小写 + 空格转下划线
func fnscNorm(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", "_"))
}

// fnscBlocks 返回页面里所有 {{npc infobox}} 的块内容（不含外层括号）。
// 多数 Boss 页面只有一块；多部位/多阶段 Boss（神明吞噬者、月亮领主、双子魔眼、
// 世界吞噬者、Exo Mechs 等）主信息框只有生命，防御/伤害分散在后续的头部/身体/尾部/各阶段块里。
func fnscBlocks(raw string) []string {
	ms := fnscInfoboxRe.FindAllStringSubmatch(raw, -1)
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		if len(m) >= 2 {
			out = append(out, m[1])
		}
	}
	return out
}

// fnscParseInfobox 解析页面第一块 {{npc infobox}}（主信息框）。
func fnscParseInfobox(raw string) fnscStats {
	blocks := fnscBlocks(raw)
	if len(blocks) == 0 {
		return fnscStats{}
	}
	return fnscParseBlock(blocks[0])
}

// fnscParseBlock 解析单块 {{npc infobox}} 的内容。
func fnscParseBlock(block string) fnscStats {
	var st fnscStats

	// life：单个 {{dv|...}}，五档全取（位置 1/2/3/4/5 = 普通/专家/复仇/大师/死亡）
	// 少数子块（如 Cosmic Lantern 的 life=3、Draedon 的 16,000）是纯数字，取普通值即可，
	// 用于多部位汇总时按生命比例过滤小实体。
	if v := fnscFieldValue(fnscLifeRe, block); v != "" {
		if dv := fnscDvRe.FindStringSubmatch(v); len(dv) >= 2 {
			pos := fnscFirstDv(v)
			st.Life = pos[0]
			st.LifeExpert = pos[1]
			st.LifeRevengeance = pos[2]
			st.LifeMaster = pos[3]
			st.LifeDeath = pos[4]
		} else {
			st.Life = fnscFirstNum(v)
		}
	}

	// defense：多数怪是单值（不分难度），少数写成 {{dv|2|4|||8}} 分档；
	// 空档沿用已给出的低档（不给专家/大师留 0，避免回答出现「专家防御 0」）。
	if v := fnscFieldValue(fnscDefenseRe, block); v != "" {
		if dv := fnscDvRe.FindStringSubmatch(v); len(dv) >= 2 {
			pos := fnscDvPositions(dv[1])
			st.Defense = pos[0]
			st.DefenseExpert = pos[1]
			st.DefenseMaster = pos[3]
			if st.DefenseExpert == 0 {
				st.DefenseExpert = st.Defense
			}
			if st.DefenseMaster == 0 {
				st.DefenseMaster = st.DefenseExpert
			}
		} else {
			d := fnscFirstNum(v)
			st.Defense, st.DefenseExpert, st.DefenseMaster = d, d, d
		}
	}

	// damage：所有 {{dv|...}} 的五档各取最大（最高单击伤害）
	if v := fnscFieldValue(fnscDamageRe, block); v != "" {
		for _, dv := range fnscDvRe.FindAllStringSubmatch(v, -1) {
			pos := fnscDvPositions(dv[1])
			// 灾厄 2.x 的 damage 只写普通/专家/大师三档，复仇/死亡位留空：
			// 按游戏规则回填为大师档（不是 0）
			if pos[2] == 0 && pos[3] > 0 {
				pos[2] = pos[3]
			}
			if pos[4] == 0 && pos[3] > 0 {
				pos[4] = pos[3]
			}
			if pos[0] > st.Damage {
				st.Damage = pos[0]
			}
			if pos[1] > st.DamageExpert {
				st.DamageExpert = pos[1]
			}
			if pos[2] > st.DamageRevengeance {
				st.DamageRevengeance = pos[2]
			}
			if pos[3] > st.DamageMaster {
				st.DamageMaster = pos[3]
			}
			if pos[4] > st.DamageDeath {
				st.DamageDeath = pos[4]
			}
		}
	}
	return st
}

// fnscBlockLabel 取子块的展示名：name +（namesub），都缺省用 fallback。
func fnscBlockLabel(block, fallback string) string {
	name := fnscFieldValue(fnscNameRe, block)
	sub := fnscFieldValue(fnscNameSubRe, block)
	if name == "" {
		name = fallback
	}
	if sub != "" {
		return name + "（" + sub + "）"
	}
	return name
}

// fnscIsMainPart 判断子块的 name 是否以主 Boss 名开头（如 "Eater of Worlds Head"）。
// 主名复数、子块用单数（The Perforators → The Perforator Head）也算。
func fnscIsMainPart(mainName, block string) bool {
	if mainName == "" {
		return false
	}
	name := strings.ToLower(fnscFieldValue(fnscNameRe, block))
	if name == "" {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(mainName), "s")
	return strings.HasPrefix(name, base)
}

// fnscPart 一个部位/阶段块的数值。Phase=true 表示这是同一 Boss 的阶段块（namesub 含 Phase），
// 否则是按部位/子体（头、身、尾、子机甲等）拆的块。
type fnscPart struct {
	Label                                                              string
	Phase                                                              bool
	Life, LifeExpert, LifeRevengeance, LifeMaster, LifeDeath           int
	Defense, DefenseExpert, DefenseMaster                              int
	Damage, DamageExpert, DamageRevengeance, DamageMaster, DamageDeath int
}

// fnscFillParts 多部位/多阶段 Boss 兜底：主信息框没给整体防御/伤害时，
// 从页面内其余 {{npc infobox}}（头部/身体/尾部/各阶段等）汇总——
//   - 主字段回填为各部位每档最大值（只问整体时也有数）；
//   - StatsNote 按 wiki 顺序逐块一行写入明细，回答可逐部位/阶段说明，避免把最大值当整体值。
func fnscFillParts(raw string, st *fnscStats) {
	blocks := fnscBlocks(raw)
	if len(blocks) <= 1 {
		return
	}
	needDef := st.Defense == 0
	needDmg := st.Damage == 0
	if !needDef && !needDmg {
		return
	}
	mainLife := st.Life
	mainName := fnscFieldValue(fnscNameRe, blocks[0])

	var parts []fnscPart
	seen := make(map[string]bool)
	for i, b := range blocks[1:] {
		sub := fnscParseBlock(b)
		if sub.Defense == 0 && sub.Damage == 0 {
			continue
		}
		// 过滤召唤物/可破坏障碍等小实体：普通生命不到主 Boss 的 1/10
		// （探针、宇宙灯、岩石、冰盾、Draedon 等）。
		// 例外：名字明确是本 Boss 的部位（如 Eater of Worlds Head，世界吞噬者每节血只有总血的 1.5%）。
		if mainLife > 0 && sub.Life > 0 && sub.Life*10 < mainLife && !fnscIsMainPart(mainName, b) {
			continue
		}
		label := fnscBlockLabel(b, fmt.Sprintf("部位%d", i+1))
		if seen[label] {
			continue
		}
		seen[label] = true
		phase := strings.Contains(strings.ToLower(fnscFieldValue(fnscNameSubRe, b)), "phase")
		parts = append(parts, fnscPart{
			Label: label, Phase: phase,
			Life: sub.Life, LifeExpert: sub.LifeExpert, LifeRevengeance: sub.LifeRevengeance,
			LifeMaster: sub.LifeMaster, LifeDeath: sub.LifeDeath,
			Defense: sub.Defense, DefenseExpert: sub.DefenseExpert, DefenseMaster: sub.DefenseMaster,
			Damage: sub.Damage, DamageExpert: sub.DamageExpert, DamageRevengeance: sub.DamageRevengeance,
			DamageMaster: sub.DamageMaster, DamageDeath: sub.DamageDeath,
		})
	}
	if len(parts) == 0 {
		return
	}
	if needDef {
		for _, p := range parts {
			if p.Defense > st.Defense {
				st.Defense = p.Defense
			}
			if p.DefenseExpert > st.DefenseExpert {
				st.DefenseExpert = p.DefenseExpert
			}
			if p.DefenseMaster > st.DefenseMaster {
				st.DefenseMaster = p.DefenseMaster
			}
		}
	}
	if needDmg {
		for _, p := range parts {
			if p.Damage > st.Damage {
				st.Damage = p.Damage
			}
			if p.DamageExpert > st.DamageExpert {
				st.DamageExpert = p.DamageExpert
			}
			if p.DamageRevengeance > st.DamageRevengeance {
				st.DamageRevengeance = p.DamageRevengeance
			}
			if p.DamageMaster > st.DamageMaster {
				st.DamageMaster = p.DamageMaster
			}
			if p.DamageDeath > st.DamageDeath {
				st.DamageDeath = p.DamageDeath
			}
		}
	}
	st.StatsNote = fnscPartsNote(parts)
}

// fnscPartsNote 把部位/阶段明细拼成给 LLM 看的逐行文本：一个部位或一个阶段一行，
// 顺序与 wiki 页面一致，不合并同数值部位（合并会抹掉阶段/部位身份）。
// 例（生命与伤害依次为 普通/专家/复仇/大师/死亡，防御为 普通/专家/大师；缺档写「—」）：
//
//  1. The Devourer of Gods Head[部位/子体]：生命=750000/1200000/1440000/1530000/1836000；防御=50；伤害=235/470/705/705/705
//  2. The Devourer of Gods Head（Final Phase）[阶段]：生命=487500/—/—/—/—；防御=50；伤害=250/500/750/750/750
func fnscPartsNote(parts []fnscPart) string {
	const maxLines = 16 // 极端页面（多机甲多阶段）防爆版面，正常 2~8 行
	var sb strings.Builder
	for i, p := range parts {
		if i >= maxLines {
			fmt.Fprintf(&sb, "…另有 %d 个部位/阶段未展开\n", len(parts)-maxLines)
			break
		}
		kind := "部位/子体"
		if p.Phase {
			kind = "阶段"
		}
		fmt.Fprintf(&sb, "%d. %s[%s]：生命=%s；防御=%s；伤害=%s\n", i+1, cnlocalize.LocalizePartLabel(p.Label), kind,
			fnscLifeText(p), fnscDefenseText(p), fnscDamageText(p))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// fnscLifeText 部位/阶段自身生命五档；wiki 该块没写生命时如实标注，
// 不拿 Boss 总生命冒充；只写了前几档（如 Second Form 只给普通档）时，
// 空缺档写「—」，不能写 0 让模型误读成「该难度生命为 0」。
func fnscLifeText(p fnscPart) string {
	if p.Life == 0 && p.LifeExpert == 0 && p.LifeRevengeance == 0 && p.LifeMaster == 0 && p.LifeDeath == 0 {
		return "未单列"
	}
	return fnscSlots5(p.Life, p.LifeExpert, p.LifeRevengeance, p.LifeMaster, p.LifeDeath)
}

// fnscDefenseText 防御三档；三档相同只写一个数。
func fnscDefenseText(p fnscPart) string {
	if p.DefenseExpert == p.Defense && p.DefenseMaster == p.Defense {
		return fmt.Sprintf("%d", p.Defense)
	}
	return fmt.Sprintf("%d/%d/%d", p.Defense, p.DefenseExpert, p.DefenseMaster)
}

// fnscDamageText 伤害五档；该块无攻击伤害时写「无」，缺档写「—」。
func fnscDamageText(p fnscPart) string {
	if p.Damage == 0 && p.DamageExpert == 0 && p.DamageRevengeance == 0 && p.DamageMaster == 0 && p.DamageDeath == 0 {
		return "无"
	}
	return fnscSlots5(p.Damage, p.DamageExpert, p.DamageRevengeance, p.DamageMaster, p.DamageDeath)
}

// fnscSlots5 五个难度槽位拼成 a/b/c/d/e，空缺写「—」（不要用 0 冒充真实数值）。
func fnscSlots5(vals ...int) string {
	out := make([]string, len(vals))
	for i, v := range vals {
		if v == 0 {
			out[i] = "—"
		} else {
			out[i] = fmt.Sprintf("%d", v)
		}
	}
	return strings.Join(out, "/")
}

// fnscFirstDv 取字段值里第一个 {{dv|...}} 的位置数值（不足 5 位补 0）。
func fnscFirstDv(v string) [5]int {
	var zero [5]int
	m := fnscDvRe.FindStringSubmatch(v)
	if len(m) < 2 {
		return zero
	}
	return fnscDvPositions(m[1])
}

// fnscDvPositions 模拟灾厄 Wiki Template:Dv 的新实现，返回前 5 档数值：
// 位置 1=普通 2=专家 3=复仇 4=大师 5=死亡；带 = 的命名参数不占位置。
//   - 支持 boost=...：有 boost 时，缺省的专家=floor(普通*2)、大师=floor(专家*1.5)；
//     boost≠0 时缺省的复仇=floor(专家*(1+boost))、死亡=floor(专家*(1+boost*1.6))。
//   - 空位保留 0，由调用方按字段决定是否回填（life 五档都有值，damage 缺省回退大师）。
func fnscDvPositions(inner string) [5]int {
	var out [5]int
	idx := 0
	boost := 0.0
	hasBoost := false
	for _, raw := range strings.Split(inner, "|") {
		p := strings.TrimSpace(raw)
		if k, v, ok := strings.Cut(p, "="); ok {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			switch key {
			case "normal":
				out[0] = fnscFirstNum(val)
			case "expert":
				out[1] = fnscFirstNum(val)
			case "revengeance", "rev":
				out[2] = fnscFirstNum(val)
			case "master":
				out[3] = fnscFirstNum(val)
			case "death":
				out[4] = fnscFirstNum(val)
			case "boost":
				if f, err := strconv.ParseFloat(val, 64); err == nil {
					boost, hasBoost = f, true
				}
			}
			continue
		}
		if idx < 5 && p != "" {
			out[idx] = fnscFirstNum(p)
		}
		idx++
	}
	if hasBoost {
		if out[1] == 0 {
			out[1] = int(math.Floor(float64(out[0]) * 2))
		}
		if out[3] == 0 {
			out[3] = int(math.Floor(float64(out[1]) * 1.5))
		}
		if boost != 0 {
			if out[2] == 0 {
				out[2] = int(math.Floor(float64(out[1]) * (1 + boost)))
			}
			if out[4] == 0 {
				out[4] = int(math.Floor(float64(out[1]) * (1 + boost*1.6)))
			}
		}
	}
	return out
}

// fnscFirstNum 取字符串里第一个数字（去千分位逗号），取不到返回 0。
func fnscFirstNum(s string) int {
	m := fnscNumberRe.FindString(s)
	if m == "" {
		return 0
	}
	n, err := strconv.Atoi(strings.ReplaceAll(m, ",", ""))
	if err != nil {
		return 0
	}
	return n
}

// fnscFieldValue 取正则第一个捕获组（字段值）
func fnscFieldValue(re *regexp.Regexp, block string) string {
	m := re.FindStringSubmatch(block)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}
