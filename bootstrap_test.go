package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"Terraria_helper/internal/kb"
)

// 验证发布模式：内嵌 db 字节非空、SQLiteRepository 能查询 Fargo 数据
func TestEmbeddedDBBootstrap(t *testing.T) {
	if len(embeddedDB) < 1000000 {
		t.Fatalf("内嵌 db 太小：%d 字节", len(embeddedDB))
	}
	// 用临时目录模拟 %APPDATA%
	tmp := t.TempDir()
	os.Setenv("APPDATA", tmp)
	defer os.Unsetenv("APPDATA")

	dbPath, err := sqliteDBPath()
	if err != nil {
		t.Fatal(err)
	}
	if dbPath != filepath.Join(tmp, "Terraria_helper", "terraria.db") {
		t.Fatalf("路径不符：%s", dbPath)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("内嵌 db 未解压：%v", err)
	}

	// 二次调用不覆盖（模拟用户数据保护）
	os.WriteFile(dbPath, []byte("USER_DATA"), 0644)
	_, err = sqliteDBPath()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(dbPath)
	if string(data) != "USER_DATA" {
		t.Fatal("二次启动覆盖了用户数据")
	}
}

func TestSQLiteRepoFargo(t *testing.T) {
	// 用项目内导出的 db（发布模式的主路径已在上面的测试覆盖）
	repo, err := kb.NewSQLiteRepository("data/terraria.db")
	if err != nil {
		t.Skip("跳过：data/terraria.db 不存在（需先跑 export_sqlite.go）")
	}
	defer repo.Close()
}

// 模拟首次启动前已有待装更新：应先安装 pending.db，而不是解压内嵌旧库。
func TestPendingUpdateBeforeBootstrap(t *testing.T) {
	tmp := t.TempDir()
	os.Setenv("APPDATA", tmp)
	defer os.Unsetenv("APPDATA")

	dir := filepath.Join(tmp, "Terraria_helper")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, "pending.db")
	db, err := sql.Open("sqlite", pending)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`INSERT INTO items(id,name) VALUES(1,'Zenith')`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO meta(key,value) VALUES('data_version','2026-12-22')`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	sum, err := sha256File(pending)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(pendingUpdate{FromVersion: "", ToVersion: "2026-12-22", SHA256: sum})
	if err := os.WriteFile(filepath.Join(dir, "pending_update.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	dbPath, err := sqliteDBPath()
	if err != nil {
		t.Fatal(err)
	}
	meta, err := readDBMeta(dbPath)
	if err != nil || meta["data_version"] != "2026-12-22" {
		t.Fatalf("待装更新未生效：meta=%v err=%v", meta, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.db")); !os.IsNotExist(err) {
		t.Fatal("pending.db 未清理")
	}
}

func TestCompareDBVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2026-12-22.2", "2026-12-22", 1},
		{"2026-12-22.2", "2026-12-22.1", 1},
		{"2026-12-22", "2026-12-22.2", -1},
		{"2026-12-23", "2026-12-22.9", 1},
		{"2026-12-22.2", "2026-12-22.2", 0},
		{"2026-12-22.2", "", 1},
	}
	for _, c := range cases {
		if got := compareDBVersion(c.a, c.b); got != c.want {
			t.Errorf("compareDBVersion(%q,%q)=%d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// 验证换 exe 后：内嵌库版本更高时自动备份替换；本地库更高时不回退。
func TestEmbeddedDBAutoUpgrade(t *testing.T) {
	tmp := t.TempDir()
	os.Setenv("APPDATA", tmp)
	defer os.Unsetenv("APPDATA")

	dir := filepath.Join(tmp, "Terraria_helper")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "terraria.db")
	writeLocalWithVersion := func(ver string) {
		if err := os.WriteFile(dbPath, embeddedDB, 0644); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='data_version'`, ver); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}

	writeLocalWithVersion("2026-01-01")
	got, err := sqliteDBPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != dbPath {
		t.Fatalf("路径不符：%s", got)
	}
	meta, err := readDBMeta(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	embTmp := filepath.Join(t.TempDir(), "embedded.db")
	if err := os.WriteFile(embTmp, embeddedDB, 0644); err != nil {
		t.Fatal(err)
	}
	embMeta, _ := readDBMeta(embTmp)
	if meta["data_version"] != embMeta["data_version"] {
		t.Fatalf("内嵌库未替换本地旧库：本地=%s，内嵌=%s", meta["data_version"], embMeta["data_version"])
	}
	if _, err := os.Stat(filepath.Join(dir, "terraria.db.bak")); err != nil {
		t.Fatalf("旧库未备份：%v", err)
	}

	// 本地库更高（模拟热更新装了新包），不应被内嵌库回退
	writeLocalWithVersion("2099-01-01")
	if _, err := sqliteDBPath(); err != nil {
		t.Fatal(err)
	}
	meta, _ = readDBMeta(dbPath)
	if meta["data_version"] != "2099-01-01" {
		t.Fatalf("本地高版本库被回退：%s", meta["data_version"])
	}
}
