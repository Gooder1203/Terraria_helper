// 从中文 Terraria Wiki 抓 recipes 表，写入本地 recipes 表（source = ‘vanilla’）
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_recipes.go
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

	_ "github.com/go-sql-driver/mysql" //空导入：向 database/sql 注册 mysql 驱动
)

const (
	recipesAPIURL  = "https://terraria.wiki.gg/zh/api.php"
	recipesUA      = "TerrariaHelper/0.4 (personal study project; contact: local)"
	recipesLimit   = 500
	recipesPauseMs = 500
)

type cargoRecipe struct {
	Result   string `json:"result"`
	ResultID string `json:"resultid"`
	Amount   string `json:"amount"`
	Station  string `json:"station"`
	Ings     string `json:"ings"`
	Legacy   string `json:"legacy"`
}

type recipesResp struct {
	CargoQuery []struct {
		Title cargoRecipe `json:"title"`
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
		log.Fatal("连接数据库失败：", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("Ping 失败：", err)
	}

	//① 加载 items 映射：产物/材料名 → 内部id
	rows, err := db.Query(`SELECT id,source_id,name FROM items WHERE source = 'vanilla'`)
	if err != nil {
		log.Fatal("加载 items 映射失败：", err)
	}
	defer rows.Close()
	byItemID, byName := map[string]int64{}, map[string]int64{}
	for rows.Next() {
		var id int64
		var sid, name string
		if err := rows.Scan(&id, &sid, &name); err != nil {
			log.Fatal(err)
		}
		byItemID[sid], byName[name] = id, id
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}

	// ①-b 通配名兜底：wiki 的 "Any XXX" 指到代表物品
	alias := map[string]string{
		"Any Iron Bar":       "Iron Bar",
		"Any Wood":           "Wood",
		"Any Adamantite Bar": "Adamantite Bar",
		"Any Cobalt Bar":     "Cobalt Bar",
		"Any Gold Bar":       "Gold Bar",
		"Any Stone Block":    "Stone Block",
		"Any Torch":          "Torch",
	}
	for from, to := range alias {
		if id, ok := byName[to]; ok {
			byName[from] = id
		}
	}
	fmt.Printf("通配映射完成，byName 共 %d 个键\n", len(byName))

	//幂等清理
	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE ri FROM recipe_ingredients ri
       JOIN recipes r ON r.id = ri.recipe_id WHERE r.source='vanilla'`); err != nil {
		log.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM recipes WHERE source='vanilla'`); err != nil {
		log.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}

	//3.prepare
	recipeStmt, err := db.Prepare(`INSERT INTO recipes
 				(source,result_item_id,result_count,station,version)
 				VALUES('vanilla',?,?,?,'')`)
	if err != nil {
		log.Fatal("准备 recipes INSERT 失败：", err)
	}
	defer recipeStmt.Close()
	ingStmt, err := db.Prepare(`INSERT INTO recipe_ingredients 
     								(recipe_id,item_id,count) VALUES (?,?,?)`)
	if err != nil {
		log.Fatal("准备 ingredients INSERT 失败：", err)
	}
	defer ingStmt.Close()

	client := &http.Client{Timeout: 30 * time.Second}
	inserted, skipped := 0, 0
	missing := map[string]int{}
	for offset := 0; ; offset += recipesLimit {
		batch, err := fetchRecipesBatch(client, offset)
		if err != nil {
			log.Fatalf("offset =%d 抓取失败：%v", offset, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, rec := range batch {
			if rec.Legacy != "0" {
				skipped++
				continue
			}
			resultID, ok := byItemID[rec.ResultID]
			if !ok {
				skipped++
				continue
			}
			amount, _ := strconv.Atoi(rec.Amount)
			if amount == 0 {
				amount = 1
			}
			res, err := recipeStmt.Exec(resultID, amount, rec.Station)
			if err != nil {
				log.Printf("[配方失败] %s：%v", rec.Result, err)
				continue
			}
			recipeID, _ := res.LastInsertId()
			parts := strings.Split(rec.Ings, "\u00a6")
			for i := 1; i+1 < len(parts); i += 2 {
				name := strings.TrimSpace(parts[i])
				cnt, _ := strconv.Atoi(parts[i+1])
				if cnt == 0 {
					cnt = 1
				}
				if itemID, ok := byName[name]; ok {
					ingStmt.Exec(recipeID, itemID, cnt)
				} else {
					missing[name]++
				}
			}
			inserted++
		}
		fmt.Printf("offset=%d, 本批%d条，累计插入%d，跳过%d\n",
			offset, len(batch), inserted, skipped)
		time.Sleep(time.Duration(recipesPauseMs) * time.Millisecond)
	}
	fmt.Printf("完成：插入%d 条，跳过 %d 条。\n", inserted, skipped)
	fmt.Println("===对不上的材料名===")
	for name, n := range missing {
		fmt.Printf(" %q：%d次\n", name, n)
	}
}

// fetchNPCBatch 抓一批 配方
func fetchRecipesBatch(client *http.Client, offset int) ([]cargoRecipe, error) {
	q := url.Values{}
	q.Set("action", "cargoquery")
	q.Set("tables", "Recipes")
	q.Set("fields", "Recipes.resultid,Recipes.amount,Recipes.station,Recipes.ings,Recipes.legacy,Recipes.result")
	q.Set("limit", strconv.Itoa(recipesLimit))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("format", "json")

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		recipesAPIURL+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", recipesUA)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data recipesResp
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败：%w", err)
	}
	if data.Error != nil {
		return nil, fmt.Errorf("API 错误 %s：%s", data.Error.Code, data.Error.Info)
	}
	rows := make([]cargoRecipe, 0, len(data.CargoQuery))
	for _, row := range data.CargoQuery {
		rows = append(rows, row.Title)
	}
	return rows, nil
}
