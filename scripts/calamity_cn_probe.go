// 灾厄中文名与 Boss 数据缺口预演（只读，不改库）
//
// 映射来源：CalamityCN 仓库 Localization/CalamityMod/{en-US,zh-Hans} 同一文件的同名 DisplayName，
// 得到「英文显示名 → 中文名」和「内部类名 → 中文名」两套映射；再配合原版表 name→name_zh 回填。
//
// 用法：
//
//	$env:TERRARIA_DSN="root:密码@tcp(127.0.0.1:3306)/terraria?parseTime=true&charset=utf8mb4"
//	go run ./scripts/calamity_cn_probe.go
package main

import (
	"bytes"
	"compress/flate"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	_ "github.com/go-sql-driver/mysql"
	"github.com/hjson/hjson-go/v4"
)

const (
	probeCNRoot    = "CalamityCN/Localization"
	probePunctExpr = `[\s,.'_\-()（）:;!?/]+`
)

var (
	probeColorTagRe = regexp.MustCompile(`\[c/[0-9a-fA-F]+:([^\]]*)\]`)
	probeItemTagRe  = regexp.MustCompile(`\[i(?:/[^\]]*)?:[^\]]*\]`)
	probeRefRe      = regexp.MustCompile(`^\{.*\}$`)
	probePunctRe    = regexp.MustCompile(probePunctExpr)
	probeBodyRe     = regexp.MustCompile(`(head|body|tail|ground|top|legs)$`)
)

// probeEntry 同一文件同一个键在英文/中文里的 DisplayName
type probeEntry struct {
	File string // 文件名（不含路径），用于区分不同命名空间
	Key  string // 去掉 .DisplayName 的键路径
	EN   string
	ZH   string
}

func probeFlatten(node map[string]interface{}, prefix string, out map[string]string) {
	for k, v := range node {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch val := v.(type) {
		case map[string]interface{}:
			probeFlatten(val, key, out)
		case string:
			out[key] = val
		}
	}
}

func probeClean(s string) string {
	s = probeColorTagRe.ReplaceAllString(s, "$1")
	s = probeItemTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// probeNormalize 小写并去掉空白与标点，让 "The Devourer of Gods" 与内部名/不同写法能对上。
func probeNormalize(s string) string {
	return strings.ToLower(probePunctRe.ReplaceAllString(s, ""))
}

func probeParseFlat(content []byte, label string) map[string]string {
	var root map[string]interface{}
	if err := hjson.Unmarshal(content, &root); err != nil {
		log.Printf("  解析跳过 %s：%v", label, err)
		return nil
	}
	flat := map[string]string{}
	probeFlatten(root, "", flat)
	return flat
}

func probeReadFlat(path string) map[string]string {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return probeParseFlat(content, filepath.Base(path))
}

// probeFindTMOD 找本机工坊灾厄汉化包（CalamityCN.tmod）。可用环境变量 CALAMITY_CN_TMOD 指定；
// 否则在常见 Steam 工坊目录里找最新的一个。找不到就返回空串，回退到项目内快照。
func probeFindTMOD() string {
	if p := os.Getenv("CALAMITY_CN_TMOD"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	roots := []string{
		`D://steammmm//steamapps//workshop//content//1281930//2825151264`,
		`C://Program Files (x86)\Steam\steamapps\workshop\content\1281930\2825151264`,
		`D://SteamLibrary//steamapps//workshop//content//1281930//2825151264`,
	}
	best := ""
	for _, root := range roots {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if strings.EqualFold(info.Name(), "CalamityCN.tmod") && path > best {
				best = path
			}
			return nil
		})
	}
	return best
}

// probeReadVarint 读取 tModLoader 的 7 位 LEB128 变长整数。
func probeReadVarint(b []byte, pos *int) (uint64, bool) {
	var res uint64
	var shift uint
	for *pos < len(b) {
		c := b[*pos]
		*pos++
		res |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return res, true
		}
		shift += 7
		if shift > 63 {
			return 0, false
		}
	}
	return 0, false
}

// probeReadTMOD 解析 .tmod 包体，返回包内文件（只取 Localization/ 下的 hjson 足够，
// 但这里返回全部文件，方便后续扩展）。格式（tModLoader 1.4.x）：
// 偏移 295 起：varint 长度+模组名、varint 长度+版本号、uint32 文件数；
// 每项：varint 长度+文件名、uint32 原始长度、uint32 压缩长度；随后是各文件数据，
// 压缩长度==原始长度则明文，否则 raw deflate（zlib 无头，flate.NewReader）。
func probeReadTMOD(path string) (map[string][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 300 || string(data[:4]) != "TMOD" {
		return nil, fmt.Errorf("不是有效的 tmod 文件：%s", path)
	}
	off := 295
	for skip := 0; skip < 2; skip++ { // 模组名 + 版本号
		n, ok := probeReadVarint(data, &off)
		if !ok || off+int(n) > len(data) {
			return nil, fmt.Errorf("tmod 头部损坏")
		}
		off += int(n)
	}
	if off+4 > len(data) {
		return nil, fmt.Errorf("tmod 文件数缺失")
	}
	count := binary.LittleEndian.Uint32(data[off:])
	off += 4
	type tmodEntry struct {
		name     string
		raw, cmp uint32
	}
	entries := make([]tmodEntry, 0, count)
	for i := uint32(0); i < count; i++ {
		n, ok := probeReadVarint(data, &off)
		if !ok || off+int(n)+8 > len(data) {
			return nil, fmt.Errorf("tmod 文件表损坏（第 %d 项）", i)
		}
		name := string(data[off : off+int(n)])
		off += int(n)
		raw := binary.LittleEndian.Uint32(data[off:])
		cmp := binary.LittleEndian.Uint32(data[off+4:])
		off += 8
		entries = append(entries, tmodEntry{name: name, raw: raw, cmp: cmp})
	}
	out := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if off+int(e.cmp) > len(data) {
			return nil, fmt.Errorf("tmod 数据区损坏：%s", e.name)
		}
		blob := data[off : off+int(e.cmp)]
		off += int(e.cmp)
		if e.cmp == e.raw {
			out[e.name] = append([]byte(nil), blob...)
			continue
		}
		rc := flate.NewReader(bytes.NewReader(blob))
		content, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			continue
		}
		out[e.name] = content
	}
	return out, nil
}

// probeCollectFiles 遍历 Localization 下所有 en-US / zh-Hans 成对文件。
// CalamityMod 是 en-US/、zh-Hans/ 目录，CalamityModMusic 与 CalamityCN 是 en-US.hjson / zh-Hans.hjson。
func probeCollectFiles() [][2]string {
	var pairs [][2]string
	_ = filepath.Walk(probeCNRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		if !strings.HasSuffix(name, ".hjson") {
			return nil
		}
		var zhPath string
		if strings.Contains(path, string(filepath.Separator)+"en-US"+string(filepath.Separator)) {
			zhPath = strings.Replace(path, string(filepath.Separator)+"en-US"+string(filepath.Separator), string(filepath.Separator)+"zh-Hans"+string(filepath.Separator), 1)
		} else if name == "en-US.hjson" {
			zhPath = filepath.Join(filepath.Dir(path), "zh-Hans.hjson")
		} else {
			return nil
		}
		if _, err := os.Stat(zhPath); err == nil {
			pairs = append(pairs, [2]string{path, zhPath})
		}
		return nil
	})
	sort.Slice(pairs, func(i, j int) bool { return pairs[i][0] < pairs[j][0] })
	return pairs
}

// probeLoadEntries 按文件内同键 + 全局同键两层对齐英文与中文，返回可用的中英对照。
// 优先读取本机工坊最新 CalamityCN.tmod（比项目内快照新，含 2.0.7 新增物品）；
// 找不到 tmod 时回退到项目内 CalamityCN/Localization 快照。
func probeLoadEntries() []probeEntry {
	type flatPair struct {
		file   string
		en, zh map[string]string
	}
	var all []flatPair
	globalZH := map[string]string{}
	addGlobalZH := func(zhFlat map[string]string) {
		for k, v := range zhFlat {
			zh := probeClean(v)
			if zh == "" || probeRefRe.MatchString(v) || strings.ContainsAny(zh, "{}") {
				continue
			}
			if _, ok := globalZH[k]; !ok {
				globalZH[k] = zh
			}
		}
	}

	tmodPath := probeFindTMOD()
	if tmodPath != "" {
		if files, err := probeReadTMOD(tmodPath); err == nil {
			var paths []string
			for p := range files {
				if strings.HasSuffix(p, ".hjson") {
					paths = append(paths, p)
				}
			}
			sort.Strings(paths)
			for _, p := range paths {
				var zhPath string
				if strings.Contains(p, "/en-US/") {
					zhPath = strings.Replace(p, "/en-US/", "/zh-Hans/", 1)
				} else if filepath.Base(p) == "en-US.hjson" {
					zhPath = strings.TrimSuffix(p, "en-US.hjson") + "zh-Hans.hjson"
				} else {
					continue
				}
				zhContent, ok := files[zhPath]
				if !ok {
					continue
				}
				enFlat := probeParseFlat(files[p], p)
				zhFlat := probeParseFlat(zhContent, zhPath)
				if len(enFlat) == 0 || len(zhFlat) == 0 {
					continue
				}
				all = append(all, flatPair{file: strings.TrimPrefix(p, "Localization/"), en: enFlat, zh: zhFlat})
				addGlobalZH(zhFlat)
			}
			if len(all) > 0 {
				fmt.Printf("汉化包来源：工坊 tmod %s（%d 对本地化文件）\n", tmodPath, len(all))
			}
		}
	}
	if len(all) == 0 {
		for _, p := range probeCollectFiles() {
			enFlat := probeReadFlat(p[0])
			zhFlat := probeReadFlat(p[1])
			if len(enFlat) == 0 || len(zhFlat) == 0 {
				continue
			}
			rel, _ := filepath.Rel(probeCNRoot, p[0])
			all = append(all, flatPair{file: rel, en: enFlat, zh: zhFlat})
			addGlobalZH(zhFlat)
		}
		fmt.Printf("汉化包来源：项目内快照 %s（%d 对本地化文件）\n", probeCNRoot, len(all))
	}
	if len(all) == 0 {
		log.Fatalf("没找到汉化文件（工坊 tmod 与项目内快照都不可用）")
	}

	var out []probeEntry
	seen := map[string]bool{}
	for _, fp := range all {
		keys := make([]string, 0, len(fp.en))
		for k := range fp.en {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			en := probeClean(fp.en[k])
			if en == "" || strings.ContainsAny(en, "{}") {
				continue
			}
			zhRaw, ok := fp.zh[k]
			if !ok {
				zhRaw, ok = globalZH[k]
			}
			if !ok {
				continue
			}
			zh := probeClean(zhRaw)
			if zh == "" || probeRefRe.MatchString(zhRaw) || strings.ContainsAny(zh, "{}") || strings.EqualFold(zh, en) {
				continue
			}
			// 只取名称字段：常规是 X.DisplayName；极少数无后缀键（如 NPCs 的 TinySquid）
			// 仅限 NPC 文件且值较短，避免把 Lore/Tooltip 长文本误当成名称。
			if !strings.HasSuffix(k, ".DisplayName") {
				if !strings.Contains(fp.file, "NPCs") || len([]rune(en)) > 60 || strings.ContainsAny(en, "\n") {
					continue
				}
			}
			internal := strings.TrimSuffix(k, ".DisplayName")
			dedup := fp.file + "|" + internal + "|" + en + "|" + zh
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			out = append(out, probeEntry{File: fp.file, Key: internal, EN: en, ZH: zh})
		}
	}
	return out
}

type probeMaps struct {
	enToZh       map[string][]string // 规范化英文显示名 → 候选中文名
	internalToZh map[string][]string // 规范化内部类名 → 候选中文名
}

func newProbeMaps() *probeMaps {
	return &probeMaps{enToZh: map[string][]string{}, internalToZh: map[string][]string{}}
}

func addCandidate(m map[string][]string, key, zh string) {
	if key == "" || zh == "" {
		return
	}
	for _, old := range m[key] {
		if old == zh {
			return
		}
	}
	m[key] = append(m[key], zh)
}

// build 为某类数据（items/npcs/全部）建映射；table 只决定优先取哪些文件。
func (pm *probeMaps) build(entries []probeEntry, table string) {
	for _, e := range entries {
		isItem := strings.Contains(e.File, ".Items.") || strings.Contains(e.File, "Items.") || strings.Contains(e.File, "Music")
		isNPC := strings.Contains(e.File, "NPCs")
		if table == "items" && !isItem && !strings.Contains(e.File, ".Vanilla") {
			continue
		}
		if table == "npcs" && !isNPC {
			continue
		}
		enNorm := probeNormalize(e.EN)
		addCandidate(pm.enToZh, enNorm, e.ZH)
		// 英文显示名去掉开头的 The 也存一个别名，覆盖 Wiki 页面名省略 The 的情况
		if strings.HasPrefix(enNorm, "the") && len(enNorm) > 3 {
			addCandidate(pm.enToZh, enNorm[3:], e.ZH)
		}
		internalNorm := probeNormalize(e.Key)
		addCandidate(pm.internalToZh, internalNorm, e.ZH)
		trimmed := probeBodyRe.ReplaceAllString(internalNorm, "")
		if trimmed != internalNorm && len(trimmed) >= 3 {
			addCandidate(pm.internalToZh, trimmed, e.ZH)
		}
	}
}

// lookup 返回唯一候选中文字名；多个不同候选时返回 conflict=true。
func (pm *probeMaps) lookup(name string) (zh string, conflict bool) {
	n := probeNormalize(name)
	cands := []string{}
	appendUnique := func(vals []string) {
		for _, v := range vals {
			dup := false
			for _, old := range cands {
				if old == v {
					dup = true
					break
				}
			}
			if !dup {
				cands = append(cands, v)
			}
		}
	}
	appendUnique(pm.enToZh[n])
	appendUnique(pm.internalToZh[n])
	if len(cands) == 0 {
		trimmed := probeBodyRe.ReplaceAllString(n, "")
		if trimmed != n {
			appendUnique(pm.internalToZh[trimmed])
		}
	}
	if len(cands) == 0 {
		return "", false
	}
	if len(cands) > 1 {
		return strings.Join(cands, " / "), true
	}
	return cands[0], false
}

func main() {
	entries := probeLoadEntries()
	fmt.Printf("中英对照载入：%d 条同键对照\n", len(entries))

	allItems := newProbeMaps()
	allItems.build(entries, "items")
	allNPCs := newProbeMaps()
	allNPCs.build(entries, "npcs")
	allMaps := newProbeMaps()
	allMaps.build(entries, "all")
	fmt.Printf("映射规模：items 英文名 %d 键 / 内部名 %d 键；npcs 英文名 %d 键 / 内部名 %d 键\n\n",
		len(allItems.enToZh), len(allItems.internalToZh), len(allNPCs.enToZh), len(allNPCs.internalToZh))

	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// ===== 第一部分：中文名覆盖预演 =====
	for _, table := range []string{"items", "npcs"} {
		rows, err := db.Query(fmt.Sprintf("SELECT id, name, COALESCE(name_zh,'') FROM %s WHERE source='calamity' ORDER BY id", table))
		if err != nil {
			log.Fatal(err)
		}
		type row struct {
			id       int
			name, zh string
		}
		var list []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.name, &r.zh); err == nil {
				list = append(list, r)
			}
		}
		rows.Close()

		pm := allItems
		if table == "npcs" {
			pm = allNPCs
		}
		// 原版表同名映射
		vanilla := map[string]string{}
		vrows, _ := db.Query(fmt.Sprintf("SELECT name, name_zh FROM %s WHERE source='vanilla' AND name_zh IS NOT NULL AND name_zh<>''", table))
		if vrows != nil {
			for vrows.Next() {
				var n, z string
				if vrows.Scan(&n, &z) == nil {
					vanilla[n] = z
				}
			}
			vrows.Close()
		}

		total, filled, missing, fillable, conflicts, existingDiff := 0, 0, 0, 0, 0, 0
		var unmatched []string
		var conflictSamples []string
		for _, r := range list {
			total++
			if r.zh != "" {
				filled++
				if cand, conflict := pm.lookup(r.name); cand != "" && !conflict && cand != r.zh {
					existingDiff++
					if len(conflictSamples) < 15 {
						conflictSamples = append(conflictSamples, fmt.Sprintf("%s：库=%s，映射=%s", r.name, r.zh, cand))
					}
				}
				continue
			}
			missing++
			if z, ok := vanilla[r.name]; ok && z != "" {
				fillable++
				continue
			}
			cand, conflict := pm.lookup(r.name)
			if cand == "" && !conflict {
				cand, conflict = allMaps.lookup(r.name)
			}
			if cand != "" {
				if conflict {
					conflicts++
					if len(conflictSamples) < 15 {
						conflictSamples = append(conflictSamples, fmt.Sprintf("%s：多个候选=%s", r.name, cand))
					}
					continue
				}
				fillable++
			} else if len(unmatched) < 2000 {
				unmatched = append(unmatched, r.name)
			}
		}
		fmt.Printf("=== %s ===\n", table)
		fmt.Printf("总数 %d，已有中文 %d，缺中文 %d，其中可回填 %d，冲突 %d，无映射样本列 %d\n",
			total, filled, missing, fillable, conflicts, len(unmatched))
		fmt.Println("无法映射的样本：")
		for _, u := range unmatched {
			fmt.Println("  -", u)
		}
		if len(conflictSamples) > 0 {
			fmt.Println("已有中文但与映射不一致 / 候选冲突样本：")
			for _, c := range conflictSamples {
				fmt.Println("  *", c)
			}
		}
		fmt.Println()
	}

	// ===== 第二部分：灾厄 Boss 数据缺口清单 =====
	fmt.Println("=== 灾厄 Boss 数据缺口清单 ===")
	type bossRow struct {
		id                         int
		name, zh                   string
		typ                        string
		hasLife, hasDef, hasDmg    bool
		hasExpertDef, hasMasterDef bool
		hasExpertDmg, hasMasterDmg bool
		hasRevLife, hasRevDmg      bool
		hasDeathLife, hasDeathDmg  bool
		hasNote                    bool
		phaseDocs                  int
	}
	phaseCount := map[string]int{}
	docs, err := db.Query("SELECT title FROM documents WHERE source='calamity_phases'")
	if err == nil {
		for docs.Next() {
			var t string
			if docs.Scan(&t) == nil {
				phaseCount[strings.ToLower(t)]++
			}
		}
		docs.Close()
	}
	rows, err := db.Query(`SELECT id, name, COALESCE(name_zh,''), COALESCE(type,''),
		life, defense, damage, defense_expert, defense_master, damage_expert, damage_master,
		COALESCE(life_revengeance,0), COALESCE(damage_revengeance,0),
		COALESCE(life_death,0), COALESCE(damage_death,0),
		COALESCE(stats_note,'')
		FROM npcs WHERE source='calamity' AND LOWER(COALESCE(type,'')) LIKE '%boss%' ORDER BY name`)
	if err != nil {
		log.Fatal(err)
	}
	var bosses []bossRow
	for rows.Next() {
		var b bossRow
		var life, def, dmg, defE, defM, dmgE, dmgM, revLife, revDmg, deathLife, deathDmg int
		var note string
		if err := rows.Scan(&b.id, &b.name, &b.zh, &b.typ, &life, &def, &dmg, &defE, &defM, &dmgE, &dmgM,
			&revLife, &revDmg, &deathLife, &deathDmg, &note); err != nil {
			continue
		}
		b.hasLife, b.hasDef, b.hasDmg = life > 0, def > 0, dmg > 0
		b.hasExpertDef, b.hasMasterDef = defE > 0, defM > 0
		b.hasExpertDmg, b.hasMasterDmg = dmgE > 0, dmgM > 0
		// 有复仇/死亡生命时，伤害为 0 才算缺口（部分小 Boss 本就没有复仇/死亡档）
		b.hasRevLife, b.hasRevDmg = revLife > 0, revDmg > 0
		b.hasDeathLife, b.hasDeathDmg = deathLife > 0, deathDmg > 0
		b.hasNote = strings.TrimSpace(note) != ""
		lowTitle := strings.ToLower("Boss阶段机制：")
		_ = lowTitle
		for title, c := range phaseCount {
			hit := false
			if b.zh != "" && strings.Contains(title, strings.ToLower(b.zh)) {
				hit = true
			}
			if strings.Contains(title, strings.ToLower(b.name)) {
				hit = true
			}
			if hit {
				b.phaseDocs += c
			}
		}
		bosses = append(bosses, b)
	}
	rows.Close()

	complete := 0
	for _, b := range bosses {
		var gaps []string
		if b.zh == "" {
			gaps = append(gaps, "中文名空")
		}
		if !b.hasLife {
			gaps = append(gaps, "普通生命0")
		}
		if !b.hasDef {
			gaps = append(gaps, "普通防御0")
		}
		if !b.hasDmg {
			gaps = append(gaps, "普通伤害0")
		}
		if b.hasLife && !b.hasExpertDef {
			gaps = append(gaps, "专家防御0")
		}
		if b.hasLife && !b.hasMasterDef {
			gaps = append(gaps, "大师防御0")
		}
		if b.hasDmg && !b.hasExpertDmg {
			gaps = append(gaps, "专家伤害0")
		}
		if b.hasDmg && !b.hasMasterDmg {
			gaps = append(gaps, "大师伤害0")
		}
		if b.hasRevLife && !b.hasRevDmg {
			gaps = append(gaps, "复仇伤害0")
		}
		if b.hasDeathLife && !b.hasDeathDmg {
			gaps = append(gaps, "死亡伤害0")
		}
		if !b.hasNote {
			gaps = append(gaps, "无部位/阶段明细")
		}
		if b.phaseDocs == 0 {
			gaps = append(gaps, "无阶段机制文档")
		}
		if len(gaps) == 0 {
			complete++
			continue
		}
		fmt.Printf("- %s（%s）[%s] 阶段文档%d块：%s\n", b.name, b.zh, b.typ, b.phaseDocs, strings.Join(gaps, "、"))
	}
	fmt.Printf("\nBoss 总数 %d，完整 %d，有缺口 %d。\n", len(bosses), complete, len(bosses)-complete)
	fmt.Println("(本脚本只读，未修改数据库)")
}
