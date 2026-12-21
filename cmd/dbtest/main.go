// dbtest 是阶段 1 的临时验证程序。
// 作用：灌入测试数据 → 用 MySQLRepository 跑通三条查询链路，验证 Go 代码能正确查数据库。
// 用法：设置环境变量 TERRARIA_DSN 后，运行 go run ./cmd/dbtest
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	"Terraria_helper/internal/kb"
	_ "github.com/go-sql-driver/mysql"
)

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("请先设置环境变量 TERRARIA_DSN")
	}

	ctx := context.Background()

	// ---------- 第一步：灌入测试数据 ----------
	// 这里单独开一个 sql.DB 灌数据，因为灌数据不属于 Repository 的职责。
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal("打开连接失败:", err)
	}
	defer db.Close()

	// 先清空，保证程序可以重复运行
	for _, table := range []string{"drops", "recipe_ingredients", "recipes", "npcs", "items"} {
		if _, err := db.ExecContext(ctx, "TRUNCATE TABLE "+table); err != nil {
			log.Fatalf("清空 %s 失败: %v", table, err)
		}
	}

	// 实体表：物品
	_, err = db.ExecContext(ctx, `INSERT INTO items
		(id,source,source_id,name,name_zh,type,stage,description,image_url,source_url) VALUES
		(1,'vanilla','Copper Shortsword','Copper Shortsword','铜短剑','武器','pre-hardmode','游戏初始武器，攻击 7','','https://terraria.wiki.gg/wiki/Copper_Shortsword'),
		(2,'vanilla','Copper Bar','Copper Bar','铜锭','材料','pre-hardmode','由铜矿熔炼而成','','https://terraria.wiki.gg/wiki/Copper_Bar'),
		(3,'vanilla','Copper Ore','Copper Ore','铜矿','材料','pre-hardmode','地表与地下常见的矿石','','https://terraria.wiki.gg/wiki/Copper_Ore'),
		(4,'vanilla','Wooden Handle','Wooden Handle','木柄','材料','pre-hardmode','由木材制作，武器配件','','https://terraria.wiki.gg/wiki/Wooden_Handle'),
		(5,'vanilla','Gel','Gel','凝胶','材料','pre-hardmode','史莱姆掉落，可制作火把','','https://terraria.wiki.gg/wiki/Gel'),
		(6,'vanilla','Suspicious Looking Eye','Suspicious Looking Eye','可疑眼球','召唤物','pre-hardmode','夜晚使用可召唤克苏鲁之眼','','https://terraria.wiki.gg/wiki/Suspicious_Looking_Eye')`)
	if err != nil {
		log.Fatal("灌入 items 失败:", err)
	}

	// 实体表：NPC
	_, err = db.ExecContext(ctx, `INSERT INTO npcs
		(id,source,source_id,name,name_zh,type,environment,spawn_note,stage,source_url) VALUES
		(1,'vanilla','1','Green Slime','绿史莱姆','enemy','Forest','白天在森林地表自然生成','pre-hardmode','https://terraria.wiki.gg/wiki/Green_Slime'),
		(2,'vanilla','8','Eye of Cthulhu','克苏鲁之眼','boss','Surface+Night','夜晚使用可疑眼球召唤；满足条件时概率自然出现','pre-hardmode','https://terraria.wiki.gg/wiki/Eye_of_Cthulhu')`)
	if err != nil {
		log.Fatal("灌入 npcs 失败:", err)
	}

	// 关系表：配方与材料
	_, err = db.ExecContext(ctx, `INSERT INTO recipes
		(id,source,result_item_id,result_count,station,version) VALUES
		(1,'vanilla',1,1,'铁砧','1.4.4'),
		(2,'vanilla',2,1,'熔炉','1.4.4')`)
	if err != nil {
		log.Fatal("灌入 recipes 失败:", err)
	}

	_, err = db.ExecContext(ctx, `INSERT INTO recipe_ingredients
		(recipe_id,item_id,count) VALUES (1,2,6),(1,4,1),(2,3,3)`)
	if err != nil {
		log.Fatal("灌入 recipe_ingredients 失败:", err)
	}

	// 关系表：掉落
	_, err = db.ExecContext(ctx, `INSERT INTO drops
		(id,source,npc_id,item_id,quantity_min,quantity_max,rate_text,normal,expert,master) VALUES
		(1,'vanilla',1,5,1,2,'100%',1,1,1),
		(2,'vanilla',2,6,1,1,'100%',1,1,1)`)
	if err != nil {
		log.Fatal("灌入 drops 失败:", err)
	}
	fmt.Println("✓ 测试数据已灌入（6 物品 / 2 NPC / 2 配方 / 2 掉落）\n")

	// ---------- 第二步：用 Repository 跑三条链路 ----------
	repo, err := kb.NewMySQLRepository(dsn)
	if err != nil {
		log.Fatal("创建 Repository 失败:", err)
	}
	defer repo.Close()
	fmt.Println("✓ 数据库连接成功\n")

	// 链路 1：铜短剑怎么获得 = 合成路径 + 掉落路径
	fmt.Println("【链路 1】铜短剑怎么获得？")
	rcs, err := repo.RecipesProducing(ctx, 1)
	if err != nil {
		log.Fatal("查合成路径失败:", err)
	}
	if len(rcs) == 0 {
		fmt.Println("  合成路径：无")
	}
	for _, rc := range rcs {
		fmt.Printf("  合成路径：%s，产出 %d 个，需要材料：", rc.Station, rc.ResultCount)
		for i, ing := range rc.Ingredients {
			if i > 0 {
				fmt.Print(" + ")
			}
			fmt.Printf("物品#%d ×%d", ing.ItemID, ing.Count)
		}
		fmt.Println()
	}
	drops, err := repo.DropsForItem(ctx, 1)
	if err != nil {
		log.Fatal("查掉落路径失败:", err)
	}
	fmt.Printf("  掉落路径：%d 条记录（预期 0，铜短剑只能合成）\n\n", len(drops))

	// 链路 2：铜锭能合成什么
	fmt.Println("【链路 2】铜锭能合成什么？")
	rcs, err = repo.RecipesUsing(ctx, 2)
	if err != nil {
		log.Fatal("查反向配方失败:", err)
	}
	for _, rc := range rcs {
		fmt.Printf("  可合成：产物物品#%d ×%d，制作站 %s\n", rc.ResultItemID, rc.ResultCount, rc.Station)
	}
	fmt.Println()

	// 链路 3：绿史莱姆掉落什么
	fmt.Println("【链路 3】绿史莱姆掉落什么？")
	drops, err = repo.DropsFromNPC(ctx, 1)
	if err != nil {
		log.Fatal("查 NPC 掉落失败:", err)
	}
	for _, d := range drops {
		fmt.Printf("  掉落：物品#%d，数量 %d~%d，掉率 %s\n", d.ItemID, d.QuantityMin, d.QuantityMax, d.RateText)
	}
	fmt.Println()

	// 附加：查物品与 NPC 的详细信息，验证字段扫描正确
	item, err := repo.FindItemByID(ctx, 1)
	if err != nil {
		log.Fatal("查物品失败:", err)
	}
	fmt.Printf("【附加】物品#1：%s / %s，阶段 %s\n", item.Name, item.NameZH, item.Stage)
	npc, err := repo.FindNPCByID(ctx, 1)
	if err != nil {
		log.Fatal("查 NPC 失败:", err)
	}
	fmt.Printf("【附加】NPC#1：%s / %s，出现环境 %s，生成条件 %s\n", npc.Name, npc.NameZH, npc.Environment, npc.SpawnNote)

	fmt.Println("\n✓ 三条链路验证完成")
}
