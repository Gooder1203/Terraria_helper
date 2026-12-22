package kb

import "context"

// Repository 定义数据层对外查询的所有能力。
// 上层 agent 只依赖这个接口，不关心数据来自MySQL、SQLite 还是别的什么地方。
type Repository interface {
	//FindItemByID 按内部主键查询单个物品
	FindItemByID(ctx context.Context, id int) (*Item, error)

	//SearchItems 按关键词模糊搜索物品（中英文名）
	SearchItems(ctx context.Context, keyword string) ([]Item, error)

	//FindItemsByName 按英文原名精确匹配物品（用于合成树里灾厄重复条目借同名原版配方）
	FindItemsByName(ctx context.Context, name string) ([]Item, error)

	//FindItemsByExactName 按英文名或中文名精确匹配物品（识图识别到物品名后核对资料库）
	FindItemsByExactName(ctx context.Context, name string) ([]Item, error)

	//FindItemsMentionedInText 找出一段正文里提到过名称且带样图的物品，供回答正文内联小图
	FindItemsMentionedInText(ctx context.Context, text string, limit int) ([]Item, error)

	//ListItemsForGallery 按来源（vanilla/calamity）列出带图片的物品，供物品图鉴墙筛选浏览
	ListItemsForGallery(ctx context.Context, source string) ([]Item, error)

	//RecipesProducing 查“某物品怎么合成”————产物是该物品的配方
	RecipesProducing(ctx context.Context, itemID int) ([]Recipe, error)

	// RecipesUsing 查“某物品某物品能合成什么”————以该物品为材料的配方
	RecipesUsing(ctx context.Context, itemID int) ([]Recipe, error)

	//DropsForItem 查“某物品从哪掉落”————掉落该物品的NPC记录
	DropsForItem(ctx context.Context, itemID int) ([]Drop, error)

	//DropsFromNPC 查“某NPC掉落什么”
	DropsFromNPC(ctx context.Context, npcID int) ([]Drop, error)

	//FindNPCByID 按内部主键查单个NPC
	FindNPCByID(ctx context.Context, id int) (*NPC, error)

	//SearchNPCs 按名称模糊搜索NPC （中英文名）
	SearchNPCs(ctx context.Context, keyword string) ([]NPC, error)

	//SearchText 全文检索描述性文本，供RAG使用（二期实现）
	SearchText(ctx context.Context, query string, limit int) ([]Document, error)

	RecordMiss(ctx context.Context, keyword string) error

	//AllTips 取全部小tip文本，供前端加载动画随机显示
	AllTips(ctx context.Context) ([]string, error)

	// LoadPlayerProfile 读取玩家冒险存档（id=1 单行 JSON）；尚未保存过时返回 (nil, nil)
	LoadPlayerProfile(ctx context.Context) (*PlayerProfile, error)
	// SavePlayerProfile 覆盖保存玩家冒险存档（单行 JSON）
	SavePlayerProfile(ctx context.Context, profile *PlayerProfile) error
	// ListProgressBosses 列出可能出现在首领推进路线里的 NPC（含原版/灾厄及 boss Part，供按名称解析路线节点）
	ListProgressBosses(ctx context.Context) ([]NPC, error)

	//Close 释放数据库连接
	Close() error
}
