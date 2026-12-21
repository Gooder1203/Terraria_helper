// calamity_doc_titles.go
// 把资料库里的英文标题整理成纯中文标题：
//   - calamity_phases：Boss阶段机制：英文页名 → 首领阶段机制：中文 Boss 名
//   - calamity_cn：Boss召唤/Boss台词 → 首领召唤/首领台词，并把能匹配上的内部英文类名换成中文 Boss 名
//   - calamity_guides：Guide:X strategies → 攻略：中文 Boss 名打法，常见非 Boss 指南按对照表翻译
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/calamity_doc_titles.go
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"

	_ "github.com/go-sql-driver/mysql"
)

const docTitlePhasesPrefix = "首领阶段机制："

var guideTitleManual = map[string]string{
	"Guide:Assembling the Codebreaker":       "攻略：组装破译器",
	"Guide:Class setups":                     "攻略：职业配装",
	"Guide:Class setups/Hardmode":            "攻略：职业配装/困难模式",
	"Guide:Class setups/Hardmode/data":       "攻略：职业配装/困难模式/数据",
	"Guide:Class setups/Post-Moon Lord":      "攻略：职业配装/月球领主后",
	"Guide:Class setups/Post-Moon Lord/data": "攻略：职业配装/月球领主后/数据",
	"Guide:Class setups/Pre-Hardmode":        "攻略：职业配装/困难模式前",
	"Guide:Class setups/Pre-Hardmode/data":   "攻略：职业配装/困难模式前/数据",
	"Guide:Mod progression":                  "攻略：模组推进路线",
	"Guide:Skipping Wall of Flesh":           "攻略：跳过血肉墙",
	"Guide:Slime God strategies":             "攻略：史莱姆之神打法（另一篇）",
	"Guide:The Twins strategies":             "攻略：双子魔眼打法",
}

func docNorm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "'", "")
	return s
}

func docHasLatin(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// 中文 Boss 名索引：英文页名 / source_id / 去空格小写 都能查到中文名
	npcZH := map[string]string{}
	rows, err := db.Query("SELECT name, COALESCE(name_zh,''), COALESCE(source_id,'') FROM npcs")
	if err != nil {
		log.Fatal(err)
	}
	for rows.Next() {
		var name, zh, sourceID string
		if err := rows.Scan(&name, &zh, &sourceID); err != nil {
			log.Fatal(err)
		}
		zh = strings.TrimSpace(zh)
		if zh == "" {
			continue
		}
		if k := docNorm(name); k != "" {
			npcZH[k] = zh
		}
		if k := docNorm(sourceID); k != "" {
			npcZH[k] = zh
		}
	}
	rows.Close()

	docs, err := db.Query("SELECT id, title, source FROM documents WHERE source IN ('calamity_phases','calamity_cn','calamity_guides') ORDER BY id")
	if err != nil {
		log.Fatal(err)
	}
	type docRow struct {
		id     int
		title  string
		source string
	}
	var list []docRow
	for docs.Next() {
		var d docRow
		if err := docs.Scan(&d.id, &d.title, &d.source); err != nil {
			log.Fatal(err)
		}
		list = append(list, d)
	}
	docs.Close()

	upd, err := db.Prepare("UPDATE documents SET title=? WHERE id=?")
	if err != nil {
		log.Fatal(err)
	}
	defer upd.Close()

	changed, unchanged, skipped := 0, 0, 0
	for _, d := range list {
		newTitle := d.title
		switch d.source {
		case "calamity_phases":
			suffix := d.title
			for _, p := range []string{"Boss阶段机制：", docTitlePhasesPrefix} {
				suffix = strings.TrimPrefix(suffix, p)
			}
			if i := strings.IndexAny(suffix, "（("); i > 0 {
				suffix = strings.TrimSpace(suffix[:i])
			}
			if zh, ok := npcZH[docNorm(suffix)]; ok {
				newTitle = docTitlePhasesPrefix + zh
			} else if !docHasLatin(suffix) && suffix != "" {
				newTitle = docTitlePhasesPrefix + suffix
			} else {
				newTitle = docTitlePhasesPrefix + "未命名首领"
			}

		case "calamity_cn":
			t := d.title
			t = strings.Replace(t, "Boss", "首领", 1)
			if i := strings.Index(t, "·"); i >= 0 {
				prefix, suffix := t[:i], t[i+len("·"):]
				if docHasLatin(suffix) {
					if zh, ok := npcZH[docNorm(suffix)]; ok {
						t = prefix + "·" + zh
					} else {
						t = fmt.Sprintf("%s·资料%d", prefix, d.id)
					}
				}
			}
			newTitle = t

		case "calamity_guides":
			if zh, ok := guideTitleManual[d.title]; ok {
				newTitle = zh
			} else if strings.HasPrefix(d.title, "Guide:") && strings.HasSuffix(d.title, " strategies") {
				inner := strings.TrimSuffix(strings.TrimPrefix(d.title, "Guide:"), " strategies")
				if zh, ok := npcZH[docNorm(inner)]; ok {
					newTitle = "攻略：" + zh + "打法"
				}
			}
		}

		if newTitle == d.title {
			unchanged++
			if docHasLatin(newTitle) && d.source != "calamity_guides" {
				skipped++
				fmt.Printf("  [未映射] %s: %s\n", d.source, d.title)
			}
			continue
		}
		if _, err := upd.Exec(newTitle, d.id); err != nil {
			log.Printf("  更新失败 id=%d %s → %s: %v", d.id, d.title, newTitle, err)
			continue
		}
		changed++
	}
	fmt.Printf("文档标题中文化：更新 %d 条，未变 %d 条（其中未映射 %d 条）\n", changed, unchanged, skipped)

	// 统计：各来源仍含英文的标题数
	for _, src := range []string{"calamity_phases", "calamity_cn", "calamity_guides"} {
		var total, latin int
		_ = db.QueryRow("SELECT COUNT(DISTINCT title), SUM(title REGEXP '[A-Za-z]') FROM documents WHERE source=?", src).Scan(&total, &latin)
		fmt.Printf("  %s: 标题 %d 个，仍含英文 %d\n", src, total, latin)
	}
}
