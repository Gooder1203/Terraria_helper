package kb

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// LoadPlayerProfile 读取玩家冒险存档（id=1 单行 JSON）；还没填写过时返回 (nil, nil)。
// MySQL 开发模式读主库；发布版由 SQLiteRepository 覆盖为读独立 user.db。
func (r *MySQLRepository) LoadPlayerProfile(ctx context.Context) (*PlayerProfile, error) {
	var data string
	err := r.db.QueryRowContext(ctx, "SELECT data FROM player_profile WHERE id = 1").Scan(&data)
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

// SavePlayerProfile 覆盖保存玩家冒险存档（id=1 单行 JSON）。
func (r *MySQLRepository) SavePlayerProfile(ctx context.Context, profile *PlayerProfile) error {
	if profile == nil {
		profile = &PlayerProfile{}
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx,
		"INSERT INTO player_profile(id, data) VALUES(1, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
		string(data))
	return err
}

// ListProgressBosses 查可能用于推进路线解析的 NPC（原版/灾厄首领及 boss Part）。
// 只取解析路线所需的小字段，按 id 升序返回，供服务层按中文名挑选最合适的一条作为路线节点。
func (r *SQLRepository) ListProgressBosses(ctx context.Context) ([]NPC, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id, source, COALESCE(source_id,''), name, COALESCE(name_zh,''), COALESCE(type,''), "+
			"COALESCE(stage,''), COALESCE(image_url,'') FROM npcs "+
			"WHERE LOWER(COALESCE(type,'')) LIKE '%boss%' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []NPC
	for rows.Next() {
		var n NPC
		if err := rows.Scan(&n.ID, &n.Source, &n.SourceID, &n.Name, &n.NameZH, &n.Type, &n.Stage, &n.ImageURL); err != nil {
			return nil, err
		}
		list = append(list, n)
	}
	return list, rows.Err()
}
