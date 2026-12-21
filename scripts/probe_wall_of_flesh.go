// 只读排查：捞出 documents 表里「血肉墙 / Wall of Flesh」相关的攻略原文
// 目的：确认 LLM 回答里那段矛盾的「召唤方向」描述，究竟来自原文还是它自己转述错了
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/probe_wall_of_flesh.go
// 只做 SELECT，不修改任何数据
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "github.com/go-sql-driver/mysql"
)

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("请先设置环境变量 TERRARIA_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	// 标题命中排前面，正文命中的排后面；LIMIT 控制输出量
	rows, err := db.QueryContext(ctx,
		"SELECT title, chunk_no, content, source, source_url FROM documents "+
			"WHERE title LIKE ? OR content LIKE ? OR title LIKE ? OR content LIKE ? "+
			"ORDER BY (title LIKE ?) DESC, source, title, chunk_no LIMIT 30",
		"%血肉墙%", "%血肉墙%", "%Wall of Flesh%", "%Wall of Flesh%", "%血肉墙%")
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var title, content, source, sourceURL string
		var chunkNo int
		if err := rows.Scan(&title, &chunkNo, &content, &source, &sourceURL); err != nil {
			log.Fatal(err)
		}
		count++
		fmt.Printf("\n===== [%s] %s (chunk %d) =====\n", source, title, chunkNo)
		fmt.Println(content)
		fmt.Println("来源:", sourceURL)
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("\n共 %d 条匹配文档块\n", count)
}
