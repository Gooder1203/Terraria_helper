package main

import (
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"

	"Terraria_helper/internal/kb"
)

// 内嵌 SQLite 数据库（发布版用）。开发版走 TERRARIA_DSN 环境变量连 MySQL，用不到它。
//
//go:embed data/terraria.db
var embeddedDB []byte

// pendingUpdate 描述一份已下载、等待下次启动安装的知识库更新。
type pendingUpdate struct {
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	SHA256      string `json:"sha256"`
	PreparedAt  string `json:"prepared_at"`
}

// appDataDir 返回 %APPDATA%/Terraria_helper（无 APPDATA 时退回用户目录）。
func appDataDir() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("无法确定数据目录：%w", err)
		}
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	dir := filepath.Join(appData, "Terraria_helper")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("创建数据目录失败：%w", err)
	}
	return dir, nil
}

// sqliteDBPath 返回 %APPDATA%/Terraria_helper/terraria.db 的可写路径。
// 启动时先安装已下载好的待装更新，再按需解压/升级内嵌 db：
// 首次运行解压内嵌库；已有本地库时，若内嵌库版本更高（或同版本内容有更新）则先备份再替换，
// 保证「换 exe 即全部更新」；user.db / config.json / history.json 完全不受影响。
func sqliteDBPath() (string, error) {
	dir, err := appDataDir()
	if err != nil {
		return "", err
	}
	_, pendingStatErr := os.Stat(filepath.Join(dir, "pending.db"))
	hadPending := pendingStatErr == nil
	if err := applyPendingDBUpdate(dir); err != nil {
		// 更新包损坏时不阻断启动，继续用旧库
		log.Printf("待安装数据更新失败，继续使用现有数据库：%v", err)
	}
	dbPath := filepath.Join(dir, "terraria.db")
	if _, err := os.Stat(dbPath); err == nil {
		// 刚安装完待装更新时尊重用户选择，不在同一次启动里用内嵌库覆盖它
		if !hadPending {
			if err := upgradeEmbeddedDB(dir, dbPath); err != nil {
				log.Printf("内嵌数据库自动升级跳过，继续使用现有数据库：%v", err)
			}
		}
		return dbPath, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// 首次：从内嵌解压（临时文件 + rename 原子写，避免中途崩溃留下半截文件）
	tmp := dbPath + ".tmp"
	if err := os.WriteFile(tmp, embeddedDB, 0644); err != nil {
		return "", fmt.Errorf("解压内嵌数据库失败：%w", err)
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return "", fmt.Errorf("写入数据库文件失败：%w", err)
	}
	log.Printf("首次运行：已解压内嵌数据库到 %s (%d 字节)", dbPath, len(embeddedDB))
	return dbPath, nil
}

// upgradeEmbeddedDB 在 exe 内嵌 db 比本地 db 更新时自动备份替换本地库。
// 本地库被热更新到更高版本时不回退；本地文件不是有效知识库时也不擅自覆盖。
func upgradeEmbeddedDB(dir, dbPath string) error {
	localSum, err := sha256File(dbPath)
	if err != nil {
		return err
	}
	embSum := sha256.Sum256(embeddedDB)
	if strings.EqualFold(localSum, hex.EncodeToString(embSum[:])) {
		return nil // 内容一致，无需替换
	}
	if err := kb.EnsureSQLiteSchema(dbPath); err != nil {
		return fmt.Errorf("本地数据库不是有效知识库，跳过自动升级：%w", err)
	}
	localMeta, err := readDBMeta(dbPath)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "terraria.db.embedded.tmp")
	if err := os.WriteFile(tmp, embeddedDB, 0644); err != nil {
		return fmt.Errorf("写入内嵌数据库副本失败：%w", err)
	}
	defer os.Remove(tmp)
	embMeta, err := readDBMeta(tmp)
	if err != nil {
		return err
	}
	cmp := compareDBVersion(embMeta["data_version"], localMeta["data_version"])
	if cmp < 0 {
		return nil // 本地版本更高（例如刚装过热更新），不回退
	}
	if cmp == 0 && embMeta["data_version"] == "" {
		return nil // 双方都没有版本信息，不擅自替换
	}
	bakPath := filepath.Join(dir, "terraria.db.bak")
	os.Remove(bakPath) // Windows 上目标已存在时 rename 会失败
	if err := os.Rename(dbPath, bakPath); err != nil {
		return fmt.Errorf("备份现有数据库失败：%w", err)
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		os.Rename(bakPath, dbPath)
		return fmt.Errorf("替换数据库失败：%w", err)
	}
	log.Printf("内嵌数据库已自动升级：%s → %s（旧库备份为 terraria.db.bak）",
		localMeta["data_version"], embMeta["data_version"])
	return nil
}

// compareDBVersion 比较形如 2026-12-22.2 的版本号，返回 -1/0/1。
func compareDBVersion(a, b string) int {
	if a == "" {
		a = "0"
	}
	if b == "" {
		b = "0"
	}
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '-' })
	}
	pa, pb := split(a), split(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		na, ea := strconv.Atoi(sa)
		nb, eb := strconv.Atoi(sb)
		if ea == nil && eb == nil {
			if na < nb {
				return -1
			}
			if na > nb {
				return 1
			}
			continue
		}
		if sa < sb {
			return -1
		}
		if sa > sb {
			return 1
		}
	}
	return 0
}

// readDBMeta 读取 SQLite 知识库 meta 表（data_version / app_version / build_date）。
// 表不存在时返回空 map（兼容旧版 db），不视为错误。
func readDBMeta(dbPath string) (map[string]string, error) {
	meta := make(map[string]string)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return meta, err
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='meta'").Scan(&n); err != nil || n == 0 {
		return meta, err
	}
	rows, err := db.Query("SELECT key, value FROM meta")
	if err != nil {
		return meta, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return meta, err
		}
		meta[k] = v
	}
	return meta, rows.Err()
}

// sha256File 计算文件 SHA256 十六进制串。
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// applyPendingDBUpdate 在启动时安装 pending.db：校验 sha256 与 schema 后替换 terraria.db，
// 旧库留一份 terraria.db.bak 供回滚。user.db 完全不在本流程内，用户数据不受影响。
func applyPendingDBUpdate(dir string) error {
	pendingDB := filepath.Join(dir, "pending.db")
	if _, err := os.Stat(pendingDB); os.IsNotExist(err) {
		return nil
	}
	infoPath := filepath.Join(dir, "pending_update.json")
	cleanup := func() {
		os.Remove(pendingDB)
		os.Remove(infoPath)
	}
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		cleanup()
		return fmt.Errorf("读取更新描述失败：%w", err)
	}
	var info pendingUpdate
	if err := json.Unmarshal(raw, &info); err != nil || info.SHA256 == "" {
		cleanup()
		return fmt.Errorf("更新描述损坏")
	}
	sum, err := sha256File(pendingDB)
	if err != nil || sum != info.SHA256 {
		cleanup()
		return fmt.Errorf("更新包校验和不匹配，已丢弃")
	}
	if err := kb.EnsureSQLiteSchema(pendingDB); err != nil {
		cleanup()
		return fmt.Errorf("更新包不是有效知识库：%w", err)
	}
	if info.ToVersion != "" {
		meta, err := readDBMeta(pendingDB)
		if err != nil || meta["data_version"] != info.ToVersion {
			cleanup()
			return fmt.Errorf("更新包版本不符（期望 %s，实际 %s）", info.ToVersion, meta["data_version"])
		}
	}

	dbPath := filepath.Join(dir, "terraria.db")
	bakPath := filepath.Join(dir, "terraria.db.bak")
	if _, err := os.Stat(dbPath); err == nil {
		os.Remove(bakPath) // Windows 上目标已存在时 rename 会失败
		if err := os.Rename(dbPath, bakPath); err != nil {
			return fmt.Errorf("备份现有数据库失败：%w", err)
		}
	}
	if err := os.Rename(pendingDB, dbPath); err != nil {
		// 回滚备份
		if _, statErr := os.Stat(bakPath); statErr == nil {
			os.Rename(bakPath, dbPath)
		}
		return fmt.Errorf("安装新数据库失败：%w", err)
	}
	os.Remove(infoPath)
	log.Printf("数据更新已安装：%s → %s（旧库备份为 terraria.db.bak）", info.FromVersion, info.ToVersion)
	return nil
}
