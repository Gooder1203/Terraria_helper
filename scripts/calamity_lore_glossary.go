// calamity_lore_glossary.go
// 为“传颂之物”（灾厄模组的背景故事物品 Lore items）补充检索入口：
//   - 在 synonyms 表加入别名：传颂之物 / 传颂 / Lore 等 → 背景故事；
//   - 在 documents（source=calamity_cn）写入一条总览文档，列出全部背景故事条目。
//
// 可重复执行（幂等）。
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/calamity_lore_glossary.go
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"

	_ "github.com/go-sql-driver/mysql"
)

const (
	loreDocTitle = "传颂之物（背景故事物品）总览"
	loreDocURL   = "https://github.com/Koibumi/CalamityCN/blob/master/Localization/CalamityMod/zh-Hans/Mods.CalamityMod.Items.Lore.hjson"
)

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

	// 1) 同义别名：用户说“传颂之物/传颂/Lore”时，检索能扩展到“背景故事”
	aliases := []string{"传颂之物", "传颂", "传颂物品", "背景故事物品", "lore物品", "lore item", "lore items", "lore"}
	for _, a := range aliases {
		if _, err := db.Exec(
			"INSERT INTO synonyms(alias, canonical) VALUES(?, '背景故事') ON DUPLICATE KEY UPDATE canonical=VALUES(canonical)", a); err != nil {
			log.Fatalf("写入同义词 %q 失败: %v", a, err)
		}
	}

	// 2) 从 items 表取出全部背景故事物品（name 带 "(Lore)" 后缀），拼出总览
	rows, err := db.Query("SELECT name_zh FROM items WHERE name LIKE '%(Lore)%' ORDER BY id")
	if err != nil {
		log.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var zh string
		if err := rows.Scan(&zh); err != nil {
			log.Fatal(err)
		}
		zh = strings.TrimSpace(zh)
		zh = strings.ReplaceAll(zh, "（背景故事）", "")
		if zh != "" {
			names = append(names, zh)
		}
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
	rows.Close()
	if len(names) == 0 {
		log.Fatal("items 表里没有找到 (Lore) 物品，请先确认中文名已回填")
	}

	var b strings.Builder
	b.WriteString("“传颂之物”是灾厄模组的背景故事物品（Lore items）：每件对应一段首领、地点或事件的世界观故事，")
	b.WriteString("通常由对应首领掉落，使用后可以阅读背景故事。\n")
	fmt.Fprintf(&b, "资料库已收录全部 %d 件传颂之物：\n", len(names))
	b.WriteString("- 物品名格式为「XXX（背景故事）」，例如「荒漠灾虫（背景故事）」「神明吞噬者（背景故事）」；\n")
	b.WriteString("- 每件的背景故事正文存在文档「背景故事·XXX」中（共 54 篇），例如「背景故事·荒漠灾虫」「背景故事·神明吞噬者」。\n")
	fmt.Fprintf(&b, "全部 %d 件对应条目：%s。\n", len(names), strings.Join(names, "、"))
	b.WriteString("想读某一篇故事，直接问「XX 的背景故事是什么」「XX 的传颂之物讲了什么」即可。\n")
	content := b.String()

	// 3) 写入/更新总览文档（source=calamity_cn，和背景故事正文同来源）
	_, err = db.Exec(
		"INSERT INTO documents(title, chunk_no, content, source_url, source) VALUES(?, 0, ?, ?, 'calamity_cn') "+
			"ON DUPLICATE KEY UPDATE content=VALUES(content), source_url=VALUES(source_url)",
		loreDocTitle, content, loreDocURL)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("已写入 %d 个同义词别名；总览文档《%s》覆盖 %d 件传颂之物\n", len(aliases), loreDocTitle, len(names))
}
