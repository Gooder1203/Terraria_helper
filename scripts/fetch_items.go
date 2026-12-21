//从中文Terraria Wiki 的Cargo API 抓 Items 表，写入本地 items 表（source=‘vanilla’）
//用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_items.go

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	itemsAPIURL    = "https://terraria.wiki.gg/zh/api.php"
	itemsUserAgent = "TerrariaHelper/0.2(personal study project;contact:local)"
	limit          = 500 //Cargo API 单次上限
	pauseMs        = 500 //每批次之间休眠毫秒，对公共 wiki 友好
)

// 一行 Cargo 结果。注意 itemid/hardmode 可能是空字符串，用 string 接，自己转
type cargoItem struct {
	ItemID    string `json:"itemid"`
	Name      string `json:"name"`
	NameZH    string `json:"_pageName"`
	ImageFile string `json:"imagefile"`
	Hardmode  string `json:"hardmode"`
	Type      string `json:"type"` //^ 分隔的列表
	Tooltip   string `json:"tooltip"`
}

type cargoResp struct {
	CargoQuery []struct {
		Title cargoItem `json:"title"`
	} `json:"cargoquery"`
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
		log.Fatal("数据库连接失败：", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("Ping 失败：", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	stmt, err := db.Prepare(`INSERT INTO items 
    	(source,source_id, name, name_zh, type, stage, description, image_url, source_url)
  		VALUES ('vanilla',?,?,?,?,?,?,?,?)
  		ON DUPLICATE KEY UPDATE name_zh = VALUES(name_zh),
  		                                      type = VALUES(type),
  		stage = VALUES(stage),description = VALUES(description),
		image_url = VALUES(image_url)`)
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	inserted, skipped := 0, 0
	for offset := 0; ; offset += limit {
		batch, err := fetchItemsBatch(client, offset)
		if err != nil {
			log.Fatalf("offset=%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break //没有更多数据了
		}
		for _, it := range batch {
			if it.ItemID == "" {
				skipped++ //没 itemid 的跳过（如套装页面）
				continue
			}
			if _, err := stmt.Exec(
				it.ItemID, it.Name, it.NameZH, it.Type,
				stageFromHardmode(it.Hardmode), cleanTooltip(it.Tooltip),
				imageURL(it.ImageFile), sourceURL(it.Name),
			); err != nil {
				log.Printf(" [失败] %s: %v", it.Name, err)
				continue
			}
			inserted++
		}
		fmt.Printf("  offset=%d，本批 %d 条，累计插入 %d，跳过 %d\n",
			offset, len(batch), inserted, skipped)
		time.Sleep(time.Duration(pauseMs) * time.Millisecond)
	}
	fmt.Printf("完成：插入 %d 条，跳过 %d 条。\n", inserted, skipped)
}

// fetchBatch 抓一批 （offset 起始，最多 limit 条）
func fetchItemsBatch(client *http.Client, offset int) ([]cargoItem, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "Items")
	q.Set("fields", "Items.itemid,Items.name,Items._pageName,Items.imagefile,Items.hardmode,Items.type,Items.tooltip")
	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")
	q.Set("where", "Items.itemid > 0")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		itemsAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", itemsUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data cargoResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析JSON失败：%w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API错误 %s:%s", data.Error.Code, data.Error.Info)
	}
	rows := make([]cargoItem, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}

func imageURL(file string) string {
	if file == "" {
		return ""
	}
	return "https://terraria.wiki.gg/images/" + strings.ReplaceAll(file, " ", "_")
}

func sourceURL(name string) string {
	return "https://terraria.wiki.gg/wiki/" + strings.ReplaceAll(name, " ", "_")
}

func cleanTooltip(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

func stageFromHardmode(h string) string {
	if h == "1" {
		return "hardmode"
	}
	return "pre-hardmode"
}
