// fill_npc_legendary.go
// 给原版 NPC（source='vanilla'）回填「传奇模式」数值档，按原版 wiki 的倍率表从经典档推算。
//
// 传奇模式（Legendary）= 大师模式 + 天顶种子（For the Worthy / Get fixed boi），
// 是原版真实存在的第五档，难度因子 4。原版 wiki 的 stat comparison 表给出倍率：
//   敌人生命      经典 1× → 传奇 4×
//   敌人接触伤害  经典 1× → 传奇 5.33×
//   敌人弹幕伤害  经典 1× → 传奇 3×
//
// 本脚本就按这三个倍率，从 npcs 表已有的普通档（life/damage）推算：
//   life_legendary           = life × 4
//   damage_contact_legendary = damage × 5.33
//   damage_legendary         = damage × 3
//
// 注意：库里 damage 是「最高单击伤害」，无法区分接触还是弹幕，两个伤害列都基于它推算，
// 是参考估算值，不是 wiki 精确数值；战斗顾问回答时会保留「估算」措辞。
//
// 用法：
//   $env:TERRARIA_DSN = "root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//   go run ./scripts/fill_npc_legendary.go
//
// 前置：先跑 scripts/init_npc_difficulty.sql 加列。
// 幂等：重复执行结果一致（覆盖写入），不碰 life/damage/中文名等其他字段。
package main

import (
	"database/sql"
	"fmt"
	"log"
	"math"
	"os"

	_ "github.com/go-sql-driver/mysql"
)

const (
	fnlgLifeMult    = 4.0  // 传奇敌人生命倍率（相对经典）
	fnlgContactMult = 5.33 // 传奇敌人接触伤害倍率
	fnlgProjMult    = 3.0  // 传奇敌人弹幕伤害倍率
)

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

	// 读出原版有生命值的 NPC（life>0 视为已抓到普通档数值）
	rows, err := db.Query("SELECT id, life, damage FROM npcs WHERE source='vanilla' AND life>0 ORDER BY id")
	if err != nil {
		log.Fatal("读取 npcs 失败:", err)
	}
	type row struct {
		id            int64
		life, damage  int
	}
	var data []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.life, &r.damage); err != nil {
			rows.Close()
			log.Fatal("Scan 失败:", err)
		}
		data = append(data, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Fatal("遍历 npcs 失败:", err)
	}
	fmt.Printf("待回填传奇档的原版 NPC：%d 个\n", len(data))
	if len(data) == 0 {
		fmt.Println("没有需要处理的记录，退出。")
		return
	}

	stmt, err := db.Prepare(`UPDATE npcs SET life_legendary=?, damage_legendary=?, damage_contact_legendary=? WHERE id=?`)
	if err != nil {
		log.Fatal("准备 UPDATE 失败:", err)
	}
	defer stmt.Close()

	updated := 0
	for _, r := range data {
		lifeLg := int(math.Round(float64(r.life) * fnlgLifeMult))
		projLg := int(math.Round(float64(r.damage) * fnlgProjMult))
		contactLg := int(math.Round(float64(r.damage) * fnlgContactMult))
		if _, err := stmt.Exec(lifeLg, projLg, contactLg, r.id); err != nil {
			log.Printf("  [失败] id=%d: %v", r.id, err)
			continue
		}
		updated++
	}
	fmt.Printf("\n完成：更新 %d 条。\n", updated)
	fmt.Println("说明：传奇档按 wiki 倍率推算（生命×4 弹幕伤害×3 接触伤害×5.33），是参考估算值，非 wiki 精确数值。")
	fmt.Println("      灾厄 NPC 不处理（传奇/恶意档 infobox 无字段）；无普通档数值的 NPC 跳过。")
}
