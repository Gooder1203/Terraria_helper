package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"Terraria_helper/internal/kb"
)

// appVersion 应用版本号，与 build/windows/info.json 的 product_version 保持一致。
const appVersion = "0.2.0"

// 内置更新清单地址：Gitee 公开仓库 raw 直链（国内访问稳定，无需登录）。
// 留空时不会主动联网；用户可在设置面板填更新源，开发期也可用 TERRARIA_UPDATE_URL 覆盖。
const defaultUpdateManifestURL = "https://gitee.com/gooder1203/terraria-helper-update/raw/master/update.json"

const (
	maxUpdateDBBytes    = 200 << 20     // 单次下载数据库上限 200MB
	updateCheckInterval = 6 * time.Hour // 后台轮询间隔
)

// UpdateManifest 发布端托管的 update.json 结构。
// data_version 建议用 YYYY-MM-DD（与导出脚本 DATA_VERSION 一致），字典序即时间序。
type UpdateManifest struct {
	DataVersion  string `json:"data_version"`
	ReleaseDate  string `json:"release_date"`
	DBURL        string `json:"db_url"`
	DBSHA256     string `json:"db_sha256"` // 新 db 文件的 SHA256 十六进制串
	AppVersion   string `json:"app_version"`
	InstallerURL string `json:"installer_url"`
	Notes        string `json:"notes"`
}

// UpdateInfoDTO 前端设置面板展示用的更新状态（Wails 绑定用导出字段）。
type UpdateInfoDTO struct {
	CurrentDataVersion string
	AppVersion         string
	ManifestURL        string
	HasDataUpdate      bool
	LatestDataVersion  string
	ReleaseDate        string
	Notes              string
	HasAppUpdate       bool
	LatestAppVersion   string
	InstallerURL       string
	PendingRestart     bool
	Status             string
	CheckedAt          string
}

// updateController 管理更新检查、下载暂存与更新源配置，可独立单测。
type updateController struct {
	mu          sync.Mutex
	dir         string
	dbPath      string
	manifestURL string
	client      *http.Client
	download    *http.Client
	manifest    UpdateManifest
	info        UpdateInfoDTO
}

// resolveUpdateURL 按优先级确定更新清单地址：环境变量 > config.json > 内置默认地址。
func resolveUpdateURL() string {
	if u := strings.TrimSpace(os.Getenv("TERRARIA_UPDATE_URL")); u != "" {
		return u
	}
	if cfg, err := loadAPIConfig(); err == nil && strings.TrimSpace(cfg.UpdateURL) != "" {
		return strings.TrimSpace(cfg.UpdateURL)
	}
	return defaultUpdateManifestURL
}

func newUpdateController(dir, manifestURL string) *updateController {
	c := &updateController{
		dir:         dir,
		dbPath:      filepath.Join(dir, "terraria.db"),
		manifestURL: strings.TrimSpace(manifestURL),
		client:      &http.Client{Timeout: 15 * time.Second},
		download:    &http.Client{Timeout: 120 * time.Second},
	}
	c.info = UpdateInfoDTO{AppVersion: appVersion, ManifestURL: c.manifestURL}
	if meta, err := readDBMeta(c.dbPath); err == nil {
		c.info.CurrentDataVersion = meta["data_version"]
	}
	if isPendingDB(dir) {
		c.info.PendingRestart = true
		c.info.Status = "新数据已下载，关闭并重新打开应用后生效"
	}
	return c
}

func isPendingDB(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "pending.db"))
	return err == nil
}

func isHTTPURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	return strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://")
}

// versionNewer 比较版本号：按 . - _ 分段，全数字段比数值，其余比字符串。
// 同时兼容 "2026-12-22" 与 "0.2.0" 两种格式。
func versionNewer(candidate, current string) bool {
	candidate = strings.TrimSpace(candidate)
	current = strings.TrimSpace(current)
	if candidate == "" {
		return false
	}
	if current == "" {
		return true
	}
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	}
	pa, pb := split(candidate), split(current)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		sa, sb := "", ""
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		ia, ea := strconv.Atoi(sa)
		ib, eb := strconv.Atoi(sb)
		if ea == nil && eb == nil {
			if ia != ib {
				return ia > ib
			}
			continue
		}
		if sa != sb {
			return sa > sb
		}
	}
	return false
}

// fetchUpdateManifest 拉取并校验 update.json。
func fetchUpdateManifest(url string, client *http.Client) (UpdateManifest, error) {
	var m UpdateManifest
	if !isHTTPURL(url) {
		return m, fmt.Errorf("更新源地址不是 http/https")
	}
	resp, err := client.Get(url)
	if err != nil {
		return m, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return m, fmt.Errorf("更新清单格式错误：%w", err)
	}
	if strings.TrimSpace(m.DataVersion) == "" && strings.TrimSpace(m.DBURL) == "" {
		return m, fmt.Errorf("更新清单为空")
	}
	return m, nil
}

// CachedInfo 返回最近一次检查的缓存状态，不联网；设置页打开时用它显示当前版本。
func (c *updateController) CachedInfo() UpdateInfoDTO {
	c.mu.Lock()
	defer c.mu.Unlock()
	info := c.info
	info.AppVersion = appVersion
	if meta, err := readDBMeta(c.dbPath); err == nil {
		info.CurrentDataVersion = meta["data_version"]
	}
	return info
}

// Check 同步检查一次更新并刷新缓存状态；离线或地址为空都静默降级，不阻塞使用。
func (c *updateController) Check() UpdateInfoDTO {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkLocked()
}

func (c *updateController) checkLocked() UpdateInfoDTO {
	c.info.AppVersion = appVersion
	c.info.ManifestURL = c.manifestURL
	if meta, err := readDBMeta(c.dbPath); err == nil {
		c.info.CurrentDataVersion = meta["data_version"]
	}
	c.info.HasDataUpdate = false
	c.info.HasAppUpdate = false
	c.info.LatestDataVersion = ""
	c.info.ReleaseDate = ""
	c.info.Notes = ""
	c.info.LatestAppVersion = ""
	c.info.InstallerURL = ""

	if c.manifestURL == "" {
		c.info.Status = "未设置更新源"
		return c.info
	}
	m, err := fetchUpdateManifest(c.manifestURL, c.client)
	if err != nil {
		c.info.Status = "检查更新失败（不影响离线使用）"
		return c.info
	}
	c.manifest = m
	if versionNewer(m.DataVersion, c.info.CurrentDataVersion) {
		c.info.HasDataUpdate = true
		c.info.LatestDataVersion = m.DataVersion
		c.info.ReleaseDate = m.ReleaseDate
		c.info.Notes = m.Notes
		c.info.Status = fmt.Sprintf("发现新数据：%s（当前 %s）", m.DataVersion, c.info.CurrentDataVersion)
	} else if !c.info.PendingRestart {
		c.info.Status = "当前已是最新数据"
	}
	if versionNewer(m.AppVersion, c.info.AppVersion) {
		c.info.HasAppUpdate = true
		c.info.LatestAppVersion = m.AppVersion
		c.info.InstallerURL = m.InstallerURL
	}
	c.info.CheckedAt = time.Now().Format("2006-01-02 15:04:05")
	return c.info
}

// ApplyDataUpdate 下载新 db 并校验、暂存为 pending.db，下次启动由 applyPendingDBUpdate 安装。
// 不直接覆盖正在使用的 db，避免 Windows 文件占用与读写竞态。
func (c *updateController) ApplyDataUpdate() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	if isPendingDB(c.dir) {
		return "新数据已下载，关闭并重新打开应用后生效"
	}
	if c.manifestURL == "" {
		return "未设置更新源，无法检查更新"
	}
	if meta, err := readDBMeta(c.dbPath); err == nil {
		c.info.CurrentDataVersion = meta["data_version"]
	}
	// 清单过期时重新拉一次
	if c.manifest.DataVersion == "" || !versionNewer(c.manifest.DataVersion, c.info.CurrentDataVersion) {
		m, err := fetchUpdateManifest(c.manifestURL, c.client)
		if err != nil {
			return "获取更新信息失败，请检查网络后重试"
		}
		c.manifest = m
	}
	m := c.manifest
	if !versionNewer(m.DataVersion, c.info.CurrentDataVersion) {
		return "当前已是最新数据"
	}
	if !isHTTPURL(m.DBURL) || len(m.DBSHA256) != 64 {
		return "更新清单缺少有效的数据库地址或校验和"
	}

	tmp := filepath.Join(c.dir, "terraria.db.pending.tmp")
	defer os.Remove(tmp)
	if err := c.downloadFile(m.DBURL, tmp); err != nil {
		return "下载新数据失败：" + err.Error()
	}
	sum, err := sha256File(tmp)
	if err != nil || sum != strings.ToLower(strings.TrimSpace(m.DBSHA256)) {
		return "下载文件校验失败，已放弃本次更新"
	}
	if err := kb.EnsureSQLiteSchema(tmp); err != nil {
		return "下载文件不是有效知识库：" + err.Error()
	}
	meta, err := readDBMeta(tmp)
	if err != nil || meta["data_version"] != m.DataVersion {
		return "下载数据版本不符，已放弃本次更新"
	}

	pendingInfo := pendingUpdate{
		FromVersion: c.info.CurrentDataVersion,
		ToVersion:   m.DataVersion,
		SHA256:      sum,
		PreparedAt:  time.Now().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(pendingInfo, "", "  ")
	if err != nil {
		return "准备更新信息失败"
	}
	infoTmp := filepath.Join(c.dir, "pending_update.json.tmp")
	if err := os.WriteFile(infoTmp, raw, 0600); err != nil {
		return "写入更新信息失败"
	}
	pendingDB := filepath.Join(c.dir, "pending.db")
	os.Remove(pendingDB)
	if err := os.Rename(tmp, pendingDB); err != nil {
		os.Remove(infoTmp)
		return "暂存新数据失败：" + err.Error()
	}
	if err := os.Rename(infoTmp, filepath.Join(c.dir, "pending_update.json")); err != nil {
		os.Remove(pendingDB)
		return "保存更新描述失败：" + err.Error()
	}
	c.info.PendingRestart = true
	c.info.Status = "新数据已下载，关闭并重新打开应用后生效"
	return c.info.Status
}

func (c *updateController) downloadFile(url, dst string) error {
	resp, err := c.download.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxUpdateDBBytes+1))
	if err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if n > maxUpdateDBBytes {
		return fmt.Errorf("文件超过 200MB 上限")
	}
	return nil
}

// SetUpdateSource 保存/清空自定义更新源地址到 config.json。
func (c *updateController) SetUpdateSource(url string) string {
	url = strings.TrimSpace(url)
	cfg, err := loadAPIConfig()
	if err != nil {
		return "读取配置失败：" + err.Error()
	}
	cfg.UpdateURL = url
	if err := saveAPIConfig(cfg); err != nil {
		return "保存失败：" + err.Error()
	}
	c.mu.Lock()
	c.manifestURL = url
	c.info.ManifestURL = url
	c.manifest = UpdateManifest{}
	c.mu.Unlock()
	if url == "" {
		return "已清空更新源"
	}
	return "更新源已保存"
}

// StartAutoCheck 启动后延迟 3 秒检查一次，之后每隔 6 小时检查；发现新数据时回调通知前端。
func (c *updateController) StartAutoCheck(onAvailable func(UpdateInfoDTO)) {
	if c.manifestURL == "" {
		return
	}
	go func() {
		time.Sleep(3 * time.Second)
		check := func() {
			info := c.Check()
			if info.HasDataUpdate && onAvailable != nil {
				onAvailable(info)
			}
		}
		check()
		ticker := time.NewTicker(updateCheckInterval)
		defer ticker.Stop()
		for range ticker.C {
			check()
		}
	}()
}

// ---- Wails 绑定方法：挂到 AssistantService 上 ----

func (a *AssistantService) GetUpdateInfo() UpdateInfoDTO {
	if a.updater == nil {
		return UpdateInfoDTO{AppVersion: appVersion}
	}
	return a.updater.CachedInfo()
}

func (a *AssistantService) CheckForUpdates() UpdateInfoDTO {
	if a.updater == nil {
		return UpdateInfoDTO{AppVersion: appVersion, Status: "发布版才支持自动更新检查"}
	}
	return a.updater.Check()
}

func (a *AssistantService) ApplyDataUpdate() string {
	if a.updater == nil {
		return "发布版才支持自动更新数据"
	}
	return a.updater.ApplyDataUpdate()
}

func (a *AssistantService) SetUpdateSource(url string) string {
	if a.updater == nil {
		return "发布版才支持配置更新源"
	}
	return a.updater.SetUpdateSource(url)
}

func (a *AssistantService) startUpdateChecker() {
	if a.updater == nil {
		return
	}
	a.updater.StartAutoCheck(func(info UpdateInfoDTO) {
		if a.emit != nil {
			a.emit("update:available", info)
		} else {
			log.Printf("发现数据更新：%s", info.LatestDataVersion)
		}
	})
}
