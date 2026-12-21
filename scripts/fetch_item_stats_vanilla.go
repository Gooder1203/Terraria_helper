// fetch_item_stats_vanilla.go
// 从中文 Terraria wiki 的 Cargo Items 表抓武器数值，回填本地 items 表（source='vanilla'）。
// 补的是悬浮信息框要用的 damage/defense/rare/sell —— 这几列 fetch_items.go 当初没抓。
//
// 用法：
//   $env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//   go run ./scripts/fetch_item_stats_vanilla.go
//
// 设计要点：
//   1. 按 itemid 匹配（= items.source_id），中文站 Cargo 的 itemid 与库里一致（已验证 Terra Blade=757）
//   2. sell 是 HTML，铜币数藏在 data-sort-value="200000" 里，正则抠出来
//   3. 只 UPDATE 这 4 列（damage/defense/rare/sell），不碰其他字段——幂等可重跑
//   4. 原版 Cargo 没有 crit/knockback/use_time，这 3 列留给灾厄脚本填，这里不动
//   5. 前缀 iv 避免与其他 scripts 脚本的包级标识符重名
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
	ivAPIURL    = "https://terraria.wiki.gg/zh/api.php"
	ivUserAgent = "TerrariaHelper/0.10 (personal study project; contact: local)"
	ivLimit     = 500
	ivPauseMs   = 500
)

// ivCargoItem 一行 Cargo 结果，数值字段用 string 接（可能是空串）
type ivCargoItem struct {
	ItemID   string `json:"itemid"`
	Damage   string `json:"damage"`
	Defense  string `json:"defense"`
	Rare     string `json:"rare"`
	SellHTML string `json:"sell"`
}

type ivCargoResp struct {
	CargoQuery []struct {
		Title ivCargoItem `json:"title"`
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
		log.Fatal("连接数据库失败:", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("数据库 Ping 失败:", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	stmt, err := db.Prepare(`UPDATE items SET damage=?, defense=?, rare=?, sell=?
		WHERE source='vanilla' AND source_id=?`)
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated, skipped := 0, 0
	for offset := 0; ; offset += ivLimit {
		batch, err := ivFetchBatch(client, offset)
		if err != nil {
			log.Fatalf("offset=%d 抓取失败: %v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, it := range batch {
			if it.ItemID == "" {
				skipped++
				continue
			}
			// 四个数值全空的行没意义，跳过（避免把已有值覆盖成 0）
			if it.Damage == "" && it.Defense == "" && it.Rare == "" && it.SellHTML == "" {
				skipped++
				continue
			}
			res, err := stmt.Exec(
				ivParseInt(it.Damage), ivParseInt(it.Defense),
				ivParseInt(it.Rare), ivParseSell(it.SellHTML), it.ItemID)
			if err != nil {
				log.Printf("  [失败] itemid=%s: %v", it.ItemID, err)
				continue
			}
			n, _ := res.RowsAffected()
			if n > 0 {
				updated++
			}
		}
		fmt.Printf("  offset=%d，本批 %d 条，累计更新 %d，跳过 %d\n", offset, len(batch), updated, skipped)
		time.Sleep(time.Duration(ivPauseMs) * time.Millisecond)
	}
	fmt.Printf("完成：更新 %d 条（含值没变的行），跳过 %d 条。\n", updated, skipped)
	fmt.Println("注意：原版 Cargo 无 crit/knockback/use_time/damage_type，这些列由灾厄脚本或保持 0。")
}

func ivFetchBatch(client *http.Client, offset int) ([]ivCargoItem, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "Items")
	q.Set("fields", "Items.itemid,Items.damage,Items.defense,Items.rare,Items.sell")
	q.Set("limit", strconv.Itoa(ivLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("where", "Items.itemid > 0")
	q.Set("format", "json")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		ivAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", ivUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data ivCargoResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API 错误 %s: %s", data.Error.Code, data.Error.Info)
	}
	rows := make([]ivCargoItem, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}

// ivParseInt 把 "85" / "1,200" 之类转成 int，空串/异常返回 0
func ivParseInt(s string) int {
	s = strings.ReplaceAll(s, ",", "")
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// ivParseSell 从 HTML 里抠 data-sort-value="200000"（铜币数）
func ivParseSell(s string) int64 {
	const key = `data-sort-value="`
	i := strings.Index(s, key)
	if i < 0 {
		return 0
	}
	rest := s[i+len(key):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		return 0
	}
	n, err := strconv.ParseInt(rest[:j], 10, 64)
	if err != nil {
		return 0
	}
	return n
}
