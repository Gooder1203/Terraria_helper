// export_sqlite.go —— 从 MySQL 导出 8 张知识库表 + meta 版本表到 SQLite 文件（打包发布用）。
// 产出的 db 文件随后由 dbbootstrap.go 内嵌进 exe，首次运行解压到 %APPDATA%。
// 用户数据（player_profile / missed_queries）不随包分发，运行时存在独立 user.db。
//
// 用法：
//   $env:TERRARIA_DSN="..."; go run ./scripts/export_sqlite.go
//   go run ./scripts/export_sqlite.go data/terraria.db   # 指定输出路径
//   $env:DATA_VERSION="2026-12-22"; go run ./scripts/export_sqlite.go   # 指定数据版本（默认当天日期）
//
// 设计要点：
//  1. SQLite DDL 内置在代码里（不依赖 MySQL 的 SHOW CREATE TABLE），去掉注释/字符集/全文索引
//  2. 按列名导出：SELECT <columns> FROM <table>，INSERT INTO <table>(<columns>) VALUES(...)
//  3. 保留自增 id（关系表外键依赖），SQLite 的 INTEGER PRIMARY KEY 会保持插入的 id
//  4. 事务 + 批量提交，MySQL 侧只读
//  5. 用 sql.NullString 扫描再写 string，避免现代 SQLite 驱动把 MySQL []byte 存成 BLOB
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "modernc.org/sqlite"
)

// 表定义：表名 → 列定义（SQLite DDL 片段）+ 列名清单
type tableDef struct {
	DDL     string
	Columns []string
}

var tables = []struct {
	Name string
	Def  tableDef
}{
	{"items", tableDef{
		DDL: `id INTEGER PRIMARY KEY, source TEXT NOT NULL, source_id TEXT, name TEXT NOT NULL,
			name_zh TEXT, type TEXT, stage TEXT, description TEXT, image_url TEXT, source_url TEXT,
			damage INTEGER DEFAULT 0, defense INTEGER DEFAULT 0, rare INTEGER DEFAULT 0, sell INTEGER DEFAULT 0,
			crit INTEGER DEFAULT 0, knockback INTEGER DEFAULT 0, use_time INTEGER DEFAULT 0, damage_type TEXT DEFAULT ''`,
		Columns: []string{"id", "source", "source_id", "name", "name_zh", "type", "stage", "description", "image_url", "source_url", "damage", "defense", "rare", "sell", "crit", "knockback", "use_time", "damage_type"},
	}},
	{"npcs", tableDef{
		DDL: `id INTEGER PRIMARY KEY, source TEXT NOT NULL, source_id TEXT, name TEXT NOT NULL, name_zh TEXT,
			type TEXT, environment TEXT, spawn_note TEXT, stage TEXT, source_url TEXT, image_url TEXT DEFAULT '',
			life INTEGER DEFAULT 0, defense INTEGER DEFAULT 0, damage INTEGER DEFAULT 0,
			life_expert INTEGER DEFAULT 0, life_master INTEGER DEFAULT 0, defense_expert INTEGER DEFAULT 0,
			defense_master INTEGER DEFAULT 0, damage_expert INTEGER DEFAULT 0, damage_master INTEGER DEFAULT 0,
			life_revengeance INTEGER DEFAULT 0, damage_revengeance INTEGER DEFAULT 0,
			life_death INTEGER DEFAULT 0, damage_death INTEGER DEFAULT 0, stats_note TEXT,
			life_legendary INTEGER DEFAULT 0, damage_legendary INTEGER DEFAULT 0, damage_contact_legendary INTEGER DEFAULT 0`,
		Columns: []string{"id", "source", "source_id", "name", "name_zh", "type", "environment", "spawn_note", "stage", "source_url", "image_url", "life", "defense", "damage", "life_expert", "life_master", "defense_expert", "defense_master", "damage_expert", "damage_master", "life_revengeance", "damage_revengeance", "life_death", "damage_death", "stats_note", "life_legendary", "damage_legendary", "damage_contact_legendary"},
	}},
	{"recipes", tableDef{
		DDL: `id INTEGER PRIMARY KEY, source TEXT NOT NULL, result_item_id INTEGER NOT NULL, result_count INTEGER DEFAULT 1,
			station TEXT, version TEXT`,
		Columns: []string{"id", "source", "result_item_id", "result_count", "station", "version"},
	}},
	{"recipe_ingredients", tableDef{
		DDL: `recipe_id INTEGER NOT NULL, item_id INTEGER NOT NULL, count INTEGER DEFAULT 1, PRIMARY KEY(recipe_id,item_id)`,
		Columns: []string{"recipe_id", "item_id", "count"},
	}},
	{"drops", tableDef{
		DDL: `id INTEGER PRIMARY KEY, source TEXT NOT NULL, npc_id INTEGER NOT NULL, item_id INTEGER NOT NULL,
			quantity_min INTEGER, quantity_max INTEGER, rate_text TEXT, normal INTEGER DEFAULT 0,
			expert INTEGER DEFAULT 0, master INTEGER DEFAULT 0`,
		Columns: []string{"id", "source", "npc_id", "item_id", "quantity_min", "quantity_max", "rate_text", "normal", "expert", "master"},
	}},
	{"documents", tableDef{
		DDL: `id INTEGER PRIMARY KEY, title TEXT NOT NULL, chunk_no INTEGER DEFAULT 0, content TEXT NOT NULL,
			source_url TEXT DEFAULT '', source TEXT DEFAULT 'vanilla', UNIQUE(source,title,chunk_no)`,
		Columns: []string{"id", "title", "chunk_no", "content", "source_url", "source"},
	}},
	{"synonyms", tableDef{
		DDL: `id INTEGER PRIMARY KEY, alias TEXT NOT NULL, canonical TEXT NOT NULL, UNIQUE(alias,canonical)`,
		Columns: []string{"id", "alias", "canonical"},
	}},
	{"tips", tableDef{
		DDL: `id INTEGER PRIMARY KEY, text TEXT NOT NULL`,
		Columns: []string{"id", "text"},
	}},
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("TERRARIA_DSN 未设置")
	}
	out := "data/terraria.db"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	os.MkdirAll(strings.TrimSuffix(out, "/terraria.db"), 0755)
	os.Remove(out) // 重新导出，清空旧文件

	src, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer src.Close()
	dst, err := sql.Open("sqlite", out)
	if err != nil {
		log.Fatal(err)
	}
	defer dst.Close()

	// SQLite 性能 PRAGMA
	dst.Exec("PRAGMA journal_mode=OFF")
	dst.Exec("PRAGMA synchronous=OFF")

	for _, t := range tables {
		// 建表
		if _, err := dst.Exec("CREATE TABLE " + t.Name + " (" + t.Def.DDL + ")"); err != nil {
			log.Fatalf("建表 %s 失败：%v", t.Name, err)
		}
		// 读 MySQL
		cols := strings.Join(t.Def.Columns, ",")
		rows, err := src.Query("SELECT " + cols + " FROM " + t.Name)
		if err != nil {
			log.Fatalf("读 MySQL %s 失败：%v", t.Name, err)
		}
		// 写 SQLite（事务）
		tx, err := dst.Begin()
		if err != nil {
			log.Fatal(err)
		}
		qMarks := make([]string, len(t.Def.Columns))
		for i := range qMarks {
			qMarks[i] = "?"
		}
		stmt, err := tx.Prepare("INSERT INTO " + t.Name + "(" + cols + ") VALUES(" + strings.Join(qMarks, ",") + ")")
		if err != nil {
			log.Fatalf("准备 %s INSERT 失败：%v", t.Name, err)
		}
		// 关键：必须用 sql.NullString 扫描再转成 string 写入。
		// 若直接扫到 interface{}，MySQL 驱动给 []byte，modernc sqlite 会存成 BLOB，
		// 导致 WHERE source='fargo' / LIKE 全部失效（typeof(source)='blob'）。
		raw := make([]sql.NullString, len(t.Def.Columns))
		ptrs := make([]interface{}, len(t.Def.Columns))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		vals := make([]interface{}, len(t.Def.Columns))
		n := 0
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				log.Fatalf("扫描 %s 失败：%v", t.Name, err)
			}
			for i := range raw {
				if raw[i].Valid {
					vals[i] = raw[i].String // SQLite INTEGER 列有 affinity，数字字符串会自动转整数
				} else {
					vals[i] = nil
				}
			}
			if _, err := stmt.Exec(vals...); err != nil {
				log.Fatalf("写入 %s 失败：%v", t.Name, err)
			}
			n++
		}
		stmt.Close()
		rows.Close()
		tx.Commit()
		fmt.Printf("  %s: %d 行\n", t.Name, n)
	}

	// 版本元数据表：供自动更新检查对比本地数据版本（MySQL 侧无此表，仅写入 SQLite）
	if _, err := dst.Exec("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
		log.Fatalf("建表 meta 失败：%v", err)
	}
	meta := exportMeta()
	for k, v := range meta {
		if _, err := dst.Exec("INSERT INTO meta(key,value) VALUES(?,?)", k, v); err != nil {
			log.Fatalf("写入 meta %s 失败：%v", k, err)
		}
	}
	fmt.Printf("导出完成：%s（数据版本 %s）\n", out, meta["data_version"])
}

// exportMeta 生成本次导出的版本信息。
// DATA_VERSION 建议用 YYYY-MM-DD（字典序即时间序，便于比较）；未指定时取导出当天日期。
func exportMeta() map[string]string {
	dataVersion := strings.TrimSpace(os.Getenv("DATA_VERSION"))
	if dataVersion == "" {
		dataVersion = time.Now().Format("2006-01-02")
	}
	appVersion := strings.TrimSpace(os.Getenv("APP_VERSION"))
	if appVersion == "" {
		appVersion = "0.2.0" // 与 build/windows/info.json 的 product_version 保持一致
	}
	return map[string]string{
		"data_version": dataVersion,
		"app_version":  appVersion,
		"build_date":   time.Now().Format("2006-01-02 15:04:05"),
	}
}
