package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 构造一份带 meta 版本信息的最小知识库文件，返回其 SHA256。
func makeTestKnowledgeDB(t *testing.T, path, dataVersion string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`INSERT INTO items(id, name) VALUES(1, 'Zenith')`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO meta(key,value) VALUES('data_version',?)`, dataVersion); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	sum, err := sha256File(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"2026-12-22", "2026-12-21", true},
		{"2026-12-21", "2026-12-21", false},
		{"2026-12-20", "2026-12-21", false},
		{"2026-12-22", "", true},
		{"", "2026-12-21", false},
		{"0.2.0", "0.1.0", true},
		{"0.1.10", "0.1.9", true},
		{"0.2.0", "0.2.0", false},
		{"0.1.0", "0.2.0", false},
	}
	for _, c := range cases {
		if got := versionNewer(c.candidate, c.current); got != c.want {
			t.Errorf("versionNewer(%q,%q) = %v, want %v", c.candidate, c.current, got, c.want)
		}
	}
}

func TestFetchUpdateManifest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte(`{"data_version":"2026-12-22","db_url":"https://example.com/db","db_sha256":"abc"}`))
		case "/bad":
			w.Write([]byte(`not json`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m, err := fetchUpdateManifest(srv.URL+"/ok", srv.Client())
	if err != nil || m.DataVersion != "2026-12-22" {
		t.Fatalf("正常清单失败：m=%+v err=%v", m, err)
	}
	if _, err := fetchUpdateManifest(srv.URL+"/bad", srv.Client()); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	if _, err := fetchUpdateManifest(srv.URL+"/missing", srv.Client()); err == nil {
		t.Fatal("404 应报错")
	}
	if _, err := fetchUpdateManifest("ftp://example.com/x.json", srv.Client()); err == nil {
		t.Fatal("非 http/https 应报错")
	}
}

// 端到端：检查 → 下载暂存 → 重启安装；确认 user.db 存档不受影响、旧库留备份。
func TestDataUpdateEndToEnd(t *testing.T) {
	dir := t.TempDir()
	oldSum := makeTestKnowledgeDB(t, filepath.Join(dir, "terraria.db"), "2026-12-01")
	newDBPath := filepath.Join(t.TempDir(), "new.db")
	newSum := makeTestKnowledgeDB(t, newDBPath, "2026-12-22")

	// 预置用户数据，验证更新流程绝不触碰 user.db
	userDB, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec(`CREATE TABLE player_profile (id INTEGER PRIMARY KEY, data TEXT NOT NULL, updated_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec(`INSERT INTO player_profile(id,data,updated_at) VALUES(1,'{"Difficulty":"death"}','2026-12-01')`); err != nil {
		t.Fatal(err)
	}
	userDB.Close()

	var manifest UpdateManifest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update.json":
			json.NewEncoder(w).Encode(manifest)
		case "/terraria.db":
			http.ServeFile(w, r, newDBPath)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	manifest = UpdateManifest{
		DataVersion: "2026-12-22",
		ReleaseDate: "2026-12-22",
		DBURL:       srv.URL + "/terraria.db",
		DBSHA256:    newSum,
		Notes:       "新增法狗物品",
	}
	c := newUpdateController(dir, srv.URL+"/update.json")

	info := c.Check()
	if !info.HasDataUpdate || info.LatestDataVersion != "2026-12-22" || info.CurrentDataVersion != "2026-12-01" {
		t.Fatalf("检查结果不符：%+v", info)
	}
	if msg := c.ApplyDataUpdate(); msg == "" || !c.info.PendingRestart {
		t.Fatalf("暂存更新失败：%q", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.db")); err != nil {
		t.Fatalf("缺少 pending.db：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending_update.json")); err != nil {
		t.Fatalf("缺少 pending_update.json：%v", err)
	}

	// 模拟下次启动
	if err := applyPendingDBUpdate(dir); err != nil {
		t.Fatal(err)
	}
	meta, err := readDBMeta(filepath.Join(dir, "terraria.db"))
	if err != nil || meta["data_version"] != "2026-12-22" {
		t.Fatalf("新库未生效：meta=%v err=%v", meta, err)
	}
	bakSum, err := sha256File(filepath.Join(dir, "terraria.db.bak"))
	if err != nil || bakSum != oldSum {
		t.Fatalf("旧库备份不符：bak=%s old=%s err=%v", bakSum, oldSum, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.db")); !os.IsNotExist(err) {
		t.Fatal("pending.db 未清理")
	}
	// user.db 存档仍在
	userDB, err = sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()
	var data string
	if err := userDB.QueryRow("SELECT data FROM player_profile WHERE id=1").Scan(&data); err != nil || data != `{"Difficulty":"death"}` {
		t.Fatalf("用户存档丢失或被改动：data=%q err=%v", data, err)
	}
}

func TestDataUpdateRejectsBadChecksum(t *testing.T) {
	dir := t.TempDir()
	makeTestKnowledgeDB(t, filepath.Join(dir, "terraria.db"), "2026-12-01")
	newDBPath := filepath.Join(t.TempDir(), "new.db")
	makeTestKnowledgeDB(t, newDBPath, "2026-12-22")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/update.json" {
			fmt.Fprintf(w, `{"data_version":"2026-12-22","db_url":"%s/terraria.db","db_sha256":"%064d"}`, "http://"+r.Host, 0)
			return
		}
		http.ServeFile(w, r, newDBPath)
	}))
	defer srv.Close()

	c := newUpdateController(dir, srv.URL+"/update.json")
	c.Check()
	msg := c.ApplyDataUpdate()
	if msg == "" || !strings.Contains(msg, "校验失败") {
		t.Fatalf("错误校验和应被拒绝：%q", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.db")); !os.IsNotExist(err) {
		t.Fatal("校验失败后不应留下 pending.db")
	}
}

func TestApplyPendingDBUpdateRejectsCorrupt(t *testing.T) {
	dir := t.TempDir()
	oldSum := makeTestKnowledgeDB(t, filepath.Join(dir, "terraria.db"), "2026-12-01")
	makeTestKnowledgeDB(t, filepath.Join(dir, "pending.db"), "2026-12-22")
	raw, _ := json.Marshal(pendingUpdate{FromVersion: "2026-12-01", ToVersion: "2026-12-22", SHA256: "deadbeef"})
	os.WriteFile(filepath.Join(dir, "pending_update.json"), raw, 0600)

	if err := applyPendingDBUpdate(dir); err == nil {
		t.Fatal("损坏的 pending.db 应报错")
	}
	sum, err := sha256File(filepath.Join(dir, "terraria.db"))
	if err != nil || sum != oldSum {
		t.Fatal("损坏更新不应破坏现有数据库")
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.db")); !os.IsNotExist(err) {
		t.Fatal("损坏更新未清理")
	}
}

func TestCheckOfflineSilent(t *testing.T) {
	dir := t.TempDir()
	makeTestKnowledgeDB(t, filepath.Join(dir, "terraria.db"), "2026-12-01")
	c := newUpdateController(dir, "")
	info := c.Check()
	if info.CurrentDataVersion != "2026-12-01" || info.HasDataUpdate || info.Status != "未设置更新源" {
		t.Fatalf("未配置更新源时状态不符：%+v", info)
	}
}

func TestResolveAndSetUpdateSource(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("TERRARIA_UPDATE_URL", "")
	dir := filepath.Join(tmp, "Terraria_helper")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	makeTestKnowledgeDB(t, filepath.Join(dir, "terraria.db"), "2026-12-01")

	c := newUpdateController(dir, "")
	if msg := c.SetUpdateSource("https://example.com/update.json"); msg != "更新源已保存" {
		t.Fatalf("保存更新源失败：%q", msg)
	}
	if got := resolveUpdateURL(); got != "https://example.com/update.json" {
		t.Fatalf("读取更新源失败：%q", got)
	}
	// 保存模型配置时不应清空更新源
	svc := NewAssistantService(nil, nil)
	if msg := svc.SetAPISettings(APIConfig{TextModel: "deepseek-v4-flash"}); msg != "配置已保存" {
		t.Fatalf("保存模型配置失败：%q", msg)
	}
	if got := resolveUpdateURL(); got != "https://example.com/update.json" {
		t.Fatalf("保存模型配置后更新源丢失：%q", got)
	}
}

