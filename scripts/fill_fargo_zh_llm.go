// fill_fargo_zh_llm.go —— Fargo 中文名回填第二路：DeepSeek 批量翻译剩余独有物品。
// 第一路（fill_fargo_zh_from_existing.go）已从 vanilla/calamity 同名回填 1563 条；
// 本脚本处理剩余 name_zh 为空的 Fargo 独有物品（约 906 条），带 tooltip 辅助翻译。
//
// 设计要点：
//  1. 只填空 name_zh，不覆盖已有值（幂等，可重跑）
//  2. 每批 30 个，带 tooltip 前 80 字辅助判断（区分 weapon/armor/material 等）
//  3. LLM 返回严格 JSON {英文名: 中文名}，key 必须原样，校验后只写合法条目
//  4. 翻译失败/JSON 解析失败跳过该批，不阻塞其他批次
//  5. 泰拉瑞亚专有名词用通行译名（如 Enchantment=附魔、Soul=灵魂、Mutant=变异体）
//
// 用法：$env:TERRARIA_DSN="..."; $env:DEEPSEEK_API_KEY="..."; go run ./scripts/fill_fargo_zh_llm.go
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"Terraria_helper/internal/llm"

	_ "github.com/go-sql-driver/mysql"
)

type fargoNameRow struct {
	ID    int
	Name  string
	Desc  string
}

// decodeEntities 解码名字里残留的 HTML 实体（wiki 抓取时带进来的脏字符）
func decodeEntities(s string) string {
	s = strings.ReplaceAll(s, "&#39;", "'")
	s = strings.ReplaceAll(s, "&#039;", "'")
	s = strings.ReplaceAll(s, "&apos;", "'")
	s = strings.ReplaceAll(s, "&quot;", "\"")
	s = strings.ReplaceAll(s, "&amp;", "&")
	return s
}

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

	// 只取 name_zh 为空的 Fargo 物品
	rows, err := db.Query(`SELECT id,name,LEFT(description,80) FROM items
		WHERE source='fargo' AND (name_zh='' OR name_zh IS NULL) AND name<>'' ORDER BY id`)
	if err != nil {
		log.Fatal(err)
	}
	var pending []fargoNameRow
	for rows.Next() {
		var r fargoNameRow
		if rows.Scan(&r.ID, &r.Name, &r.Desc) == nil {
			pending = append(pending, r)
		}
	}
	rows.Close()
	fmt.Printf("待翻译 Fargo 物品：%d 条\n", len(pending))
	if len(pending) == 0 {
		fmt.Println("无需翻译，退出。")
		return
	}

	client := llm.New(llm.Config{
		BaseURL: "https://api.deepseek.com", APIKey: key, Model: "deepseek-v4-flash",
	})

	const batchSize = 30
	totalOK := 0
	stmt, err := db.Prepare("UPDATE items SET name_zh=? WHERE id=? AND (name_zh='' OR name_zh IS NULL)")
	if err != nil {
		log.Fatal(err)
	}
	defer stmt.Close()

	for start := 0; start < len(pending); start += batchSize {
		end := start + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[start:end]

		// 构造输入：英文名 + 简短描述（帮 LLM 区分同名歧义）
		// 关键：name 里的 HTML 实体（&#39; 等）先解码，否则 LLM 返回的 key 用 ' 会对不上白名单
		var lines []string
		for _, r := range batch {
			name := decodeEntities(r.Name)
			line := name
			if r.Desc != "" {
				line += " | " + strings.ReplaceAll(r.Desc, "\n", " ")
			}
			lines = append(lines, line)
		}
		prompt := "你是泰拉瑞亚中文老玩家，正在翻译 Fargo's Mods（法狗）的专有物品名。" +
			"请给下面每个英文名一个准确、通顺的中文名。\n" +
			"规则：key 必须与输入的英文名完全一致（含大小写和空格）；" +
			"泰拉系列通行译名优先（Enchantment=附魔、Soul=灵魂、Force=之力、Mutant=变异体、" +
			"Accessory=饰品、Potion=药水、Summon=召唤）；不要加书名号、不要解释、不要音译生造。\n" +
			"返回严格 JSON：{\"英文名\":\"中文名\",...}，只返回 JSON。\n\n" +
			strings.Join(lines, "\n")

		ans, err := client.Chat(context.Background(), []llm.Message{{Role: "user", Content: prompt}})
		if err != nil {
			log.Printf("批次 %d-%d LLM 失败：%v，跳过", start, end, err)
			continue
		}

		clean := strings.TrimSpace(ans)
		clean = strings.Trim(clean, "`")
		clean = strings.TrimPrefix(clean, "json")
		clean = strings.TrimSpace(clean)
		var m map[string]string
		if err := json.Unmarshal([]byte(clean), &m); err != nil {
			log.Printf("批次 %d-%d JSON 解析失败：%v，跳过", start, end, err)
			continue
		}

		// 用解码后的名字建白名单（与发送给 LLM 的 key 一致），杜绝 LLM 改写 key
		batchOK := 0
		for _, r := range batch {
			name := decodeEntities(r.Name)
			zh, ok := m[name]
			if !ok || strings.TrimSpace(zh) == "" || len(zh) > 40 {
				continue
			}
			zh = strings.TrimSpace(zh)
			res, err := stmt.Exec(zh, r.ID)
			if err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					batchOK++
				}
			}
		}
		totalOK += batchOK
		fmt.Printf("批次 %d-%d：翻译 %d/%d 条（累计 %d）\n", start, end, batchOK, len(batch), totalOK)
		time.Sleep(500 * time.Millisecond) // 对 API 友好
	}

	var total, filled int
	db.QueryRow("SELECT COUNT(*) FROM items WHERE source='fargo'").Scan(&total)
	db.QueryRow("SELECT COUNT(*) FROM items WHERE source='fargo' AND name_zh<>''").Scan(&filled)
	fmt.Printf("完成：本次翻译 %d 条；Fargo 中文名覆盖率 %d/%d (%.1f%%)\n",
		totalOK, filled, total, 100*float64(filled)/float64(total))
}
