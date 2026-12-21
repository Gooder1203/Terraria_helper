// 阶段6第三趟：把灾厄汉化包里现成的中文叙述文本入库 documents 表 (source=calamity_cn)
// 五类数据：游戏提示 / Boss台词 / 背景故事 / Boss召唤方式 / 敌怪生态
// 用法：$env:TERRARIA_DSN="..."; go run ./scripts/fetch_calamity_cn_texts.go
// 说明：所有全局符号带 txt 前缀，避免与 scripts 目录其他文件（probe/fill）重名
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "github.com/go-sql-driver/mysql"
	"github.com/hjson/hjson-go/v4"
)

const (
	txtCNDir    = "CalamityCN/Localization/CalamityMod/zh-Hans"
	txtRepoBase = "https://github.com/Koibumi/CalamityCN/blob/master/Localization/CalamityMod/zh-Hans/"
)

var (
	txtColorTagRe = regexp.MustCompile(`\[c/[0-9a-fA-F]+:([^\]]*)\]`)
	txtItemTagRe  = regexp.MustCompile(`\[i[^:\]]*:([^\]]*)\]`)
	txtPunctRe    = regexp.MustCompile(`[\s,.'_\-()（）]+`)
	txtBlankRe    = regexp.MustCompile(`\n{3,}`)
)

// txtDoc 一条待入库记录
type txtDoc struct {
	title   string
	content string
	srcURL  string
}

// txtFlatten 递归展开嵌套 map 到「点路径 → 字符串」
func txtFlatten(node map[string]interface{}, prefix string, out map[string]string) {
	for k, v := range node {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch val := v.(type) {
		case map[string]interface{}:
			txtFlatten(val, key, out)
		case string:
			out[key] = val
		}
	}
}

// txtPlainName 名称专用清洗：去颜色标记、去物品标记
func txtPlainName(s string) string {
	s = txtColorTagRe.ReplaceAllString(s, "$1")
	s = txtItemTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// txtCleanText 正文清洗：颜色标记取文字；物品标记尽量换成中文名
func txtCleanText(s string, cnMap map[string]string) string {
	s = txtColorTagRe.ReplaceAllString(s, "$1")
	s = txtItemTagRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := txtItemTagRe.FindStringSubmatch(m)[1]
		parts := strings.Split(inner, "/")
		id := parts[len(parts)-1]
		norm := strings.ToLower(txtPunctRe.ReplaceAllString(id, ""))
		if cn := cnMap[norm]; cn != "" {
			return cn
		}
		return strings.TrimSuffix(id, "Item") // 查不到就留可读英文名
	})
	s = strings.TrimSpace(s)
	return txtBlankRe.ReplaceAllString(s, "\n")
}

// txtLoadCNNames 复用 fill.go 的思路，建「规范化内部名 → 中文名」表
func txtLoadCNNames() map[string]string {
	result := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(txtCNDir, "Mods.CalamityMod*.hjson"))
	for _, f := range files {
		content, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var root map[string]interface{}
		if err := hjson.Unmarshal(content, &root); err != nil {
			continue
		}
		flat := map[string]string{}
		txtFlatten(root, "", flat)
		for k, v := range flat {
			if !strings.HasSuffix(k, ".DisplayName") {
				continue
			}
			internal := strings.TrimSuffix(k, ".DisplayName")
			cn := txtPlainName(v)
			norm := strings.ToLower(txtPunctRe.ReplaceAllString(internal, ""))
			if cn != "" && norm != "" && result[norm] == "" {
				result[norm] = cn
			}
		}
	}
	return result
}

// txtParseFile 把一个 hjson 解析成条目列表
// 扁平文件：每个 key→value 一条；嵌套文件：DisplayName 做标题，Lore/SpawnInfo 等做正文
func txtParseFile(filename, prefix string, cnMap map[string]string) ([]txtDoc, error) {
	content, err := os.ReadFile(filepath.Join(txtCNDir, filename))
	if err != nil {
		return nil, err
	}
	var root map[string]interface{}
	if err := hjson.Unmarshal(content, &root); err != nil {
		return nil, err
	}
	src := txtRepoBase + filename
	var docs []txtDoc

	for key, val := range root {
		if key == "ShortTooltip" {
			continue // 这是操作提示，不是背景故事
		}
		switch v := val.(type) {
		case string: // 扁平结构：GameTips / Status.Boss / Bestiary
			text := txtCleanText(v, cnMap)
			if len([]rune(text)) >= 15 {
				docs = append(docs, txtDoc{
					title: prefix + "·" + key, content: text, srcURL: src,
				})
			}
		case map[string]interface{}: // 嵌套结构：Lore / BossChecklist
			name := ""
			if dn, ok := v["DisplayName"].(string); ok {
				name = txtPlainName(dn)
			}
			if en, ok := v["EntryName"].(string); ok && name == "" {
				name = txtPlainName(en)
			}
			if name == "" {
				name = key
			}
			var parts []string
			if lore, ok := v["Lore"].(string); ok {
				parts = append(parts, txtCleanText(lore, cnMap))
			}
			if spawn, ok := v["SpawnInfo"].(string); ok {
				parts = append(parts, "召唤方式："+txtCleanText(spawn, cnMap))
			}
			if despawn, ok := v["DespawnMessage"].(string); ok {
				parts = append(parts, "退场提示："+txtCleanText(despawn, cnMap))
			}
			text := strings.Join(parts, "\n")
			if len([]rune(text)) >= 15 {
				docs = append(docs, txtDoc{
					title: prefix + "·" + name, content: text, srcURL: src,
				})
			}
		}
	}
	return docs, nil
}

func main() {
	cnMap := txtLoadCNNames()
	fmt.Printf("中文名表载入：%d 条\n", len(cnMap))

	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	specs := []struct{ file, prefix string }{
		{"Mods.CalamityMod.GameTips.hjson", "游戏提示"},
		{"Mods.CalamityMod.Status.Boss.hjson", "Boss台词"},
		{"Mods.CalamityMod.Items.Lore.hjson", "背景故事"},
		{"Mods.CalamityMod.BossChecklistIntegration.hjson", "Boss召唤"},
		{"Mods.CalamityMod.Bestiary.hjson", "敌怪生态"},
	}

	stmt, err := db.Prepare(`INSERT INTO documents (title,chunk_no,content,source_url,source)
		VALUES (?,0,?,?,'calamity_cn')
		ON DUPLICATE KEY UPDATE content=VALUES(content),source_url=VALUES(source_url)`)
	if err != nil {
		log.Fatal(err)
	}
	defer stmt.Close()

	total := 0
	for _, sp := range specs {
		docs, err := txtParseFile(sp.file, sp.prefix, cnMap)
		if err != nil {
			log.Printf("跳过 %s：%v", sp.file, err)
			continue
		}
		n := 0
		for _, d := range docs {
			if _, err := stmt.Exec(d.title, d.content, d.srcURL); err != nil {
				log.Printf("  [失败]%s：%v", d.title, err)
				continue
			}
			n++
		}
		total += n
		fmt.Printf(" %s：%d 条\n", sp.prefix, n)
	}
	fmt.Printf("\n完成：共 %d 条中文段落写入 documents (source=calamity_cn)。\n", total)
}
