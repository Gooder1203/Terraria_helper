package kb

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动（无需 CGO，跨平台打包友好）
)

// 编译期检查：SQLiteRepository 完整实现 Repository 接口
var _ Repository = (*SQLiteRepository)(nil)

// userMetaMigratedKey 标记旧版用户数据已一次性迁移到 user.db，避免重复扫描旧知识库。
const userMetaMigratedKey = "legacy_user_data_migrated"

// SQLiteRepository 用两个 SQLite 文件实现 Repository 接口（发布版用）：
//   - db：知识库（内嵌 terraria.db 解压所得），纯只读内容，可被自动更新整体替换
//   - userDB：用户数据（同目录 user.db），存玩家存档与未命中统计，永不随知识库更新被覆盖
//
// 大部分知识库查询继承自嵌入的 SQLRepository，只实现构造函数、用户数据读写和 Close。
type SQLiteRepository struct {
	*SQLRepository
	userDB *sql.DB
}

// NewSQLiteRepository 打开知识库 db，并在同目录准备 user.db 与旧版数据迁移。
func NewSQLiteRepository(dbPath string) (*SQLiteRepository, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4) // SQLite 写锁，连接数不宜多
	db.SetMaxIdleConns(4)
	// busy_timeout：避免并发读写时 "database is locked"
	if _, err := db.Exec("PRAGMA busy_timeout=3000"); err != nil {
		db.Close()
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}

	userDBPath := filepath.Join(filepath.Dir(dbPath), "user.db")
	userDB, err := openUserDB(userDBPath)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateLegacyUserData(db, userDB); err != nil {
		userDB.Close()
		db.Close()
		return nil, fmt.Errorf("迁移旧版用户数据失败：%w", err)
	}

	return &SQLiteRepository{SQLRepository: &SQLRepository{db: db}, userDB: userDB}, nil
}

// openUserDB 打开（或首次创建）独立的用户数据库。
func openUserDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if _, err := db.Exec("PRAGMA busy_timeout=3000"); err != nil {
		db.Close()
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS player_profile (
			id INTEGER PRIMARY KEY, data TEXT NOT NULL, updated_at TEXT)`,
		`CREATE TABLE IF NOT EXISTS missed_queries (
			keyword TEXT PRIMARY KEY, hit_count INTEGER DEFAULT 1, last_asked TEXT)`,
		`CREATE TABLE IF NOT EXISTS user_meta (
			key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

// sqliteTableExists 检查 SQLite 库里是否存在指定表。
func sqliteTableExists(db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n)
	return n > 0, err
}

// migrateLegacyUserData 把老版本混在 terraria.db 里的玩家存档和未命中统计一次性搬到 user.db。
// 幂等：user_meta 里打了标记就跳过；目标表已有同名记录时用 INSERT OR IGNORE / 累加命中数，不覆盖新数据。
func migrateLegacyUserData(legacyDB, userDB *sql.DB) error {
	var migrated string
	err := userDB.QueryRow("SELECT value FROM user_meta WHERE key=?", userMetaMigratedKey).Scan(&migrated)
	if err == nil && migrated == "1" {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	hasProfile, err := sqliteTableExists(legacyDB, "player_profile")
	if err != nil {
		return err
	}
	hasMisses, err := sqliteTableExists(legacyDB, "missed_queries")
	if err != nil {
		return err
	}

	tx, err := userDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if hasProfile {
		var id int
		var data, updatedAt sql.NullString
		err := legacyDB.QueryRow("SELECT id, data, COALESCE(updated_at,'') FROM player_profile WHERE id=1").Scan(&id, &data, &updatedAt)
		if err == nil && data.Valid {
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO player_profile(id, data, updated_at) VALUES(1, ?, ?)`,
				data.String, updatedAt.String); err != nil {
				return err
			}
		} else if err != nil && err != sql.ErrNoRows {
			return err
		}
	}

	if hasMisses {
		rows, err := legacyDB.Query("SELECT keyword, hit_count, COALESCE(last_asked,'') FROM missed_queries")
		if err != nil {
			return err
		}
		for rows.Next() {
			var keyword, lastAsked string
			var hitCount int
			if err := rows.Scan(&keyword, &hitCount, &lastAsked); err != nil {
				rows.Close()
				return err
			}
			if _, err := tx.Exec(
				`INSERT INTO missed_queries(keyword, hit_count, last_asked) VALUES(?, ?, ?)
				 ON CONFLICT(keyword) DO UPDATE SET
				   hit_count = missed_queries.hit_count + excluded.hit_count,
				   last_asked = MAX(missed_queries.last_asked, excluded.last_asked)`,
				keyword, hitCount, lastAsked); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO user_meta(key, value) VALUES(?, '1')`, userMetaMigratedKey); err != nil {
		return err
	}
	return tx.Commit()
}

// LoadPlayerProfile 从独立 user.db 读取玩家冒险存档（覆盖嵌入的 SQLRepository 实现）。
func (r *SQLiteRepository) LoadPlayerProfile(ctx context.Context) (*PlayerProfile, error) {
	var data string
	err := r.userDB.QueryRowContext(ctx, "SELECT data FROM player_profile WHERE id = 1").Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p PlayerProfile
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return nil, fmt.Errorf("解析玩家存档失败: %w", err)
	}
	return &p, nil
}

// SavePlayerProfile 覆盖保存玩家冒险存档到独立 user.db。
func (r *SQLiteRepository) SavePlayerProfile(ctx context.Context, profile *PlayerProfile) error {
	if profile == nil {
		profile = &PlayerProfile{}
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	_, err = r.userDB.ExecContext(ctx,
		`INSERT INTO player_profile(id, data, updated_at) VALUES(1, ?, datetime('now'))
		 ON CONFLICT(id) DO UPDATE SET data=excluded.data, updated_at=datetime('now')`,
		string(data))
	return err
}

// RecordMiss：记录未命中词条到独立 user.db。
func (r *SQLiteRepository) RecordMiss(ctx context.Context, keyword string) error {
	if keyword == "" {
		return nil
	}
	_, err := r.userDB.ExecContext(ctx,
		`INSERT INTO missed_queries(keyword,hit_count,last_asked) VALUES(?,1,datetime('now'))
		 ON CONFLICT(keyword) DO UPDATE SET hit_count=hit_count+1, last_asked=datetime('now')`, keyword)
	return err
}

// Close 同时关闭知识库与用户库连接。
func (r *SQLiteRepository) Close() error {
	err := r.userDB.Close()
	if e := r.SQLRepository.Close(); err == nil {
		err = e
	}
	return err
}

// EnsureSQLiteSchema 校验 SQLite 知识库是否可用（表齐全、非空），异常时返回描述。
// 由 main.go 在首次解压与下载更新包时调用，避免损坏的 db 跑起来后到处报错。
func EnsureSQLiteSchema(dbPath string) error {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM items").Scan(&n); err != nil {
		return fmt.Errorf("内嵌数据库缺少 items 表：%w", err)
	}
	if n == 0 {
		return fmt.Errorf("内嵌数据库 items 表为空")
	}
	return nil
}
