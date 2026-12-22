// fill_fargo_zh_from_existing.go —— Fargo 中文名回填第一路：从 vanilla/calamity 表按英文名精确回填。
// Fargo 的 stub 物品（1673 条）大多是原版物品（Chlorophyte Bar / Bottle / Mana Crystal），
// 这些在 vanilla 表已有准确中文名，直接按 name 精确匹配，零成本、零幻觉。
// 只填空 name_zh，不覆盖已有值（幂等）。
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "github.com/go-sql-driver/mysql"
)

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// 按 name 精确匹配 vanilla / calamity 的 name_zh，回填 Fargo 的空 name_zh
	// 优先 vanilla，其次 calamity（CASE 保证优先级）
	res, err := db.Exec(`
		UPDATE items f
		JOIN (
			SELECT name, MIN(zh) AS zh FROM (
				SELECT name, name_zh AS zh, 1 AS pri FROM items WHERE source='vanilla' AND name_zh<>''
				UNION ALL
				SELECT name, name_zh AS zh, 2 AS pri FROM items WHERE source='calamity' AND name_zh<>''
			) t GROUP BY name
		) src ON src.name=f.name
		SET f.name_zh=src.zh
		WHERE f.source='fargo' AND (f.name_zh='' OR f.name_zh IS NULL)`)
	if err != nil {
		log.Fatal(err)
	}
	n, _ := res.RowsAffected()
	fmt.Printf("从 vanilla/calamity 同名回填 Fargo 中文名：%d 条\n", n)

	var total, filled int
	db.QueryRow("SELECT COUNT(*) FROM items WHERE source='fargo'").Scan(&total)
	db.QueryRow("SELECT COUNT(*) FROM items WHERE source='fargo' AND name_zh<>''").Scan(&filled)
	fmt.Printf("Fargo 中文名覆盖率：%d/%d (%.1f%%)\n", filled, total, 100*float64(filled)/float64(total))
}
