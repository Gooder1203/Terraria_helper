package kb

// Item 物品实体，对应items表
type Item struct {
	ID          int
	Source      string
	SourceID    string
	Name        string
	NameZH      string
	Type        string
	Stage       string
	Description string
	ImageURL    string
	SourceURL   string
	// ===== 物品战斗数值（由 init_item_stats.sql 加列 + fetch_item_stats_*.go 回填）=====
	// 原版只有 damage/defense/rare/sell；crit/knockback/use_time/damage_type 主要来自灾厄
	Damage     int
	Defense    int
	Rare       int
	Sell       int64
	Crit       int
	Knockback  int
	UseTime    int
	DamageType string
}

// Recipe 合成配方，对应 recipes 表
type Recipe struct {
	ID           int
	Source       string
	ResultItemID int
	ResultCount  int
	Station      string
	Version      string
	Ingredients  []Ingredient //配方需要的材料列表
}

// Ingredient 配方材料，对应 recipe_ingredients 表
type Ingredient struct {
	RecipeID int
	ItemID   int
	Count    int
}

// NPC 生物实体，对应 npcs 表
type NPC struct {
	ID            int
	Source        string
	SourceID      string
	Name          string
	NameZH        string
	Type          string
	Environment   string
	SpawnNote     string
	Stage         string
	SourceURL     string
	ImageURL      string // 样图地址（本地 /bosses/...，由 fetch_npc_images.go 回填，主要给 Boss 用）
	Life          int    //生命值（普通模式）
	Defense       int    //防御力（普通模式）
	Damage        int    //伤害（普通模式）
	LifeExpert    int    //生命值（专家模式）
	LifeMaster    int    //生命值（大师模式）
	DefenseExpert int    //防御力（专家模式）
	DefenseMaster int    //防御力（大师模式）
	DamageExpert  int    //伤害（专家模式）
	DamageMaster  int    //伤害（大师模式）
	// ===== 高难度档位（由 init_npc_difficulty.sql 加列）=====
	// 灾厄复仇/死亡：来自 {{dv}} 模板位置 3/5，精确数值
	LifeRevengeance   int    //生命（复仇模式，灾厄）
	DamageRevengeance int    //伤害（复仇模式，灾厄）
	LifeDeath         int    //生命（死亡模式，灾厄）
	DamageDeath       int    //伤害（死亡模式，灾厄）
	StatsNote         string //多部位/多阶段 Boss 的部位明细（主信息框未单列整体防御/伤害时由抓取脚本生成）
	// 原版传奇：无独立数值，按 wiki 倍率从经典档推算（供参考，非 wiki 精确值）
	LifeLegendary          int //生命（传奇模式，普通×4）
	DamageLegendary        int //弹幕伤害（传奇模式，普通×3）
	DamageContactLegendary int //接触伤害（传奇模式，普通×5.33）
}

// Drop 掉落关系，对应 drops 表
type Drop struct {
	ID          int
	Source      string
	NPCID       int
	ItemID      int
	QuantityMin int
	QuantityMax int
	RateText    string
	Normal      bool
	Expert      bool
	Master      bool
}

// Document 文本资料，供 RAG 检索使用（二期）
type Document struct {
	ID        int
	Title     string
	Content   string
	SourceURL string
	Source    string // vanilla / calamity_guides / calamity_phases / mod；阶段机制文档给完整正文不截断
}

// PlayerProfile 玩家冒险存档（单行 JSON 存 player_profile 表）：
// 只记难度、职业、已击败首领、当前配装（武器/护甲/饰品/药水），不记材料数量和背包物品。
type PlayerProfile struct {
	Difficulty      string // normal / expert / revengeance / master / death，空=未填
	Class           string // melee / ranged / magic / summon / rogue / mixed，空=未填
	DefeatedBossIDs []int  // 按推进路线节点的 npc.id 记录
	Weapons         []int  // items.id
	Armor           []int
	Accessories     []int
	Potions         []int
}
