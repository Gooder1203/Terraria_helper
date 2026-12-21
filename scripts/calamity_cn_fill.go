// 灾厄中文名回填：只填空，不覆盖已有中文名
// ① 工坊/项目汉化包「英文显示名 ↔ 中文名」「内部类名 ↔ 中文名」映射
// ② 原版表同名回填（原版物品与 Boss 的中文名已在 vanilla 行）
// ③ 汉化包未覆盖的历史物品/占位页/音乐盒/背景故事物品：用补充词典兜底
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/calamity_cn_fill.go
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"

	"Terraria_helper/scripts/cnlocalize"

	_ "github.com/go-sql-driver/mysql"
)

// pureChineseItemNames：官方汉化里夹带英文型号/人名/曲名的条目，统一改成纯中文，
// 保证中文回答不出现英文字母（英文原名仍保留在 name 列供英文模式/检索使用）。
var pureChineseItemNames = map[string]string{
	"A-PLS: Pulse Rifle":                    "脉冲步枪",
	"Aqua's Scepter":                        "阿库娅的权杖",
	"B-GSS: Nidhogg":                        "尼德霍格",
	"B-LSR: Countermeasure Mitt":            "反击护手",
	"Boss Rush Monolith":                    "首领连战天塔柱",
	"Celebration Mk2":                       "喜庆弹射器二型",
	"Corinth Prime":                         "至尊科林斯",
	"Little E":                              "小伊",
	"Music Box (Boss Rush - Tier 1)":        "音乐盒（首领连战第一阶段）",
	"Music Box (Boss Rush - Tier 2)":        "音乐盒（首领连战第二阶段）",
	"Music Box (Boss Rush - Tier 3)":        "音乐盒（首领连战第三阶段）",
	"Music Box (Boss Rush - Tier 4)":        "音乐盒（首领连战第四阶段）",
	"Music Box (Boss Rush - Tier 5)":        "音乐盒（首领连战第五阶段）",
	"Music Box (Devourer of Gods - Eulogy)": "音乐盒（神明吞噬者——挽歌）",
	"Nitro Express Rifle":                   "硝基猎枪",
	"P-GSS: Auger":                          "螺旋钻",
	"P-PLS: Pulse Pistol":                   "脉冲手枪",
	"P-PMA: Aqueous Hunter Drone":           "水下猎捕无人机",
	"P-TSL: Short Circuit":                  "短路枪",
	"Plague Tainted SMG":                    "玷污之疫冲锋枪",
	"R-GSS: Vulcan":                         "火神加特林",
	"R-PLS: Pulse Grenade":                  "脉冲手雷",
	"R-PMA: Holofibre Immolator":            "纤化焚毁器",
	"Romajeda Orchid":                       "罗玛杰达之兰",
	"Rubico Prime":                          "绝路至尊",
	"Soma Prime":                            "月神至尊",
	"Suspicious Looking NO U":               "可疑的“不”",
	"Tau Cannon":                            "陶粒子炮",
	"V8 Engine":                             "八缸引擎",
	"V8000 Engine":                          "八千型引擎",
	"W-LSR: Phalanx Surge":                  "锋矢之涌",
	"Warloks' Moon Fist":                    "沃洛克的月之拳",
	// 原版开发者/联动时装与道具：官方中文夹带人名/型号，统一给纯中文名
	"Red's Helmet":                        "雷德头盔",
	"Red's Breastplate":                   "雷德胸甲",
	"Red's Leggings":                      "雷德护腿",
	"Cenx's Tiara":                        "森克斯头冠",
	"Cenx's Breastplate":                  "森克斯胸甲",
	"Cenx's Leggings":                     "森克斯护腿",
	"Crowno's Mask":                       "克罗诺面具",
	"Crowno's Breastplate":                "克罗诺胸甲",
	"Crowno's Leggings":                   "克罗诺护腿",
	"Will's Helmet":                       "威尔头盔",
	"Will's Breastplate":                  "威尔胸甲",
	"Will's Leggings":                     "威尔护腿",
	"Jim's Helmet":                        "吉姆头盔",
	"Jim's Breastplate":                   "吉姆胸甲",
	"Jim's Leggings":                      "吉姆护腿",
	"Aaron's Helmet":                      "亚伦头盔",
	"Aaron's Breastplate":                 "亚伦胸甲",
	"Aaron's Leggings":                    "亚伦护腿",
	"D-Town's Helmet":                     "迪城头盔",
	"D-Town's Breastplate":                "迪城胸甲",
	"D-Town's Leggings":                   "迪城护腿",
	"Cenx's Dress":                        "森克斯礼服",
	"Cenx's Dress Pants":                  "森克斯礼裤",
	"Enchanted Sword Banner":              "附魔剑旗帜",
	"Skiphs' Blood":                       "斯基普斯之血",
	"R.E.K. 3000":                         "瑞克三千",
	"Lazure's Valkyrie Circlet":           "拉祖尔女武神头环",
	"Lazure's Valkyrie Cloak":             "拉祖尔女武神披风",
	"Red's Throw":                         "雷德抛球",
	"Arkhalis":                            "阿卡利斯剑",
	"Yoraiz0r's Uniform":                  "约雷佐尔套装",
	"Yoraiz0r's Skirt":                    "约雷佐尔短裙",
	"Yoraiz0r's Spell":                    "约雷佐尔法术",
	"Yoraiz0r's Scowl":                    "约雷佐尔怒容",
	"Yoraiz0r's Recolored Goggles":        "约雷佐尔变色护目镜",
	"Skiphs' Mask":                        "斯基普斯面具",
	"Skiphs' Skin":                        "斯基普斯外衣",
	"Skiphs' Bear Butt":                   "斯基普斯熊尾",
	"Loki's Helmet":                       "洛基头盔",
	"Loki's Breastplate":                  "洛基胸甲",
	"Loki's Greaves":                      "洛基护胫",
	"Loki's Dye":                          "洛基染料",
	"Pedguin's Hood":                      "佩德金兜帽",
	"Pedguin's Jacket":                    "佩德金夹克",
	"Pedguin's Trousers":                  "佩德金长裤",
	"0x33's Aviators":                     "零叉三三飞行员风镜",
	"Gato Egg":                            "加托蛋",
	"Arkhalis' Hood":                      "阿卡利斯兜帽",
	"Arkhalis' Bodice":                    "阿卡利斯上衣",
	"Arkhalis' Tights":                    "阿卡利斯紧身裤",
	"Leinfors' Hair Protector":            "莱恩福斯护发罩",
	"Leinfors' Excessive Style":           "莱恩福斯张扬套装",
	"Leinfors' Fancypants":                "莱恩福斯花裤",
	"Leinfors' Luxury Shampoo":            "莱恩福斯奢华洗发水",
	"Ghostar's Soul Jar":                  "戈斯塔灵魂罐",
	"Ghostar's Garb":                      "戈斯塔外衣",
	"Ghostar's Tights":                    "戈斯塔紧身裤",
	"Safeman's Sunny Day":                 "赛夫曼晴天装",
	"Safeman's Sun Dress":                 "赛夫曼太阳裙",
	"Safeman's Pink Leggings":             "赛夫曼粉红护腿",
	"FoodBarbarian's Horned Helm":         "食蛮族牛角盔",
	"FoodBarbarian's Wild Wolf Spaulders": "食蛮族狂狼肩甲",
	"FoodBarbarian's Savage Greaves":      "食蛮族野蛮护胫",
	"Grox The Great's Horned Cowl":        "格罗克斯大帝牛角兜帽",
	"Grox The Great's Chestplate":         "格罗克斯大帝胸甲",
	"Grox The Great's Greaves":            "格罗克斯大帝护胫",
	"Chippy's Couch":                      "奇皮沙发",
	"Badger's Hat":                        "巴杰帽子",
	"Lilith's Necklace":                   "莉莉丝项链",
	"Joja Cola":                           "乔佳可乐",
	"Jim's Cap":                           "吉姆帽子",
	"TNT Barrel":                          "炸药桶",
	"Spiffo Plush":                        "斯皮福毛绒玩具",
	"Dizzy's Rare Gecko Chester":          "迪兹稀有壁虎玩偶",
	"Raynebro's Hoodie":                   "雷恩布罗连帽衫",
	"Raynebro's Pants":                    "雷恩布罗长裤",
	"Raynebro's Hood":                     "雷恩布罗兜帽",
	"FPV Goggles":                         "穿越机飞行风镜",
	"Chippy's Helmet":                     "奇皮头盔",
	"Chippy's Chestplate":                 "奇皮胸甲",
	"Chippy's Greaves":                    "奇皮护胫",
	"Chippy's Headband":                   "奇皮头带",
	"Heroicis' Wings (Inactive)":          "赫罗伊西斯之翼（停用）",
}

var pureChineseNPCNames = map[string]string{
	"THE LORDE":   "洛德",
	"XB-∞ Hekate": "赫卡忒",
	// 原版 NPC 中文名夹带英文：统一成纯中文
	"Enchanted Sword": "附魔剑（敌怪）",
	"Solar Fragment":  "日耀碎片（敌怪）",
	"Eternia Crystal": "永恒水晶（敌怪）",
	"Shadow Hammer":   "暗影锤",
	"Mc MoneyPants":   "麦克钱裤",
}

func main() {
	r := cnlocalize.Load()
	fmt.Printf("汉化包来源：%s（%d 条中英对照）\n\n", r.Source, r.Entries)

	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// 原版表 name → name_zh，兜底同名原版内容
	vanillaItems := loadNameMap(db, "items")

	// ===== 物品 =====
	fmt.Println("=== items ===")
	itemRows := loadMissing(db, "items")
	itemStmt, err := db.Prepare("UPDATE items SET name_zh=? WHERE id=?")
	if err != nil {
		log.Fatal(err)
	}
	filledItems := 0
	var unresolvedItems, conflictItems []string
	for _, row := range itemRows {
		zh, found, conflict := r.LookupItem(row.name)
		if conflict {
			conflictItems = append(conflictItems, row.name)
			continue
		}
		if !found {
			zh = vanillaItems[row.name]
			found = zh != ""
		}
		if !found || zh == "" {
			unresolvedItems = append(unresolvedItems, row.name)
			continue
		}
		if _, err := itemStmt.Exec(zh, row.id); err != nil {
			log.Printf("  更新失败 %s: %v", row.name, err)
			continue
		}
		filledItems++
	}
	itemStmt.Close()
	printResult(db, "items", itemRows, filledItems, conflictItems, unresolvedItems)

	// ===== NPC =====
	fmt.Println("=== npcs ===")
	npcRows := loadMissing(db, "npcs")
	npcStmt, err := db.Prepare("UPDATE npcs SET name_zh=? WHERE id=?")
	if err != nil {
		log.Fatal(err)
	}
	filledNPCs := 0
	var unresolvedNPCs, conflictNPCs []string
	var pendingNPCs []missingRow
	for _, row := range npcRows {
		zh, found, conflict := r.LookupNPC(row.name)
		if conflict {
			conflictNPCs = append(conflictNPCs, row.name)
			continue
		}
		if !found {
			// 箱子/匣子这类与物品同名：直接借物品表中文名（如 木匣/金匣/绿洲匣）
			zh = itemZH(db, row.name)
			found = zh != "" && zh != "宝藏袋"
		}
		if !found || zh == "" {
			pendingNPCs = append(pendingNPCs, row)
			continue
		}
		if _, err := npcStmt.Exec(zh, row.id); err != nil {
			log.Printf("  更新失败 %s: %v", row.name, err)
			continue
		}
		filledNPCs++
	}
	// 第二轮：宝藏袋类（用物品表对应宝藏袋名或 Boss 中文名拼出「宝藏袋（Boss名）」）
	for _, row := range pendingNPCs {
		zh, ok := treasureName(db, r, row.name)
		if !ok || zh == "" {
			unresolvedNPCs = append(unresolvedNPCs, row.name)
			continue
		}
		if _, err := npcStmt.Exec(zh, row.id); err != nil {
			log.Printf("  更新失败 %s: %v", row.name, err)
			continue
		}
		filledNPCs++
	}
	npcStmt.Close()
	printResult(db, "npcs", npcRows, filledNPCs, conflictNPCs, unresolvedNPCs)

	// ===== 清理官方汉化里夹带的英文（仅限上面列出的已知条目） =====
	cleaned := cleanLatinNames(db, "items", pureChineseItemNames)
	cleaned += cleanLatinNames(db, "npcs", pureChineseNPCNames)
	fmt.Printf("英文残留清理：%d 条\n", cleaned)
	fmt.Println("完成。只填空，未覆盖任何已有中文名（已知英文残留条目除外）。")
}

type missingRow struct {
	id   int
	name string
}

func loadMissing(db *sql.DB, table string) []missingRow {
	rows, err := db.Query(fmt.Sprintf("SELECT id, name FROM %s WHERE source='calamity' AND (name_zh IS NULL OR name_zh='') ORDER BY id", table))
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	var out []missingRow
	for rows.Next() {
		var r missingRow
		if err := rows.Scan(&r.id, &r.name); err == nil {
			out = append(out, r)
		}
	}
	return out
}

func loadNameMap(db *sql.DB, table string) map[string]string {
	out := map[string]string{}
	rows, err := db.Query(fmt.Sprintf("SELECT name, name_zh FROM %s WHERE source='vanilla' AND name_zh IS NOT NULL AND name_zh<>''", table))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n, z string
		if rows.Scan(&n, &z) == nil {
			out[n] = z
		}
	}
	return out
}

func itemZH(db *sql.DB, name string) string {
	var zh sql.NullString
	_ = db.QueryRow("SELECT name_zh FROM items WHERE name=? AND name_zh IS NOT NULL AND name_zh<>'' ORDER BY (source='calamity') DESC LIMIT 1", name).Scan(&zh)
	if zh.Valid {
		return strings.TrimSpace(zh.String)
	}
	return ""
}

func npcZHByName(db *sql.DB, name string) string {
	var zh sql.NullString
	_ = db.QueryRow("SELECT name_zh FROM npcs WHERE name=? AND name_zh IS NOT NULL AND name_zh<>'' ORDER BY (source='vanilla') DESC LIMIT 1", name).Scan(&zh)
	if zh.Valid {
		return strings.TrimSpace(zh.String)
	}
	return ""
}

// treasureName 处理宝藏袋/宝箱类 NPC：优先取物品表同名条目的中文名，再用括号里的 Boss 名拼。
func treasureName(db *sql.DB, r *cnlocalize.Resolver, name string) (string, bool) {
	prefixes := []string{"Treasure Bag", "Treasure Cache", "Treasure Coffer", "Treasure Box"}
	for _, p := range prefixes {
		if name == p {
			return "宝藏袋", true
		}
		if !strings.HasPrefix(name, p+" (") || !strings.HasSuffix(name, ")") {
			continue
		}
		if zh := itemZH(db, name); zh != "" && zh != "宝藏袋" {
			return zh, true
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(name, p+" ("), ")")
		if zh := npcZHByName(db, inner); zh != "" {
			return "宝藏袋（" + zh + "）", true
		}
		if zh, found, conflict := r.LookupNPC(inner); found && !conflict {
			return "宝藏袋（" + zh + "）", true
		}
		switch p {
		case "Treasure Cache":
			return "宝藏秘藏（" + inner + "）", true
		case "Treasure Coffer":
			return "宝藏保险箱（" + inner + "）", true
		case "Treasure Box":
			return "宝藏盒（" + inner + "）", true
		default:
			return "宝藏袋（" + inner + "）", true
		}
	}
	return "", false
}

func printResult(db *sql.DB, table string, all []missingRow, filled int, conflicts, unresolved []string) {
	fmt.Printf("缺中文名 %d 条，本次回填 %d 条，冲突 %d 条，仍无法映射 %d 条\n",
		len(all), filled, len(conflicts), len(unresolved))
	if len(conflicts) > 0 {
		fmt.Println("冲突（多候选，未写入）：")
		for _, c := range conflicts {
			fmt.Println("  -", c)
		}
	}
	if len(unresolved) > 0 {
		fmt.Println("仍未映射：")
		for _, u := range unresolved {
			fmt.Println("  -", u)
		}
	}
	var total, zhCount int
	_ = db.QueryRow(fmt.Sprintf(
		"SELECT COUNT(*), SUM(CASE WHEN name_zh IS NOT NULL AND name_zh<>'' THEN 1 ELSE 0 END) FROM %s WHERE source='calamity'", table)).Scan(&total, &zhCount)
	pct := 0.0
	if total > 0 {
		pct = float64(zhCount) / float64(total) * 100
	}
	fmt.Printf("最终：%d/%d 有中文名 (%.1f%%)\n\n", zhCount, total, pct)
}

// cleanLatinNames 把官方汉化夹带英文的少数条目替换为纯中文；只在当前中文名含拉丁字母时更新。
func cleanLatinNames(db *sql.DB, table string, fixes map[string]string) int {
	n := 0
	for name, pure := range fixes {
		res, err := db.Exec(fmt.Sprintf(
			"UPDATE %s SET name_zh=? WHERE name=? AND name_zh REGEXP '[A-Za-z]'", table), pure, name)
		if err != nil {
			log.Printf("  清理失败 %s: %v", name, err)
			continue
		}
		affected, _ := res.RowsAffected()
		n += int(affected)
	}
	return n
}
