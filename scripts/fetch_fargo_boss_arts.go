// fetch_fargo_boss_arts.go —— 抓法狗(Fargo's Mods)永恒模式里原版Boss的造型变体图，
// 建 source='fargo' 的 NPC 记录存变体样图。图下载到 frontend/public/npcs/，image_url 存本地路径。
//
// 数据源：fargosmods.wiki.gg 的 "(Eternity Mode)" Boss 页，infobox 的 imagealt 字段
// 就是变体造型图（如 [[File:Moon Lord (Eternity Mode).webp]]）。
//
// 幂等：ON DUPLICATE KEY UPDATE（source,source_id 唯一键）；图片已存在则跳过下载。
//
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_fargo_boss_arts.go
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	apiURL   = "https://fargosmods.wiki.gg/api.php"
	ua       = "TerrariaHelper/0.6 (personal study project; contact: local)"
	outDir   = "frontend/public/npcs"
	imgLocal = "/npcs/"
)

// Boss 英文页面名（去掉 "(Eternity Mode)" 后缀）→ 中文名
var bossNames = map[string]string{
	"Moon Lord":         "月亮领主",
	"Skeletron":         "骷髅王",
	"King Slime":        "史莱姆王",
	"The Twins":         "双子魔眼",
	"Queen Bee":         "蜂后",
	"Vortex Pillar":     "漩涡柱",
	"Lunatic Cultist":   "拜月教邪教徒",
	"Brain of Cthulhu":  "克苏鲁之脑",
	"The Destroyer":     "机械毁灭者",
	"Wall of Flesh":     "血肉之墙",
	"Empress of Light":  "光之女皇",
	"Queen Slime":       "史莱姆皇后",
	"Dungeon Guardian":  "地牢守护者",
	"Deerclops":         "鹿角怪",
	"Betsy":             "贝希",
	"Plantera":          "世纪之花",
	"Skeletron Prime":   "机械骷髅王",
	"Golem":             "石巨人",
	"Eater of Worlds":   "克苏鲁之胃",
	"Nebula Pillar":     "星云柱",
	"Duke Fishron":      "猪龙鱼公爵",
	"Eye of Cthulhu":    "克苏鲁之眼",
	"Solar Pillar":      "日光柱",
	"Stardust Pillar":   "星尘柱",
	"Desert Scourge":    "沙漠灾厄",
}

var (
	reImageAlt  = regexp.MustCompile(`(?m)^\s*\|\s*imagealt\s*=\s*\[\[File:([^\]|]+)`)
	reImageAlt2 = regexp.MustCompile(`(?m)^\s*\|\s*imagealt\s*=\s*([^\n|]+)`)
	reImageMain = regexp.MustCompile(`(?m)^\s*\|\s*image\s*=\s*([^\n|]+)`)
	reFileAny   = regexp.MustCompile(`\[\[File:([^\]|]+)`)
	reSlug      = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
)

// 这几个 Boss 的 image 字段是部件/召唤物（Head/Creeper/Probe/Cannon/Leaf/Servant/Spazmatism），
// imagealt 才是本体完整造型 → 强制用 imagealt。其余 Boss 的 image 就是本体，优先用 image。
var preferAlt = map[string]bool{
	"The Twins": true, "Brain of Cthulhu": true, "The Destroyer": true,
	"Plantera": true, "Skeletron Prime": true, "Eye of Cthulhu": true,
}

// extractVariantImage(wt, baseName) 从 Boss 页 wikitext 提取造型变体图文件名。
func extractVariantImage(wt, baseName string) string {
	imgAlt := ""
	lines := strings.Split(wt, "\n")
	for i, ln := range lines {
		if strings.Contains(ln, "| imagealt") || strings.Contains(ln, "|imagealt") {
			chunk := ln
			for j := i + 1; j < len(lines) && j <= i+3; j++ {
				chunk += "\n" + lines[j]
			}
			if m := reFileAny.FindStringSubmatch(chunk); len(m) >= 2 {
				imgAlt = strings.TrimSpace(m[1])
			} else if m := reImageAlt2.FindStringSubmatch(ln); len(m) >= 2 {
				f := strings.TrimSpace(m[1])
				if f != "" && !strings.Contains(f, "{{") && !strings.Contains(f, "<") && !strings.Contains(f, "[[") {
					imgAlt = f
				}
			}
			break
		}
	}
	imgMain := ""
	if m := reImageMain.FindStringSubmatch(wt); len(m) >= 2 {
		f := strings.TrimSpace(m[1])
		if f != "" && !strings.Contains(f, "{{") && !strings.Contains(f, "[[") {
			imgMain = strings.TrimPrefix(strings.TrimSuffix(f, "]]"), "[[File:")
		}
	}
	if preferAlt[baseName] && imgAlt != "" {
		return imgAlt
	}
	if imgMain != "" {
		return imgMain
	}
	if imgAlt != "" {
		return imgAlt
	}
	if m := reFileAny.FindStringSubmatch(wt); len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

type bossArt struct {
	Page     string
	BaseName string
	NameZH   string
	File     string
	RealURL  string
	Local    string
}

func apiGet(client *http.Client, params url.Values) ([]byte, error) {
	params.Set("format", "json")
	params.Set("formatversion", "2")
	req, _ := http.NewRequest("GET", apiURL+"?"+params.Encode(), nil)
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func main() {
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// 1. 搜索所有 (Eternity Mode) 页
	v := url.Values{}
	v.Set("action", "query")
	v.Set("list", "search")
	v.Set("srsearch", `intitle:"(Eternity Mode)"`)
	v.Set("srlimit", "50")
	b, err := apiGet(&http.Client{Timeout: 30 * time.Second}, v)
	if err != nil {
		log.Fatal(err)
	}
	var sr struct {
		Query struct {
			Search []struct {
				Title string `json:"title"`
			} `json:"search"`
		} `json:"query"`
	}
	if json.Unmarshal(b, &sr) != nil {
		log.Fatal("搜索页解析失败")
	}

	client := &http.Client{Timeout: 30 * time.Second}
	var arts []bossArt
	for _, hit := range sr.Query.Search {
		title := hit.Title
		if !strings.HasSuffix(title, " (Eternity Mode)") {
			continue // 跳过总览/General/Enemy 页
		}
		base := strings.TrimSuffix(title, " (Eternity Mode)")
		zh, ok := bossNames[base]
		if !ok {
			fmt.Printf("  [跳过-无中文映射] %s\n", base)
			continue
		}
		// 2. 抓 wikitext 的 imagealt
		p := url.Values{}
		p.Set("action", "parse")
		p.Set("page", title)
		p.Set("prop", "wikitext")
		pb, err := apiGet(client, p)
		if err != nil {
			log.Printf("  [parse失败] %s: %v", title, err)
			continue
		}
		var pr struct {
			Parse struct {
				Wikitext string `json:"wikitext"`
			} `json:"parse"`
		}
		if json.Unmarshal(pb, &pr) != nil || pr.Parse.Wikitext == "" {
			log.Printf("  [无wikitext] %s", title)
			continue
		}
		file := extractVariantImage(pr.Parse.Wikitext, base)
		if file == "" {
			log.Printf("  [无imagealt] %s", title)
			continue
		}
		arts = append(arts, bossArt{Page: title, BaseName: base, NameZH: zh, File: file})
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("找到 %d 个 Boss 变体造型图\n", len(arts))

	// 3. imageinfo 拿真实 URL（批量）
	for i := range arts {
		v := url.Values{}
		v.Set("action", "query")
		v.Set("titles", "File:"+arts[i].File)
		v.Set("prop", "imageinfo")
		v.Set("iiprop", "url")
		v.Set("iiurlwidth", "120")
		b, err := apiGet(client, v)
		if err != nil {
			continue
		}
		var r struct {
			Query struct {
				Pages []struct {
					ImageInfo []struct {
						ThumbURL string `json:"thumburl"`
						URL      string `json:"url"`
					} `json:"imageinfo"`
				} `json:"pages"`
			} `json:"query"`
		}
		if json.Unmarshal(b, &r) == nil {
			for _, pg := range r.Query.Pages {
				if len(pg.ImageInfo) > 0 {
					if pg.ImageInfo[0].ThumbURL != "" {
						arts[i].RealURL = pg.ImageInfo[0].ThumbURL
					} else {
						arts[i].RealURL = pg.ImageInfo[0].URL
					}
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	// 4. 下载到本地
	os.MkdirAll(outDir, 0755)
	for i := range arts {
		if arts[i].RealURL == "" {
			log.Printf("  [无URL] %s", arts[i].BaseName)
			continue
		}
		u, err := url.Parse(arts[i].RealURL)
		if err != nil {
			continue
		}
		base := path.Base(u.Path)
		ext := strings.ToLower(path.Ext(base))
		if ext != ".png" && ext != ".gif" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
			ext = ".png"
		}
		stem := reSlug.ReplaceAllString(strings.TrimSuffix(base, path.Ext(base)), "_")
		if len(stem) > 50 {
			stem = stem[:50]
		}
		local := fmt.Sprintf("fargo_%s%s", stem, ext)
		outPath := filepath.Join(outDir, local)
		if st, e := os.Stat(outPath); e != nil || st.Size() == 0 {
			req, _ := http.NewRequest(http.MethodGet, arts[i].RealURL, nil)
			req.Header.Set("User-Agent", ua)
			req.Header.Set("Referer", "https://fargosmods.wiki.gg/")
			req.Header.Set("Accept", "image/avif,image/webp,image/png,image/gif,image/*,*/*;q=0.8")
			resp, e := client.Do(req)
			if e == nil {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				ct := resp.Header.Get("Content-Type")
				if resp.StatusCode == http.StatusOK && strings.HasPrefix(ct, "image/") && len(body) > 100 {
					os.WriteFile(outPath, body, 0644)
				}
			}
		}
		if st, e := os.Stat(outPath); e == nil && st.Size() > 0 {
			arts[i].Local = imgLocal + local
		}
		time.Sleep(200 * time.Millisecond)
	}

	// 5. 建 source='fargo' 的 NPC 记录
	stmt, err := db.Prepare(`INSERT INTO npcs
		(source,source_id,name,name_zh,type,environment,stage,source_url,image_url)
		VALUES ('fargo',?,?,?,'Boss','','',?,?)
		ON DUPLICATE KEY UPDATE name=VALUES(name),name_zh=VALUES(name_zh),
		type=VALUES(type),image_url=VALUES(image_url),source_url=VALUES(source_url)`)
	if err != nil {
		log.Fatal(err)
	}
	defer stmt.Close()
	ok := 0
	for _, a := range arts {
		if a.Local == "" {
			log.Printf("  [未下载,跳过入库] %s", a.BaseName)
			continue
		}
		sourceID := a.Page // "Moon Lord (Eternity Mode)"
		sourceURL := "https://fargosmods.wiki.gg/wiki/" + url.PathEscape(strings.ReplaceAll(a.Page, " ", "_"))
		if _, err := stmt.Exec(sourceID, a.BaseName, a.NameZH, sourceURL, a.Local); err != nil {
			log.Printf("  [入库失败] %s: %v", a.BaseName, err)
		} else {
			ok++
			fmt.Printf("  ✓ %-24s → %s\n", a.NameZH, a.Local)
		}
	}
	fmt.Printf("完成：%d 个 Boss 变体图入库（source='fargo'）\n", ok)
}
