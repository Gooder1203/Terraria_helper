package kb

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 打开一个临时 SQLite 库并执行给定的建表/初始数据 SQL。
func openTestSQLite(t *testing.T, path string, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatalf("执行 %q 失败：%v", s, err)
		}
	}
	return db
}

// 验证老版本混在 terraria.db 里的玩家存档/未命中统计能一次性搬到 user.db，且重复调用幂等。
func TestMigrateLegacyUserData(t *testing.T) {
	dir := t.TempDir()
	legacy := openTestSQLite(t, filepath.Join(dir, "terraria.db"),
		`CREATE TABLE player_profile (id INTEGER PRIMARY KEY, data TEXT NOT NULL, updated_at TEXT)`,
		`CREATE TABLE missed_queries (keyword TEXT PRIMARY KEY, hit_count INTEGER DEFAULT 1, last_asked TEXT)`,
		`INSERT INTO player_profile(id,data,updated_at) VALUES(1,'{"Difficulty":"death","Class":"rogue"}','2026-12-01 10:00:00')`,
		`INSERT INTO missed_queries(keyword,hit_count,last_asked) VALUES('天顶剑',3,'2026-12-01 10:00:00')`,
		`INSERT INTO missed_queries(keyword,hit_count,last_asked) VALUES('某法狗物品',7,'2026-12-02 12:00:00')`,
	)
	defer legacy.Close()
	userDB, err := openUserDB(filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()

	if err := migrateLegacyUserData(legacy, userDB); err != nil {
		t.Fatal(err)
	}
	var data, updated string
	if err := userDB.QueryRow("SELECT data, updated_at FROM player_profile WHERE id=1").Scan(&data, &updated); err != nil {
		t.Fatalf("玩家存档未迁移：%v", err)
	}
	if data != `{"Difficulty":"death","Class":"rogue"}` || updated != "2026-12-01 10:00:00" {
		t.Fatalf("存档内容不符：%s / %s", data, updated)
	}
	var hits int
	if err := userDB.QueryRow("SELECT hit_count FROM missed_queries WHERE keyword='天顶剑'").Scan(&hits); err != nil || hits != 3 {
		t.Fatalf("未命中统计未迁移：hits=%d err=%v", hits, err)
	}
	if err := userDB.QueryRow("SELECT hit_count FROM missed_queries WHERE keyword='某法狗物品'").Scan(&hits); err != nil || hits != 7 {
		t.Fatalf("未命中统计未迁移：hits=%d err=%v", hits, err)
	}

	// 重复迁移不应重复累加命中数，也不应覆盖目标库已有数据
	if err := migrateLegacyUserData(legacy, userDB); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT hit_count FROM missed_queries WHERE keyword='天顶剑'").Scan(&hits); err != nil || hits != 3 {
		t.Fatalf("重复迁移导致命中数翻倍：hits=%d err=%v", hits, err)
	}
}

// 验证新导出知识库（不含用户表）打开后，存档与未命中统计实际落盘在 user.db 而非知识库。
func TestSQLiteRepoUserDBIsolation(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "terraria.db")
	knowledge := openTestSQLite(t, dbPath,
		`CREATE TABLE items (id INTEGER PRIMARY KEY, source TEXT NOT NULL, name TEXT NOT NULL)`,
		`INSERT INTO items(id,source,name) VALUES(1,'vanilla','Zenith')`,
	)
	knowledge.Close()

	repo, err := NewSQLiteRepository(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	ctx := context.Background()
	want := &PlayerProfile{Difficulty: "master", Class: "melee", DefeatedBossIDs: []int{1, 2}}
	if err := repo.SavePlayerProfile(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordMiss(ctx, "不存在的道具"); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadPlayerProfile(ctx)
	if err != nil || got == nil || got.Difficulty != "master" || got.Class != "melee" {
		t.Fatalf("读回存档失败：got=%+v err=%v", got, err)
	}

	// 直接查两个 db 文件，确认写入位置
	userDB, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()
	var n int
	if err := userDB.QueryRow("SELECT hit_count FROM missed_queries WHERE keyword='不存在的道具'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("user.db 中未找到未命中统计：n=%d err=%v", n, err)
	}
	hasProfile, err := sqliteTableExists(userDB, "player_profile")
	if err != nil || !hasProfile {
		t.Fatalf("user.db 缺少 player_profile 表：%v", err)
	}

	// 重开一次，确认 user_meta 标记已落盘且数据不丢
	repo.Close()
	repo2, err := NewSQLiteRepository(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo2.Close()
	got2, err := repo2.LoadPlayerProfile(ctx)
	if err != nil || got2 == nil || got2.Difficulty != "master" {
		t.Fatalf("重开后存档丢失：got=%+v err=%v", got2, err)
	}
}

// 验证纯新知识库（无任何旧用户表）首次打开不报错且打好迁移标记。
func TestMigrateFreshKnowledgeDB(t *testing.T) {
	dir := t.TempDir()
	legacy := openTestSQLite(t, filepath.Join(dir, "terraria.db"),
		`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`)
	defer legacy.Close()
	userDB, err := openUserDB(filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()

	if err := migrateLegacyUserData(legacy, userDB); err != nil {
		t.Fatal(err)
	}
	var v string
	if err := userDB.QueryRow("SELECT value FROM user_meta WHERE key=?", userMetaMigratedKey).Scan(&v); err != nil || v != "1" {
		t.Fatalf("迁移标记未写入：v=%q err=%v", v, err)
	}
}

// 验证回答正文反查物品名：只收带图、名称足够长的条目，长名优先。
func TestFindItemsMentionedInText(t *testing.T) {
	dir := t.TempDir()
	db := openTestSQLite(t, filepath.Join(dir, "terraria.db"),
		`CREATE TABLE items (id INTEGER PRIMARY KEY, source TEXT, source_id TEXT, name TEXT, name_zh TEXT,
			type TEXT, stage TEXT, description TEXT, image_url TEXT, source_url TEXT,
			damage INTEGER, defense INTEGER, rare INTEGER, sell INTEGER,
			crit INTEGER, knockback INTEGER, use_time INTEGER, damage_type TEXT)`,
		`INSERT INTO items(id,source,source_id,name,name_zh,type,stage,description,image_url,source_url,
			damage,defense,rare,sell,crit,knockback,use_time,damage_type) VALUES
			(1,'vanilla','1','Broken Hero Sword','断裂英雄剑','','','','/images/a.png','',0,0,0,0,0,0,0,''),
			(2,'vanilla','2','Terra Blade','泰拉刃','','','','/images/b.png','',0,0,0,0,0,0,0,''),
			(3,'vanilla','3','True Nights Edge','真永夜刃','','','','/images/c.png','',0,0,0,0,0,0,0,''),
			(4,'vanilla','4','No Image','无图物品','','','','','',0,0,0,0,0,0,0,''),
			(5,'vanilla','5','of','的','','','','','',0,0,0,0,0,0,0,''),
			(6,'vanilla','6','Gel','凝胶','','','','/images/g.png','',0,0,0,0,0,0,0,'')`,
	)
	defer db.Close()
	repo := &SQLRepository{db: db}
	ctx := context.Background()

	text := "泰拉刃需要真永夜刃和断裂英雄剑合成，用到凝胶和 的 字。"
	got, err := repo.FindItemsMentionedInText(ctx, text, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"断裂英雄剑", "真永夜刃", "泰拉刃", "凝胶"}
	if len(got) != len(want) {
		t.Fatalf("命中数量不符：got=%v want=%v", got, want)
	}
	for i, name := range want {
		if got[i].NameZH != name {
			t.Fatalf("第 %d 项不符：got=%q want=%q", i, got[i].NameZH, name)
		}
	}
	if got, err := repo.FindItemsMentionedInText(ctx, text, 2); err != nil || len(got) != 2 {
		t.Fatalf("limit 未生效：len=%d err=%v", len(got), err)
	}
	if got, err := repo.FindItemsMentionedInText(ctx, "  ", 20); err != nil || len(got) != 0 {
		t.Fatalf("空正文应返回空：len=%d err=%v", len(got), err)
	}
}
