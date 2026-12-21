// scripts/gen_synonyms.go —— 用 LLM 批量生成广传俗称（练手：亲手敲）
// 设计：canonical 从库里读真名，LLM 只产 alias，杜绝"正式名写错"的坑
// 用法：$env:TERRARIA_DSN="..."; $env:DEEPSEEK_API_KEY="..."; go run ./scripts/gen_synonyms.go
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"Terraria_helper/internal/llm"

	_ "github.com/go-sql-driver/mysql"
)

func main() {
	dsn, key := os.Getenv("TERRARIA_DSN"), os.Getenv("DEEPSEEK_API_KEY")
	if dsn == "" || key == "" {
		log.Fatal("需要 TERRARIA_DSN 和 DEEPSEEK_API_KEY")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// ① 白名单：只取 Boss + 常见武器，别全量 5634 条（token 会爆）
	rows, err := db.Query(`SELECT DISTINCT name_zh FROM npcs WHERE type='boss' AND name_zh<>''
		UNION SELECT DISTINCT name_zh FROM items WHERE name_zh LIKE '%剑%' OR name_zh LIKE '%之刃%'`)
	if err != nil {
		log.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			names = append(names, n)
		}
	}
	rows.Close()
	log.Printf("白名单 %d 个正式名", len(names))

	client := llm.New(llm.Config{
		BaseURL: "https://api.deepseek.com", APIKey: key, Model: "deepseek-v4-flash",
	})

	// ② 分批喂 LLM，每批 40 个
	for start := 0; start < len(names); start += 40 {
		end := start + 40
		if end > len(names) {
			end = len(names)
		}
		batch := names[start:end]

		prompt := "你是泰拉瑞亚中文老玩家。下面是一批游戏内正式中文名，" +
			"请为每个名字列出玩家社群广为流传的简称、俗称、旧译名（如 血肉墙→肉山、月亮领主→月总）。\n" +
			"要求：只给真实通用的叫法，不要编造；key 必须原样使用下面的正式名；" +
			"返回严格 JSON：{\"正式名\":[\"俗称1\",\"俗称2\"]}，无俗称的给空数组。\n\n" +
			strings.Join(batch, "\n")

		ans, err := client.Chat(context.Background(), []llm.Message{{Role: "user", Content: prompt}})
		if err != nil {
			log.Printf("批次 %d 失败：%v", start, err)
			continue
		}

		// ③ LLM 只产 alias；canonical 强制用白名单里的真名
		clean := strings.TrimSpace(ans)
		clean = strings.Trim(clean, "`")
		clean = strings.TrimPrefix(clean, "json")
		var m map[string][]string
		if err := json.Unmarshal([]byte(clean), &m); err != nil {
			log.Printf("批次 %d JSON 解析失败：%v", start, err)
			continue
		}
		for canonical, aliases := range m {
			for _, alias := range aliases {
				if alias == "" || alias == canonical {
					continue
				} // 跳过空和自映射
				fmt.Printf("('%s', '%s'),\n", alias, canonical)
			}
		}
	}
}
