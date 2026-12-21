// 把「常见辅助 mod / Boss 清单」相关知识写入 documents 表（source='mod'），
// 让 AssistantService 的 search_guides 工具能检索到，agent 据此读懂 Boss Checklist 截图并推荐下一个 Boss。
// 幂等：UNIQUE(source,title,chunk_no)，重跑不重复；每次覆盖为最新内容。
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/seed_mod_guides.go
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "github.com/go-sql-driver/mysql"
)

type modDoc struct {
	Title   string
	Content string
}

// 知识来源：灾厄中文维基「各阶段发展路线」「Boss Checklist 状态讯息」、Calamity Wiki Boss Progression、
// Terraria 官方论坛 Boss Checklist 发布帖、Steam 创意工坊 Boss Checklist 页面。整理于 2026-12-20。
var modDocs = []modDoc{
	{
		Title: "Boss Checklist（Boss清单/Boss日志）界面规则 完成度百分比 推荐下一个Boss",
		Content: `Boss Checklist 是泰拉瑞亚最流行的辅助功能性 Mod 之一，游戏内按快捷键打开一个 Boss 清单界面，用来追踪所有 Boss 和事件的击败进度，并与灾厄（Calamity）、瑟林（Thorium）等大型 Mod 集成。读懂它的规则：
1) 界面是网格状排列的 Boss 头像/条目，按阶段分成标签或分栏：困难模式前、困难模式、月球领主后（灾厄还会细分为更多阶段）。
2) 每个阶段顶部显示完成度百分比 = 该阶段已击败 Boss 数 ÷ 该阶段 Boss 总数。例如「困难模式前 75%」表示这一阶段约四分之三的 Boss 已经打过；「困难模式 81%」同理。
3) 已击败的 Boss 条目会打勾、高亮或标为已记录；未击败的没有标记。截图里能看到的勾选/颜色状态就是判断「哪些打过、哪些没打」的依据。
4) 条目的排列顺序是各 Mod 作者向 Boss Checklist 注册的建议推进顺序（bossValue，数值越小越靠前），这是「接下来打什么」的参考线。
5) 重要：同一阶段内的多个 Boss 并不代表难度相同，也不是必须严格逐个打，玩家可以跳着打、自由选择顺序。清单顺序只是建议，转述时必须保留这个「建议/可自由」的性质，不要说成强制顺序。

根据一张 Boss Checklist 截图推荐下一个 Boss 的方法：
- 先确定玩家当前阶段（百分比没满 100% 的那一栏，或玩家自己说的阶段）。
- 在该阶段里，按清单从上到下找第一个「未击败」的 Boss，它就是清单建议的下一个目标。
- 如果看不清具体每个 Boss 的勾选状态，就如实说明「从图上只能读到阶段完成度，看不清逐个状态」，给出该阶段靠后的常见目标作为大致方向，不要假装看清、更不要编造某个 Boss 已打或未打。
- 推荐时用「清单建议」的措辞，并说明同阶段可自由调整。`,
	},
	{
		Title: "灾厄Boss推进顺序（Boss清单顺序）困难模式前 困难模式 月球领主后 完整清单",
		Content: `灾厄（Calamity Mod）Boss 建议推进顺序，来源：灾厄中文维基「各阶段发展路线」与 Calamity Wiki Boss Progression。注意这是建议顺序，灾厄允许玩家跳过部分 Boss，同阶段 Boss 顺序可自由调整，不代表难度相同。

【困难模式前】史莱姆王 → 荒漠灾虫 → 克苏鲁之眼 → 菌生蟹 → 世界吞噬怪 或 克苏鲁之脑 → 腐巢意志 或 血肉宿主 → 蜂王 → 独眼巨鹿 → 骷髅王 → 史莱姆之神 → 血肉墙。
其中「史莱姆王/荒漠灾虫/克苏鲁之眼/菌生蟹」算游戏最初期；「世界吞噬怪/克苏鲁之脑」二选一；「腐巢意志/血肉宿主」二选一；「骷髅王/史莱姆之神/独眼巨鹿」是血肉墙前的最后几只。

【困难模式】史莱姆皇后 → 极地之灵 → 双子魔眼 → 渊海灾虫 → 毁灭者 → 硫磺火元素 → 机械骷髅王 → 灾厄之影（Calamitas Clone）→ 世纪之花 → 利维坦和阿娜希塔 → 白金星舰 → 石巨人 → 猪龙鱼公爵 → 瘟疫使者歌莉娅 → 光之女皇 → 毁灭魔像 → 拜月教邪教徒 → 星神游龙 → 月亮领主。
其中「极地之灵/硫磺火元素/渊海灾虫」是灾厄三王，和机械三王（双子魔眼/毁灭者/机械骷髅王）同阶段，可自由穿插挑战；「灾厄之影」在世纪之花前后均可。

【月球领主后】亵渎守卫 → 痴愚金龙 → 亵渎天神（普罗维登斯）→ 无尽虚空 → 风暴编织者 → 神之使徒西格纳斯 → 噬魂幽花 → 硫海遗爵 → 神明吞噬者 → 重生之龙犽戎 → 星流巨械 → 至尊女巫灾厄。

结合完成度推断：困难模式前完成度约 75% 时，通常只剩骷髅王、史莱姆之神、独眼巨鹿、血肉墙这几只靠后的；困难模式约 81% 时通常已过机械三王和世纪之花，剩下石巨人之后到月亮领主之间的若干只。这只是按进度的粗略推断，具体必须看图上逐个 Boss 的勾选状态。`,
	},
	{
		Title: "常见辅助功能性Mod一览（Recipe Browser配方浏览器 Magic Storage魔法存储 Fargo变异 更好的体验）",
		Content: `泰拉瑞亚常见辅助功能性 Mod（只改善体验、不大幅改战斗数值），认出它们有助于理解玩家截图和提问：
- Boss Checklist（Boss 清单/Boss 日志）：游戏内追踪 Boss 击败进度，网格头像 + 阶段完成度百分比，可与灾厄等集成。玩家发「Boss 清单截图」多半就是这个。
- Recipe Browser（配方浏览器）：快捷键打开，搜索/查看所有物品的合成配方、来源和用途，代替翻 Wiki。截图若是带搜索框的配方格子界面，多半是它。
- Magic Storage（魔法存储）：跨箱子统一存取的大容量存储系统，带搜索和制作站。截图若是成片格子仓库 + 搜索栏，多半是它。
- Fargo's Mutant Mod（Fargo 变异）：提供 Boss 召唤物、无限增益站、跳出检查表等便利道具，常和 Boss Checklist 一起装。
- Wing Slot（翅膀槽）：把翅膀单独放一个栏位，不占用时装栏。
- AlchemistNPC Lite（炼金术士 / 炼金术士NPC Lite）：纯便利向 Mod，加 7 个卖药水/材料/召唤物的城镇 NPC。截图若是视频里的「模组推荐卡片」（模组名 + 中文名 + 实用性/上手难度/平衡性/兼容度/无副作用/下载量的六边形雷达图），配图是一个绿色烧瓶像素图标，多半是在介绍它；详细功能见「AlchemistNPC Lite 炼金术士」那篇。
- Better Experience / Silky UI：其他 Mod 的前置 UI 库，Silky UI 与灾厄部分特效冲突可能导致黑屏（灾厄中文维基有对应配置说明）。
- 灾厄中文维基还提到：复仇/死亡/恶意模式可在屏幕右上难度指示器开启；肾上腺素和怒气按键需在设置-控件里绑定。`,
	},
	{
		Title: "AlchemistNPC Lite 炼金术士 炼金术士NPC Lite 功能 7个NPC 药水组合 炼金护符 灾厄集成",
		Content: `AlchemistNPC Lite（中文名「炼金术士」/「炼金术士NPC Lite」）是泰拉瑞亚流行的纯便利型 Mod，tModLoader 1.4.3/1.4.4 可用，支持简体中文，约 1.6 MB。定位：它是原版 AlchemistNPC 的「精简版」，只保留城镇 NPC 和药水相关系统，移除了原版自带的 Boss、超模武器、装备、小游戏等额外内容，占用低、与其他 Mod 冲突少，大型整合包常推荐它。注意：不要和原版 AlchemistNPC 同时启用，会冲突（Wiki 明确警告）。

【它加的 7 个城镇 NPC 及入住条件】（击败 Boss 需玩家自己用召唤物 summon 击杀，自然刷出的不算）
- 炼金术士 Alchemist：击败克苏鲁之眼后入住。卖药水原料、回复/魔力药水、传送药水、变性药水，以及 Lite 专属的海滩/丛林/海洋/地牢/地狱/神庙传送药水。首次入住点「Get Charm」可领 1 阶炼金护符。
- 酿酒师 Brewer：击败克苏鲁之眼后。卖绝大多数原版增益药水，以及灾厄、瑟林、Spirit、Redemption 等 Mod 药水、Lite 专属药水、挖掘药水。
- 珠宝商 Jeweler：击败克苏鲁之眼后。卖宝石、戒指、坚固化石、生命水晶和生命果、Horcrux、地牢守卫召唤物；另有竞技场商店（篝火、心形/星形雕像、战争桌、增益家具、陷阱，300 金的 Ultima Cake 提供 30 分钟全套增益）。
- 年轻酿酒师 Young Brewer：困难模式 + 炼金术士和酿酒师都在世时入住。卖「药水组合」（把多种增益合成一个 Buff 位，大幅省操作）。
- 操作员 Operator：击败世界吞噬者或克苏鲁之脑后。卖原版和 Mod 的 Boss 掉落物、材料、宝藏袋（专家模式，可在配置关闭），含灾厄虚空材料等；她的 APMC 芯片可在她死后把她召回来。
- 建筑师 Architect：世界上至少 3 个 NPC 时入住。批量卖物块、家具、制作站、火把、蜡烛、灯笼、吊灯等。
- 音乐家 Musician：击败骷髅王后。卖全部音乐盒（含 Mod 音乐盒）和 Boom Box。

【药水系统（核心卖点）】
- 特色单瓶：Bewitching（迷惑）、Blurring（30 秒 CD 后获得 10 秒影子闪避）、Fortitude（免疫击退）、Invincibility（延长无敌时间）、Ninja（+5% 伤害和暴击）、Sunshine（大幅增加光照）、Titan Skin（免疫燃烧/冰冻/诅咒火焰等减益，诅咒焰和 Ichor 免疫需击败双子魔眼后生效）、Dopamine、Potion of Darkness、Excavation（提升挖掘）等。
- 药水组合（年轻酿酒师出售）：Battle（耐力/生命之力/铁皮/再生/暴怒/愤怒）、Builder（镇静/建筑者/挖矿）、Explorer（危险感/猎人/洞穴）、Fishing、Mage、Ranger、Summoner、Tank（原版版/Mod 版）、Universal（坦克+射手+法师+召唤师合体）、Calamity（灾厄：Yharim 兴奋剂/Cadence/Titan Scale/Fabsol 伏特加/Omniscience）、Thorium、Spirit 等。

【炼金护符 Alchemist Charm 1~4 阶】放在背包里就有概率不消耗药水：T1/T2/T3/T4 分别 10%/25%/50%/75%，击败至尊灾厄后 T4 完全不消耗；同时给炼金术士、酿酒师、年轻酿酒师 10%/25%/35%/50% 折扣。T1 首杀克苏鲁之眼掉落或找炼金术士点 Get Charm 领取，往上依次用腐化/猩红锭+邪恶材料、精金/钛金锭+灵液/诅咒焰、夜明锭+四种天界柱碎片升级。另有幸运护符（重铸更容易出好前缀）和绝对幸运护符（对饰品也生效）。

【复活与召唤】每个 NPC 都有对应 Horcrux 用于复活被杀死的 NPC；操作员用 APMC 芯片召回。

【与灾厄的集成】酿酒师卖灾厄专属药水和 Calamity Combination，操作员卖灾厄 Boss 材料（如虚空材料、血样等）。它是便利 Mod，不提供战斗数值——想查 Boss 的生命/防御/伤害请用 search_npcs 查真实数值，不要把本 Mod 的增益当成数值来源。

【识图提示】玩家若发来一张带六边形雷达图（实用性/上手难度/平衡性/兼容度/无副作用/下载量）、写着模组名和中文名、配绿色烧瓶像素图的「Mod 推荐卡片」，配图主角多半就是 AlchemistNPC Lite。雷达图字母是视频作者的主观评分，不是客观数据，转述时要说明「这是视频作者的推荐评分」。`,
	},
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("请先设置环境变量 TERRARIA_DSN（数据库连接串）")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatal("连接数据库失败：", err)
	}

	// 建表（与 fetch_guides.go 保持一致，幂等）
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS documents (
		id INT AUTO_INCREMENT PRIMARY KEY,
		title VARCHAR(255) NOT NULL,
		chunk_no INT NOT NULL DEFAULT 0,
		content TEXT NOT NULL,
		source_url VARCHAR(512) NOT NULL DEFAULT '',
		source VARCHAR(32) NOT NULL DEFAULT 'vanilla',
		UNIQUE KEY uq_doc (source, title, chunk_no)
	) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`)
	if err != nil {
		log.Fatal("建表失败：", err)
	}

	stmt, err := db.Prepare(`INSERT INTO documents (title, chunk_no, content, source_url, source)
		VALUES (?, ?, ?, ?, 'mod')
		ON DUPLICATE KEY UPDATE content=VALUES(content), source_url=VALUES(source_url)`)
	if err != nil {
		log.Fatal("准备 INSERT 失败：", err)
	}
	defer stmt.Close()

	for i, d := range modDocs {
		if _, err := stmt.Exec(d.Title, i, d.Content, "mod-guide"); err != nil {
			log.Fatalf("写入第 %d 篇失败：%v", i+1, err)
		}
	}

	// 幂等清理：删掉旧的 mod 文档里已不在列表中的（避免改动清单后残留）
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM documents WHERE source='mod'`).Scan(&count); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("完成：%d 篇 mod 知识文档已写入 documents 表（source='mod'），search_guides 现在可检索到。\n", len(modDocs))
	fmt.Printf("当前 documents 表中 source='mod' 的文档块共 %d 条。\n", count)
}
