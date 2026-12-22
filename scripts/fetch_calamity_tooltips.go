// fetch_calamity_tooltips.go
// 给灾厄物品补中文 description：从本地汉化包 CalamityCN/Localization 读物品的 Tooltip，
// 按规范化物品名匹配库里的灾厄物品，回填 description（只填空的，幂等可重跑）。
//
// 背景：fetch_calamity.go 走 Cargo 表，灾厄物品没有 description 字段当初一律填空；
// wiki 英文 tooltip 虽可抓，但项目要求中文数据，因此改用官方汉化包的中文 Tooltip，质量更高且不用联网。
//
// 用法：
//
//	$env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/fetch_calamity_tooltips.go
//
// 设计要点：
//  1. 扫 CalamityCN/Localization/CalamityMod/zh-Hans 下 Mods.CalamityMod.Items*.hjson，
//     用 hjson 解析，取每个物品条目的 Tooltip（中文）。
//  2. 用 cnlocalize.Normalize 把「库里英文 name / 汉化包内部名」都归一化后匹配
//     （去标点空格、转小写），例如 "Insidious Impaler" ↔ "InsidiousImpaler"。
//  3. 中文 tooltip 可能带换行，合并成一行；去 {{模板}} 残留、html 标签，限长 400 字。
//  4. 只 UPDATE description=” 的灾厄物品，不动已有简介；幂等可重跑。
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "github.com/go-sql-driver/mysql"
	"github.com/hjson/hjson-go/v4"

	"Terraria_helper/scripts/cnlocalize"
)

const (
	localizationRoot = "CalamityCN/Localization/CalamityMod/zh-Hans"
	maxLen           = 400
)

var (
	templateRe  = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	htmlRe      = regexp.MustCompile(`<[^>]*>`)
	entityRe    = regexp.MustCompile(`&#\d+;|&[a-z]+;`)
	spaceRe     = regexp.MustCompile(`\s+`)
	localizeRe  = regexp.MustCompile(`\{\$([^{}]*)\}`) // {$CommonItemTooltip.XXX} 原版本地化键
	colorTagRe  = regexp.MustCompile(`\[c\/[0-9a-fA-F]{6,8}:([^\]]*)\]`)
	itemIconRe  = regexp.MustCompile(`\[i:[^\]]*\]`) // [i:ItemName] 图标引用
	singleTagRe = regexp.MustCompile(`\[[A-Z]\]`)    // [S] 等单字母标记
)

// 原版通用提示键的中文对照（汉化包直接内嵌了 {$...} 键，未展开）。
var localizeKeyZh = map[string]string{
	"CommonItemTooltip.RightClickToOpen": "右键打开",
	"CommonItemTooltip.SpecialCrafting":  "特殊制作站",
	"CommonItemTooltip.MajorStats":       "大幅提升属性",
	"CommonItemTooltip.MediumStats":      "中等提升属性",
	"CommonItemTooltip.MinorStats":       "小幅提升属性",
	"CommonItemTooltip.MinuteDuration":   "分钟",
	"CommonItemTooltip.PressDownToHover": "按住下键悬停",
	"ItemTooltip.ManaCrystal":            "增加魔力上限",
	"NPCName.None":                       "无",
}

func main() {
	if _, err := os.Stat(localizationRoot); err != nil {
		log.Fatalf("找不到汉化包目录 %s：%v", localizationRoot, err)
	}

	// 1. 读汉化包，建 norm(内部名) → 中文 tooltip
	tooltipByKey := loadTooltips()
	fmt.Printf("汉化包载入中文 tooltip %d 条\n", len(tooltipByKey))
	if len(tooltipByKey) == 0 {
		log.Fatal("汉化包没有解析到任何 tooltip，检查目录结构")
	}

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

	// 2. 读所有空简介的灾厄物品，用英文名匹配汉化 tooltip
	rows, err := db.Query("SELECT id, name FROM items WHERE source='calamity' AND COALESCE(description,'')='' ORDER BY id")
	if err != nil {
		log.Fatal("读取物品失败：", err)
	}
	type pendingItem struct {
		name    string
		tooltip string
	}
	var pending []pendingItem
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			continue
		}
		tip := tooltipByKey[cnlocalize.Normalize(name)]
		if tip == "" {
			continue
		}
		pending = append(pending, pendingItem{name: name, tooltip: tip})
	}
	rows.Close()
	fmt.Printf("待补（匹配到中文 tooltip）%d 条\n", len(pending))

	// 3. 逐条回填（用 name 精确匹配，只填空的）
	stmt, err := db.Prepare("UPDATE items SET description=? WHERE source='calamity' AND name=? AND description=''")
	if err != nil {
		log.Fatal("准备 UPDATE 失败：", err)
	}
	defer stmt.Close()

	updated := 0
	for _, e := range pending {
		res, err := stmt.Exec(e.tooltip, e.name)
		if err != nil {
			fmt.Printf("  UPDATE 失败 %s：%v\n", e.name, err)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated++
		}
	}
	fmt.Printf("完成：补入中文简介 %d 条\n", updated)
}

// loadTooltips 扫汉化包 Items*.hjson，返回 norm(内部名) → 清洗后的中文 tooltip。
func loadTooltips() map[string]string {
	out := map[string]string{}
	filepath.Walk(localizationRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".hjson") {
			return nil
		}
		if !strings.HasPrefix(filepath.Base(path), "Mods.CalamityMod.Items") {
			return nil // 只处理物品文件
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var root map[string]interface{}
		if err := hjson.Unmarshal(content, &root); err != nil {
			return nil
		}
		var walk func(map[string]interface{})
		walk = func(node map[string]interface{}) {
			for k, v := range node {
				if sub, ok := v.(map[string]interface{}); ok {
					if tip, ok := sub["Tooltip"].(string); ok {
						clean := cleanTooltip(tip)
						if clean != "" {
							out[cnlocalize.Normalize(k)] = clean
						}
					}
					walk(sub)
				}
			}
		}
		walk(root)
		return nil
	})
	return out
}

// cleanTooltip 清洗中文 tooltip：换行合并、去模板/标签、限长。
func cleanTooltip(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	for i := 0; i < 3; i++ {
		next := templateRe.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = next
	}
	s = htmlRe.ReplaceAllString(s, "")
	s = entityRe.ReplaceAllString(s, "")
	// 原版本地化键 {$Key} → 中文对照，查不到就去掉占位符本身
	s = localizeRe.ReplaceAllStringFunc(s, func(m string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(m, "{$"), "}")
		if zh, ok := localizeKeyZh[key]; ok {
			return zh
		}
		return ""
	})
	// [c/hex:文字] → 文字；[i:xxx] / [S] 等标记去掉
	s = colorTagRe.ReplaceAllString(s, "$1")
	s = itemIconRe.ReplaceAllString(s, "")
	s = singleTagRe.ReplaceAllString(s, "")
	s = spaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if len([]rune(s)) > maxLen {
		s = string([]rune(s)[:maxLen])
	}
	return s
}
