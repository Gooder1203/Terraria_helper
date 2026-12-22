package kb

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/go-sql-driver/mysql" //空导入：向database/sql注册mysql驱动
)

// 编译期检查：确保MySQLRepository完整实现了Repository接口。
// 少实现任何一个方法，这里就会编译报错————非常有用的防护
var _ Repository = (*MySQLRepository)(nil)

// SQLRepository 持有数据库连接与所有通用查询方法。
// MySQLRepository 和 SQLiteRepository 都嵌入它，共用同一套查询 SQL（都是标准语法），
// 只在构造函数和少数方言差异处各自实现。这样避免把 17 个查询方法抄两遍。
type SQLRepository struct {
	db *sql.DB
}

// MySQLRepository 用 MySQL 实现 Repository 接口
type MySQLRepository struct {
	*SQLRepository
}

// NewMySQLRepository 创建仓库并建立连接
func NewMySQLRepository(dsn string) (*MySQLRepository, error) {
	db, err := sql.Open("mysql", dsn) //只解析DSN，不真正连接
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(3 * time.Minute) //中间件会掐断空闲连接，提前回收
	if err := db.Ping(); err != nil {      //这一步才真正连接服务器
		db.Close()
		return nil, err
	}
	// 老库可能还没有 npcs.image_url（Boss 样图用）；启动时幂等补列，避免升级后查询报 Unknown column。
	var imgCol int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.COLUMNS " +
		"WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='npcs' AND COLUMN_NAME='image_url'").Scan(&imgCol); err == nil && imgCol == 0 {
		if _, err := db.Exec("ALTER TABLE npcs ADD COLUMN image_url VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'NPC样图(本地 /bosses/...)'"); err != nil {
			db.Close()
			return nil, err
		}
	}
	// 多部位/多阶段 Boss（神明吞噬者、月亮领主、双子魔眼等）主信息框没给整体防御/伤害，
	// 由 fetch_npc_stats_calamity.go 把各部位/阶段明细写进 stats_note（一个阶段/部位一行）。
	// 该列以前是 VARCHAR(1024)，逐行写法会超长，启动时幂等补列或扩成 TEXT。
	var noteType string
	noteErr := db.QueryRow("SELECT DATA_TYPE FROM information_schema.COLUMNS " +
		"WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='npcs' AND COLUMN_NAME='stats_note'").Scan(&noteType)
	switch {
	case noteErr == sql.ErrNoRows:
		if _, err := db.Exec("ALTER TABLE npcs ADD COLUMN stats_note TEXT NULL COMMENT '多部位/多阶段Boss的部位/阶段数值明细(逐行)'"); err != nil {
			db.Close()
			return nil, err
		}
	case noteErr == nil && noteType != "text":
		if _, err := db.Exec("ALTER TABLE npcs MODIFY COLUMN stats_note TEXT NULL COMMENT '多部位/多阶段Boss的部位/阶段数值明细(逐行)'"); err != nil {
			db.Close()
			return nil, err
		}
	}
	// 玩家冒险存档：单行 JSON（难度/职业/已击败首领/当前配装），启动时幂等建表。
	// 不记材料数量和背包物品——这些随时变化且没必要进上下文。
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS player_profile (" +
		"id TINYINT NOT NULL PRIMARY KEY, " +
		"data LONGTEXT NOT NULL, " +
		"updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='玩家冒险存档(单行JSON)'"); err != nil {
		db.Close()
		return nil, err
	}
	return &MySQLRepository{SQLRepository: &SQLRepository{db: db}}, nil
}

// item 表的列清单，多个查询复用，避免重复写还容易漏
// 末尾追加 8 个数值列；COALESCE 兜底 NULL，防止 Scan 到 nil 报错（老数据可能没填）
const itemColumns = "id,source,source_id,name,name_zh,type,stage,description,image_url,source_url," +
	"COALESCE(damage,0),COALESCE(defense,0),COALESCE(rare,0),COALESCE(sell,0)," +
	"COALESCE(crit,0),COALESCE(knockback,0),COALESCE(use_time,0),COALESCE(damage_type,'')"

// expandKeyword 把关键词扩展或同义词组（原词+别名），供 LIKE 检索。
// 双向查 synonyms；alias+canonical 和 canonical+alias 都算关联，一行数据两个方向生效。
// 表不存在或查询失败时静默降级为只返回原词，保证搜索不因别名表缺失而中断
func (r *SQLRepository) expandKeyword(ctx context.Context, keyword string) []string {
	words := []string{keyword}
	rows, err := r.db.QueryContext(ctx, "SELECT canonical FROM synonyms WHERE alias = ? "+
		"UNION SELECT alias FROM synonyms WHERE canonical = ?", keyword, keyword)
	if err != nil {
		return words
	}
	defer rows.Close()
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err == nil && w != "" && w != keyword {
			words = append(words, w)
		}
	}
	return words
}

// likeOR 用一组词拼出（col LIKE ？ OR col LIKE ？ ...） 条件和参数，避免手写n个 OR
func likeOR(columns []string, words []string) (string, []interface{}) {
	conds := make([]string, 0, len(columns)*len(words))
	args := make([]interface{}, 0, len(columns)*len(words))
	for _, w := range words {
		for _, c := range columns {
			conds = append(conds, c+" LIKE ?")
			args = append(args, "%"+w+"%")
		}
	}
	return strings.Join(conds, " OR "), args
}

// scanItem 从一行结果扫描出 Item
func scanItem(rows *sql.Rows) (*Item, error) {
	var it Item
	err := rows.Scan(
		&it.ID, &it.Source, &it.SourceID, &it.Name, &it.NameZH,
		&it.Type, &it.Stage, &it.Description, &it.ImageURL, &it.SourceURL,
		&it.Damage, &it.Defense, &it.Rare, &it.Sell,
		&it.Crit, &it.Knockback, &it.UseTime, &it.DamageType,
	)
	return &it, err
}

// loadIngredients 填充一条配方的材料列表（链路1/2都要用）
func (r *SQLRepository) loadIngredients(ctx context.Context, recipeID int) ([]Ingredient, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT recipe_id,item_id,count FROM recipe_ingredients WHERE recipe_id = ? ORDER BY item_id", recipeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Ingredient
	for rows.Next() {
		var in Ingredient
		if err := rows.Scan(&in.RecipeID, &in.ItemID, &in.Count); err != nil {
			return nil, err
		}
		list = append(list, in)
	}
	return list, rows.Err()
}

func (r *SQLRepository) FindItemByID(ctx context.Context, id int) (*Item, error) {
	row := r.db.QueryRowContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE id = ?", id)
	var it Item
	err := row.Scan(
		&it.ID, &it.Source, &it.SourceID, &it.Name, &it.NameZH,
		&it.Type, &it.Stage, &it.Description, &it.ImageURL, &it.SourceURL,
		&it.Damage, &it.Defense, &it.Rare, &it.Sell,
		&it.Crit, &it.Knockback, &it.UseTime, &it.DamageType,
	)
	if err != nil {
		return &it, err
	}
	return &it, nil
}

func (r *SQLRepository) SearchItems(ctx context.Context, keyword string) ([]Item, error) {
	words := r.expandKeyword(ctx, keyword)
	cond, args := likeOR([]string{"name", "name_zh"}, words)
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE "+cond+" ORDER BY id LIMIT 20", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *it)
	}
	return list, rows.Err()
}

// FindItemsByExactName 按英文原名或中文名精确匹配物品，原版在前、其余按 id 升序。
// 用于识图识别到装备/物品名称后与资料库核对，不依赖模糊搜索的排序。
func (r *SQLRepository) FindItemsByExactName(ctx context.Context, name string) ([]Item, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE name = ? OR name_zh = ? ORDER BY (source='vanilla') DESC, id LIMIT 20", name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *it)
	}
	return list, rows.Err()
}

// FindItemsMentionedInText 找出正文里出现过名称、且带本地样图的物品，供回答正文逐物品内联小图。
// 用数据库侧的 INSTR 做子串匹配（SQLite/MySQL 均支持）；长度门槛在 Go 侧按 rune 判断，
// 避免 MySQL LENGTH 按字节、SQLite LENGTH 按字符的语义差异。返回顺序按名称长度降序，
// 保证「真断钢剑」优先于「断钢剑」这类短名。
func (r *SQLRepository) FindItemsMentionedInText(ctx context.Context, text string, limit int) ([]Item, error) {
	if strings.TrimSpace(text) == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE COALESCE(image_url,'') <> '' "+
			"AND (name_zh <> '' AND INSTR(?, name_zh) > 0 OR name <> '' AND INSTR(?, name) > 0)",
		text, text)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		if !mentionableItemName(it.NameZH) && !mentionableItemName(it.Name) {
			continue
		}
		list = append(list, *it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool {
		li := utf8.RuneCountInString(list[i].NameZH)
		if li == 0 {
			li = utf8.RuneCountInString(list[i].Name)
		}
		lj := utf8.RuneCountInString(list[j].NameZH)
		if lj == 0 {
			lj = utf8.RuneCountInString(list[j].Name)
		}
		return li > lj
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

// mentionableItemName 过滤过短的英文/单字中文名，避免正文里随便一个字母就内联样图。
func mentionableItemName(name string) bool {
	s := strings.TrimSpace(name)
	n := utf8.RuneCountInString(s)
	if n < 2 {
		return false
	}
	// 纯 ASCII 名称至少 4 个字符，中文名 2 个字即可
	pureASCII := true
	for _, r := range s {
		if r > 127 {
			pureASCII = false
			break
		}
	}
	return !pureASCII || n >= 4
}

// ListItemsForGallery 按来源列出带图片的物品，按游戏内 id 顺序返回，供物品图鉴墙使用。
func (r *SQLRepository) ListItemsForGallery(ctx context.Context, source string) ([]Item, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE source = ? AND COALESCE(image_url,'') <> '' ORDER BY id", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *it)
	}
	return list, rows.Err()
}

// FindItemsByName 按英文原名精确查物品，原版在前、其余按 id 升序。
// 合成树里灾厄来源的同名重复条目常常没有自己的配方，需要借同名原版物品的配方继续向下展开。
func (r *SQLRepository) FindItemsByName(ctx context.Context, name string) ([]Item, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT "+itemColumns+" FROM items WHERE name = ? ORDER BY (source='vanilla') DESC, id", name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *it)
	}
	return list, rows.Err()
}

// 链路1a： 产物是 itemID 的配方
func (r *SQLRepository) RecipesProducing(ctx context.Context, itemID int) ([]Recipe, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id,source,result_item_id,result_count,station,version FROM recipes WHERE result_item_id = ? ORDER BY id", itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Recipe
	for rows.Next() {
		var rc Recipe
		if err := rows.Scan(&rc.ID, &rc.Source, &rc.ResultItemID,
			&rc.ResultCount, &rc.Station, &rc.Version); err != nil {
			return nil, err
		}
		list = append(list, rc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	//结果集先关掉再查材料，避免占着连接不放
	for i := range list {
		ings, err := r.loadIngredients(ctx, list[i].ID)
		if err != nil {
			return nil, err
		}
		list[i].Ingredients = ings
	}
	return list, nil
}

// 链路 2 ：以 itemID 为材料的配方 （两次JOIN）
func (r *SQLRepository) RecipesUsing(ctx context.Context, itemID int) ([]Recipe, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT r.id,r.source,r.result_item_id,r.result_count,r.station,r.version
					FROM recipes r 
					JOIN recipe_ingredients ri ON ri.recipe_id = r.id
					WHERE ri.item_id = ?`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Recipe
	for rows.Next() {
		var rc Recipe
		if err := rows.Scan(&rc.ID, &rc.Source, &rc.ResultItemID,
			&rc.ResultCount, &rc.Station, &rc.Version); err != nil {
			return nil, err
		}
		list = append(list, rc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		ings, err := r.loadIngredients(ctx, list[i].ID)
		if err != nil {
			return nil, err
		}
		list[i].Ingredients = ings
	}
	return list, nil
}

// 链路 1b ：掉落 itemID 的 NPC  记录
func (r *SQLRepository) DropsForItem(ctx context.Context, itemID int) ([]Drop, error) {
	return r.queryDrops(ctx, "item_id", itemID)
}

// 链路 3 ：某 NPC 的掉落列表
func (r *SQLRepository) DropsFromNPC(ctx context.Context, npcID int) ([]Drop, error) {
	return r.queryDrops(ctx, "npc_id", npcID)
}

// queryDrops 两条链路公用的查询逻辑，列名由调用方指定 （内部调用，无注入风险）
func (r *SQLRepository) queryDrops(ctx context.Context, column string, id int) ([]Drop, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id,source,npc_id,item_id,quantity_min,quantity_max,rate_text,normal,expert,master FROM drops WHERE "+column+" = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Drop
	for rows.Next() {
		var d Drop
		if err := rows.Scan(&d.ID, &d.Source, &d.NPCID, &d.ItemID,
			&d.QuantityMin, &d.QuantityMax, &d.RateText, &d.Normal, &d.Expert,
			&d.Master); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// 补齐剩余接口
func (r *SQLRepository) FindNPCByID(ctx context.Context, id int) (*NPC, error) {
	row := r.db.QueryRowContext(ctx,
		"SELECT id,source,source_id,name,name_zh,type,COALESCE(environment,''),COALESCE(spawn_note,''),COALESCE(stage,''),COALESCE(source_url,''),COALESCE(image_url,''),COALESCE(life,0),COALESCE(defense,0),COALESCE(damage,0),COALESCE(life_expert,0),COALESCE(life_master,0),COALESCE(defense_expert,0),COALESCE(defense_master,0),COALESCE(damage_expert,0),COALESCE(damage_master,0),"+
			"COALESCE(life_revengeance,0),COALESCE(damage_revengeance,0),COALESCE(life_death,0),COALESCE(damage_death,0),"+
			"COALESCE(life_legendary,0),COALESCE(damage_legendary,0),COALESCE(damage_contact_legendary,0),COALESCE(stats_note,'') FROM npcs WHERE id = ?", id)
	var n NPC
	err := row.Scan(&n.ID, &n.Source, &n.SourceID, &n.Name, &n.NameZH,
		&n.Type, &n.Environment, &n.SpawnNote, &n.Stage, &n.SourceURL, &n.ImageURL, &n.Life, &n.Defense, &n.Damage, &n.LifeExpert, &n.LifeMaster, &n.DefenseExpert, &n.DefenseMaster, &n.DamageExpert, &n.DamageMaster,
		&n.LifeRevengeance, &n.DamageRevengeance, &n.LifeDeath, &n.DamageDeath,
		&n.LifeLegendary, &n.DamageLegendary, &n.DamageContactLegendary, &n.StatsNote)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// SearchNPCs 按名称模糊搜索NPC （中英文名）
func (r *SQLRepository) SearchNPCs(ctx context.Context, keyword string) ([]NPC, error) {
	words := r.expandKeyword(ctx, keyword)
	cond, args := likeOR([]string{"name", "name_zh"}, words)
	rows, err := r.db.QueryContext(ctx, "SELECT id,source,source_id,name,name_zh,type,"+
		"COALESCE(environment,''),COALESCE(spawn_note,''),COALESCE(stage,''),COALESCE(source_url,''),COALESCE(image_url,''),"+
		"COALESCE(life,0),COALESCE(defense,0),COALESCE(damage,0),"+
		"COALESCE(life_expert,0),COALESCE(life_master,0),COALESCE(defense_expert,0),"+
		"COALESCE(defense_master,0),COALESCE(damage_expert,0),COALESCE(damage_master,0),"+
		"COALESCE(life_revengeance,0),COALESCE(damage_revengeance,0),COALESCE(life_death,0),COALESCE(damage_death,0),"+
		"COALESCE(life_legendary,0),COALESCE(damage_legendary,0),COALESCE(damage_contact_legendary,0),COALESCE(stats_note,'') "+
		"FROM npcs WHERE "+cond+" ORDER BY id LIMIT 20", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []NPC
	for rows.Next() {
		var n NPC
		if err := rows.Scan(&n.ID, &n.Source, &n.SourceID, &n.Name, &n.NameZH, &n.Type, &n.Environment, &n.SpawnNote, &n.Stage, &n.SourceURL, &n.ImageURL, &n.Life, &n.Defense, &n.Damage, &n.LifeExpert, &n.LifeMaster, &n.DefenseExpert, &n.DefenseMaster, &n.DamageExpert, &n.DamageMaster,
			&n.LifeRevengeance, &n.DamageRevengeance, &n.LifeDeath, &n.DamageDeath,
			&n.LifeLegendary, &n.DamageLegendary, &n.DamageContactLegendary, &n.StatsNote); err != nil {
			return nil, err
		}
		list = append(list, n)
	}
	return list, rows.Err()
}

// SearchText 关键词检索文档块，供 RAG 使用。
// 轻量版：LIKE 模糊匹配标题/正文，标题命中优先；支持同义词扩展；不上向量库。
func (r *SQLRepository) SearchText(ctx context.Context, query string, limit int) ([]Document, error) {
	if limit <= 0 {
		limit = 6
	}
	words := r.expandKeyword(ctx, query)
	cond, args := likeOR([]string{"title", "content"}, words)
	titleCond, titleArgs := likeOR([]string{"title"}, words)
	// 排序优先级：① 标题恰好等于查询词；② 标题以查询词开头（如查「传颂之物」命中总览文档）；
	// ③ 标题命中且来源是 Boss 阶段机制（calamity_phases）的块；④ 其他标题命中的文档；⑤ 只命中正文的文档。
	// 阶段机制一个 Boss 最多 5 块且是后插入的（id 大），旧攻略文档标题同样含 Boss 名且 id 更小；
	// 若按 id 排，旧攻略会占满 limit，把最终阶段/后半段挤掉，模型只能看到前半段。
	args = append(args, query, query) // 标题完全相等 / 前缀匹配条件
	args = append(args, titleArgs...) // 阶段机制标题条件的占位符
	args = append(args, titleArgs...) // 普通标题条件的占位符
	rows, err := r.db.QueryContext(ctx,
		"SELECT title,content,source_url,source FROM documents WHERE "+cond+
			" ORDER BY CASE WHEN title = ? THEN 0 WHEN title LIKE CONCAT(?, '%') THEN 1 "+
			"WHEN source='calamity_phases' AND ("+titleCond+") THEN 2 WHEN ("+titleCond+") THEN 3 ELSE 4 END, id LIMIT ?",
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Document
	for rows.Next() {
		var d Document
		if err := rows.Scan(&d.Title, &d.Content, &d.SourceURL, &d.Source); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// RecordMiss 是 MySQL 专属（ON DUPLICATE KEY UPDATE + NOW()）；SQLite 版在 sqlite.go 单独实现。
func (r *MySQLRepository) RecordMiss(ctx context.Context, keyword string) error {
	if strings.TrimSpace(keyword) == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx,
		"INSERT INTO missed_queries(keyword,hit_count,last_asked) VALUES(?,1,NOW()) "+
			"ON DUPLICATE KEY UPDATE hit_count=hit_count+1, last_asked=NOW()", keyword)
	return err
}

// AllTips 取全部tip文本
func (r *SQLRepository) AllTips(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT `text` FROM tips ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		list = append(list, text)
	}
	return list, rows.Err()
}

func (r *SQLRepository) Close() error {
	return r.db.Close()
}
