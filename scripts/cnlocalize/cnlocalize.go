// Package cnlocalize 提供灾厄数据的中文名解析：
//   - 从本机工坊 CalamityCN.tmod（优先）或项目内 CalamityCN 快照读取 en-US / zh-Hans 同名条目，
//     建立「英文显示名 → 中文名」「内部类名 → 中文名」映射；
//   - 对若干 wiki 历史页面/占位页/音乐盒/背景故事物品提供补充中文名（官方现状不再包含它们）。
//
// 仅做名称解析，不访问数据库。
package cnlocalize

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/hjson/hjson-go/v4"
)

const localizationRoot = "CalamityCN/Localization"

var (
	colorTagRe = regexp.MustCompile(`\[c/[0-9a-fA-F]+:([^\]]*)\]`)
	itemTagRe  = regexp.MustCompile(`\[i(?:/[^\]]*)?:[^\]]*\]`)
	refRe      = regexp.MustCompile(`^\{.*\}$`)
	punctRe    = regexp.MustCompile(`[\s,.'_\-()（）:;!?/]+`)
	bodyRe     = regexp.MustCompile(`(head|body|tail|ground|top|legs)$`)
)

// Resolver 名称解析器
type Resolver struct {
	Source  string // 汉化来源说明（tmod 路径或项目快照目录）
	Entries int    // 载入的中英同键条目数

	itemEN       map[string][]string
	itemInternal map[string][]string
	npcEN        map[string][]string
	npcInternal  map[string][]string
	allEN        map[string][]string
	allInternal  map[string][]string

	itemFallback map[string]string
	npcFallback  map[string]string
}

type entry struct {
	file string
	key  string
	en   string
	zh   string
}

type flatPair struct {
	file   string
	en, zh map[string]string
}

func cleanName(s string) string {
	s = colorTagRe.ReplaceAllString(s, "$1")
	s = itemTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func Normalize(s string) string {
	return strings.ToLower(punctRe.ReplaceAllString(s, ""))
}

func parseFlat(content []byte, label string) map[string]string {
	var root map[string]interface{}
	if err := hjson.Unmarshal(content, &root); err != nil {
		log.Printf("  解析跳过 %s：%v", label, err)
		return nil
	}
	flat := map[string]string{}
	flatten(root, "", flat)
	return flat
}

func flatten(node map[string]interface{}, prefix string, out map[string]string) {
	for k, v := range node {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch val := v.(type) {
		case map[string]interface{}:
			flatten(val, key, out)
		case string:
			out[key] = val
		}
	}
}

// findTMOD 定位工坊汉化包；可用 CALAMITY_CN_TMOD 覆盖。
func findTMOD() string {
	if p := os.Getenv("CALAMITY_CN_TMOD"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	roots := []string{
		`D:\steammmm\steamapps\workshop\content\1281930\2825151264`,
		`C:\Program Files (x86)\Steam\steamapps\workshop\content\1281930\2825151264`,
		`D:\SteamLibrary\steamapps\workshop\content\1281930\2825151264`,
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

func readVarint(b []byte, pos *int) (uint64, bool) {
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

// readTMOD 解析 tModLoader 1.4 .tmod 包：偏移 295 起依次是模组名、版本、文件表，随后是文件数据。
// 文件数据 raw==comp 为明文，否则为 raw deflate（flate.NewReader）。
func readTMOD(path string) (map[string][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 300 || string(data[:4]) != "TMOD" {
		return nil, fmt.Errorf("不是有效的 tmod 文件：%s", path)
	}
	off := 295
	for skip := 0; skip < 2; skip++ {
		n, ok := readVarint(data, &off)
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
		n, ok := readVarint(data, &off)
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

// collectSnapshot 收集项目内 CalamityCN/Localization 下成对的 en-US / zh-Hans 文件。
func collectSnapshot() [][2]string {
	var pairs [][2]string
	_ = filepath.Walk(localizationRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".hjson") {
			return nil
		}
		name := filepath.Base(path)
		var zhPath string
		if strings.Contains(path, "/en-US/") || strings.Contains(path, `\en-US\`) {
			zhPath = strings.NewReplacer("/en-US/", "/zh-Hans/", `\en-US\`, `\zh-Hans\`).Replace(path)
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

// loadEntries 读取中英成对条目；优先工坊 tmod，不可用时回退项目内快照。
func loadEntries() ([]entry, string) {
	var all []flatPair
	source := ""
	tmodPath := findTMOD()
	if tmodPath != "" {
		if files, err := readTMOD(tmodPath); err == nil {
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
				enFlat := parseFlat(files[p], p)
				zhFlat := parseFlat(zhContent, zhPath)
				if len(enFlat) == 0 || len(zhFlat) == 0 {
					continue
				}
				all = append(all, flatPair{file: strings.TrimPrefix(p, "Localization/"), en: enFlat, zh: zhFlat})
			}
			if len(all) > 0 {
				source = "tmod " + tmodPath
			}
		}
	}
	if len(all) == 0 {
		for _, pair := range collectSnapshot() {
			enContent, err1 := os.ReadFile(pair[0])
			zhContent, err2 := os.ReadFile(pair[1])
			if err1 != nil || err2 != nil {
				continue
			}
			enFlat := parseFlat(enContent, filepath.Base(pair[0]))
			zhFlat := parseFlat(zhContent, filepath.Base(pair[1]))
			if len(enFlat) == 0 || len(zhFlat) == 0 {
				continue
			}
			rel, _ := filepath.Rel(localizationRoot, pair[0])
			all = append(all, flatPair{file: rel, en: enFlat, zh: zhFlat})
		}
		if len(all) > 0 {
			source = "项目快照 " + localizationRoot
		}
	}
	if len(all) == 0 {
		log.Fatalf("没找到汉化文件（工坊 CalamityCN.tmod 与项目内 %s 都不可用）", localizationRoot)
	}

	// 跨文件全局 zh 兜底（同名键在别处翻译时也能用上）
	globalZH := map[string]string{}
	for _, fp := range all {
		for k, v := range fp.zh {
			zh := cleanName(v)
			if zh == "" || refRe.MatchString(v) || strings.ContainsAny(zh, "{}") {
				continue
			}
			if _, ok := globalZH[k]; !ok {
				globalZH[k] = zh
			}
		}
	}

	var out []entry
	seen := map[string]bool{}
	for _, fp := range all {
		keys := make([]string, 0, len(fp.en))
		for k := range fp.en {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			en := cleanName(fp.en[k])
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
			zh := cleanName(zhRaw)
			if zh == "" || refRe.MatchString(zhRaw) || strings.ContainsAny(zh, "{}") || strings.EqualFold(zh, en) {
				continue
			}
			// 只取名称字段：常规是 X.DisplayName；极少数无后缀键（如 NPCs 的 TinySquid）
			// 仅限 NPC 文件且值较短，避免把 Lore/Tooltip 长文本误当名称。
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
			out = append(out, entry{file: fp.file, key: internal, en: en, zh: zh})
		}
	}
	return out, source
}

type nameMaps struct {
	en       map[string][]string
	internal map[string][]string
}

func newNameMaps() *nameMaps {
	return &nameMaps{en: map[string][]string{}, internal: map[string][]string{}}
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

func (m *nameMaps) build(entries []entry, table string) {
	for _, e := range entries {
		isItem := strings.Contains(e.file, ".Items.") || strings.Contains(e.file, "Items.") || strings.Contains(e.file, "Music")
		isNPC := strings.Contains(e.file, "NPCs")
		if table == "items" && !isItem && !strings.Contains(e.file, ".Vanilla") {
			continue
		}
		if table == "npcs" && !isNPC {
			continue
		}
		enNorm := Normalize(e.en)
		addCandidate(m.en, enNorm, e.zh)
		if strings.HasPrefix(enNorm, "the") && len(enNorm) > 3 {
			addCandidate(m.en, enNorm[3:], e.zh)
		}
		internalNorm := Normalize(e.key)
		addCandidate(m.internal, internalNorm, e.zh)
		trimmed := bodyRe.ReplaceAllString(internalNorm, "")
		if trimmed != internalNorm && len(trimmed) >= 3 {
			addCandidate(m.internal, trimmed, e.zh)
		}
	}
}

func (m *nameMaps) lookup(name string) (string, bool) {
	n := Normalize(name)
	var cands []string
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
	appendUnique(m.en[n])
	appendUnique(m.internal[n])
	if len(cands) == 0 {
		trimmed := bodyRe.ReplaceAllString(n, "")
		if trimmed != n {
			appendUnique(m.internal[trimmed])
		}
	}
	if len(cands) == 0 {
		return "", false
	}
	if len(cands) > 1 {
		return "", true // 多候选按冲突处理，不擅自选
	}
	return cands[0], false
}

// Load 载入汉化映射与兜底词典。
func Load() *Resolver {
	entries, source := loadEntries()
	r := &Resolver{
		Source:       source,
		Entries:      len(entries),
		itemEN:       map[string][]string{},
		itemInternal: map[string][]string{},
		npcEN:        map[string][]string{},
		npcInternal:  map[string][]string{},
		allEN:        map[string][]string{},
		allInternal:  map[string][]string{},
		itemFallback: itemFallback,
		npcFallback:  npcFallback,
	}
	im := newNameMaps()
	im.build(entries, "items")
	nm := newNameMaps()
	nm.build(entries, "npcs")
	am := newNameMaps()
	am.build(entries, "all")
	r.itemEN, r.itemInternal = im.en, im.internal
	r.npcEN, r.npcInternal = nm.en, nm.internal
	r.allEN, r.allInternal = am.en, am.internal
	return r
}

func (r *Resolver) lookupMaps(en, internal map[string][]string, name string) (string, bool) {
	m := &nameMaps{en: en, internal: internal}
	return m.lookup(name)
}

// LookupItem 返回物品中文名。found=false 表示映射与兜底词典都查不到；conflict=true 表示多候选冲突。
func (r *Resolver) LookupItem(name string) (zh string, found, conflict bool) {
	if z, c := r.lookupMaps(r.itemEN, r.itemInternal, name); z != "" || c {
		return z, z != "", c
	}
	if z, c := r.lookupMaps(r.allEN, r.allInternal, name); z != "" || c {
		return z, z != "", c
	}
	// 背景故事物品：库内页名带 " (Lore)"，游戏内名与对应条目同名（如 The Abyss (Lore) → 深渊）
	if strings.HasSuffix(name, " (Lore)") {
		base := strings.TrimSuffix(name, " (Lore)")
		if z, c := r.lookupMaps(r.itemEN, r.itemInternal, base); z != "" || c {
			if c {
				return "", false, true
			}
			return z + "（背景故事）", true, false
		}
		if z, c := r.lookupMaps(r.allEN, r.allInternal, base); z != "" || c {
			if c {
				return "", false, true
			}
			return z + "（背景故事）", true, false
		}
	}
	// 音乐盒：Music Box (曲名) / Music Box (曲名) (VCMM)
	if strings.HasPrefix(name, "Music Box (") && strings.HasSuffix(name, ")") {
		inner := strings.TrimPrefix(name, "Music Box (")
		if strings.HasSuffix(inner, ") (VCMM)") {
			inner = strings.TrimSuffix(inner, ") (VCMM)")
		} else {
			inner = strings.TrimSuffix(inner, ")")
		}
		if t, ok := musicTracks[strings.TrimSpace(inner)]; ok {
			return "音乐盒（" + t + "）", true, false
		}
	}
	if z, ok := itemFallback[name]; ok {
		return z, true, false
	}
	return "", false, false
}

// LookupNPC 返回 NPC 中文名（不含宝藏袋/箱子这类需要查物品表的合成规则，由调用方处理）。
func (r *Resolver) LookupNPC(name string) (zh string, found, conflict bool) {
	if z, c := r.lookupMaps(r.npcEN, r.npcInternal, name); z != "" || c {
		return z, z != "", c
	}
	if z, c := r.lookupMaps(r.allEN, r.allInternal, name); z != "" || c {
		return z, z != "", c
	}
	if z, ok := npcFallback[name]; ok {
		return z, true, false
	}
	return "", false, false
}

// itemFallback是当前汉化包未覆盖的历史物品/占位页的补充中文名。
// 只用于填充空 name_zh；已有中文名一律不覆盖。
var itemFallback = map[string]string{
	// 历史版本物品（Wiki 仍保留页面）
	"Molten Fishron":                     "熔岩猪龙鱼",
	"Living Dew Droplet":                 "活露珠",
	"Temporal Floe Sword":                "时之浮冰剑",
	"Pineapple (calamity)":               "菠萝（灾厄）",
	"Carnage Ray":                        "杀戮射线",
	"Excalibur Shortsword":               "圣剑短剑",
	"Ancient Feather":                    "远古羽毛",
	"Hadarian Membrane":                  "哈达尔翼膜",
	"Cursed Capper":                      "诅咒菌盖",
	"Gleaming Cucumber":                  "闪光黄瓜",
	"Fiery Greatsword":                   "炽焰巨剑",
	"Specular Sturgeon":                  "镜面鲟鱼",
	"Brimstone Fish":                     "硫磺火鱼",
	"Crystallite":                        "晶化矿",
	"Blade of Enmity":                    "仇恨之刃",
	"Lead Core":                          "铅芯",
	"IOU an item":                        "一张欠条",
	"Phantom Lance":                      "幻影长矛",
	"Bittercold Staff":                   "苦寒法杖",
	"Diamond Dust":                       "钻石尘",
	"Chaos Serpent Shard":                "混沌蛇碎片",
	"Phoenix Blade":                      "凤凰之刃",
	"Leeching Dagger":                    "吸血匕首",
	"Xyk's Blessing":                     "希克的祝福",
	"Shadow Orb (item)¦Shadow Orb":       "暗影珠（物品）",
	"Bloody Edge":                        "血腥之刃",
	"🤮🤮🤮🤮":                               "🤮🤮🤮🤮",
	"Lazinator":                          "拉扎光炮",
	"P-LSR: Aerial Tracker":              "脉冲侦察枪·空中追踪器",
	"Rusty Lockpick":                     "生锈开锁器",
	"Night's Stabber":                    "暗夜刺刃",
	"Locked Ashen Chest":                 "上锁的灰烬箱",
	"Fungal Carapace":                    "真菌甲壳",
	"Wyvern Feather":                     "飞龙羽毛",
	"Mariana":                            "马里亚纳",
	"Ectoblood":                          "外质血",
	"True Night's Stabber":               "真·暗夜刺刃",
	"Aeries":                             "天鹰",
	"Gehenna":                            "炼狱",
	"Crimson Heart (item)¦Crimson Heart": "猩红之心（物品）",
	"Enchanted Metal":                    "附魔金属",
	"Maneater Bulb":                      "食人花苞",
	"Magnum":                             "马格南",
	"Gamma Slime Banner":                 "伽马史莱姆旗",
	"Flameburst Shortsword":              "炎爆短剑",
	"Lightning Hawk":                     "闪电鹰",
	"Ancient God Slayer set":             "远古弑神套装",
	"Fetid Essence":                      "腐臭精华",
	"Star Cannon EX":                     "超级星星炮",
	"Dualpoon":                           "双叉鱼叉",
	"Moonlight":                          "月光",
	"Twisted Tendril":                    "扭曲卷须",
	"Telluric cattle":                    "大地之牛",
	"Gypsy Powder":                       "吉普赛粉末",
	"Vertebrae":                          "脊椎骨",
	"Blighted Lens":                      "枯萎晶状体",
	"Charged Dart Blaster":               "充能飞镖枪",
	"Calamitous set":                     "灾变套装",
	"Astral Bulwark":                     "星辉壁垒",
	"Tenebris":                           "幽冥",
	"P90":                                "九十式冲锋枪",
	"Draedon's Remote":                   "嘉登的遥控器",
	"Frigid Bar":                         "极寒锭",
	"Squidoom":                           "乌贼末日",
	"Conclave Crossfire":                 "议会交叉火力",
	"Murky Sludge":                       "浑浊淤泥",
	"Psychotic Amulet":                   "疯狂护符",
	"Terra Edge":                         "泰拉锐刃",
	"Set of Calamity":                    "灾厄套装",
	"KShhs The shit":                     "卡什的便便",
	"Arcanum of the Void":                "虚空奥秘",
	"True Bloody Edge":                   "真·血腥之刃",
	"Scarred Angelfish":                  "伤疤神仙鱼",
	"NO":                                 "否",
	"Cloaking Gland":                     "隐形腺体",
	"Frigid Bulwark":                     "极寒壁垒",
	"Bloodletting Essence":               "放血精华",
	"Trash Can (pet)":                    "垃圾桶（宠物）",
	"True Excalibur Shortsword":          "真·圣剑短剑",
	"Terra Shiv":                         "泰拉小刀",
	"Ashen Key":                          "灰烬钥匙",
	"Desert Feather":                     "沙漠羽毛",
	"Glacial Crusher":                    "冰川粉碎者",
	"Daylight (tool)":                    "白昼（工具）",
	"Ancient Shiv":                       "远古小刀",
	"Thank You":                          "谢谢你",
	"Penumbra Potion":                    "半影药水",
	"Titan Scale Potion":                 "泰坦鳞片药水",
	"Animus":                             "魄灵",
	"Wulfrum Axe":                        "钨钢斧",
	"Divine Retribution":                 "神圣报应",
	"Superball Bullet":                   "弹力球子弹",
	"Blood Fountain of Revengeance":      "复仇血泉",
	"Shroomite Visage":                   "蘑菇矿面甲",
	"Bloody Rupture":                     "血腥爆裂",
	"Draconic Elixir":                    "龙族灵药",
	"Frostspark Bullet":                  "霜火子弹",
	"Wulfrum Hammer":                     "钨钢锤",
	"Marked Magnum":                      "标记马格南",
	"Brimlash Buster":                    "硫火破灭者",
	"Profaned Rage Potion":               "亵渎愤怒药水",
	"SDFMG":                              "速射防空机枪",
	"Exo Gladius":                        "星流短剑",
	"Fulguration Halberd":                "闪裂戟",
	"Triploon":                           "三叉水矛",
	"Golden Gun":                         "黄金手枪",
	"Tormented Mind of Malice":           "恶意折磨之心",
	"Crimsaber":                          "猩红军刀",
	"Hadopelagic Echo":                   "深渊回响",
	"Triumph Potion":                     "胜利药水",
	"Acceleration Round":                 "加速弹",
	"Verdant":                            "苍翠",
	"Plague Hive":                        "瘟疫蜂巢",
	"Crimson Crusher Blade":              "猩红粉碎刃",
	"Impaler":                            "穿刺者",
	"Aquatic Dissolution":                "水体溶解",
	"Defiled Feather":                    "污秽羽毛",
	"Wulfrum Slime Banner":               "钨钢史莱姆旗",
	"Bazooka":                            "火箭筒",
	"Marnite Spear":                      "合成岩长矛",
	"Armageddon":                         "末日",
	"Shadow Orb (item)":                  "暗影珠（物品）",
	"Wulfrum Visage":                     "钨钢面甲",
	"Determination Breaker":              "决心破坏者",
	"Revivify Potion":                    "复苏药水",
	"Yanmei's Knife":                     "阎梅之刃",
	"Ancient Crusher":                    "远古粉碎者",
	"Corrupted Crusher Blade":            "腐化粉碎刃",
	"Marnite Bayonet":                    "合成岩刺刀",
	"Shattering Potion":                  "碎裂药水",
	"Wulfrum Mask":                       "钨钢面具",
	"Heart Rapier":                       "心之细剑",
	"Cadance Potion":                     "韵律药水",
	"Spectre Rifle":                      "幽灵步枪",
	"Trinity":                            "三位一体",
	"Blood Clot Staff":                   "血块法杖",
	"Dodu's Handcannon":                  "多多的手炮",
	"Reaver Helmet":                      "掠夺者头盔",
	"Crystal Flare Staff":                "水晶耀斑法杖",
	"Enhanced Nano Round":                "强化纳米弹",
	"Irradiated Slime Banner":            "辐射史莱姆旗",
	"Wandering Jingasa":                  "流浪阵笠",
	"Arctic Arrow":                       "北极箭",
	"Satanic Scepter of Death":           "撒旦死亡权杖",
	"Crystal Blade":                      "水晶之刃",
	"Reaver Mask":                        "掠夺者面具",
	"Hell Burst":                         "地狱爆裂",
	"Shadowdrop Staff":                   "暗影滴落法杖",
	"Yharim's Stimulants":                "亚利姆的兴奋剂",
	"Particle Accelerator":               "粒子加速器",
	"Blood Relic":                        "鲜血遗物",
	"Crimson Heart (item)":               "猩红之心（物品）",
	"Wulfrum Headgear":                   "钨钢头具",
	"SHPC":                               "超热等离子炮",
	"Crystal Heart Vodka":                "水晶之心伏特加",
	"Demonic Pitchfork":                  "恶魔干草叉",

	// Wiki 占位页（配方中的“任意某物”）
	"Any Wooden Sword":            "任意木剑",
	"Any Gold Ore":                "任意金矿",
	"Any Hardmode Forge":          "任意困难模式熔炉",
	"Any Evil Bar":                "任意邪恶锭",
	"Any Snow Block":              "任意雪块",
	"Any Hallowed Plate Mail":     "任意神圣盔甲",
	"Any Hallowed Helmet":         "任意神圣头盔",
	"Any Gold Bar":                "任意金锭",
	"Any Iron Bar":                "任意铁锭",
	"Any Cobalt Bar":              "任意钴锭",
	"Any Hardmode Evil Component": "任意困难模式邪恶材料",
	"Any Food Item":               "任意食物",
	"Any Lunar Pickaxe":           "任意月亮镐",
	"Any Stone Block":             "任意石块",
	"Any Evil Powder":             "任意邪恶粉末",
	"Any Ice Block":               "任意冰雪块",
	"Any Evil Essence":            "任意邪恶精华",
	"Any Silt Block":              "任意泥沙块",
	"Any Mythril Bar":             "任意秘银锭",
	"Any Hallowed Greaves":        "任意神圣护胫",
	"Any Wings":                   "任意翅膀",
	"Any Copper Bar":              "任意铜锭",
	"Any Adamantite Bar":          "任意精金锭",
	"Any Sand Block":              "任意沙块",
	"Any Evil Block":              "任意邪恶块",
	"Any Gold Crown":              "任意金冠",
	"Any Tombstone":               "任意墓石",
	"Any Lunar Hamaxe":            "任意月亮斧锤",
	"Any Evil Water":              "任意邪恶水",
	"Any Quiver":                  "任意箭袋",
	"Any Silver Bar":              "任意银锭",
	"Any Mana Flower":             "任意魔力花",
	"Any Wood":                    "任意木材",
	"Any Hardmode Anvil":          "任意困难模式铁砧",
	"Any Evil Flesh":              "任意邪恶血肉",
}

// musicTracks 是未包含在当前 CalamityModMusic 汉化文件里的音乐盒曲名（多为原版/VCMM 曲目）。
var musicTracks = map[string]string{
	"Ocean Night":             "夜晚海洋",
	"Tundra":                  "苔原",
	"Town Party":              "城镇派对",
	"Glowing Mushroom Fields": "发光蘑菇地",
	"Slime Rain":              "史莱姆雨",
	"Forest Day - Evening":    "森林白天·傍晚",
	"Workshop - Tier 5":       "工坊第五层",
	"Lantern Festival":        "灯笼节",
	"Wall of Flesh":           "血肉墙",
	"Meteorite":               "陨石",
	"Aether":                  "以太",
	"Rain - Legacy":           "雨·旧版",
	"Rain Night":              "夜晚阵雨",
	"Ocean Rain":              "海洋阵雨",
	"Town Night":              "城镇夜晚",
	"Eye of Cthulhu":          "克苏鲁之眼",
	"Caverns":                 "洞穴",
	"Forest Day - Dawn":       "森林白天·黎明",
	"Hardmode Interlude":      "困难模式插曲",
	"Dungeon":                 "地牢",
	"Duke Fishron":            "猪龙鱼公爵",
	"Underground Crimson":     "地下猩红",
	"False Epilogue":          "虚假终章",
	"Forest Day - Morning":    "森林白天·清晨",
	"Ocean Day":               "白天海洋",
	"Brain of Cthulhu":        "克苏鲁之脑",
	"Underground Tundra":      "地下苔原",
	"Pumpkin Moon":            "南瓜月",
	"Corruption":              "腐化之地",
	"Underground Corruption":  "地下腐化之地",
	"Crimson":                 "猩红之地",
	"Underground":             "地下",
	"Desert":                  "沙漠",
	"Geodes":                  "晶洞",
	"Blood Moon - Death":      "血月·死亡",
	"Town Day":                "城镇白天",
	"Blood Moon":              "血月",
	"Underworld":              "地狱",
	"Workshop - Tier 6":       "工坊第六层",
	"Rain Day":                "白天阵雨",
	"Workshop - Tier 3":       "工坊第三层",
	"Town Rain":               "城镇阵雨",
	"Space":                   "太空",
	"Forest Day - Afternoon":  "森林白天·下午",
	"Moon Lord":               "月亮领主",
	"Torch God - Revengeance": "火把神·复仇",
	"Workshop - Tier 1":       "工坊第一层",
	"Workshop - Tier 2":       "工坊第二层",
	"Workshop - Tier 4":       "工坊第四层",
}

// npcFallback 是复合 Boss / Wiki 占位页等没有单独 DisplayName 的 NPC 补充中文名。
var npcFallback = map[string]string{
	"Exo Mechs":            "星流巨械",
	"The Perforators":      "血肉宿主",
	"Plants":               "植物",
	"Trees":                "树木",
	"Surface":              "地表",
	"Boss":                 "首领",
	"???":                  "？？？",
	"Crawlers":             "爬行怪",
	"Abyss Shrine":         "深渊神龛",
	"Disgusting Slop":      "恶心泔水",
	"Astraglomerate":       "星辉聚合物",
	"Burrower":             "掘地虫",
	"Divine Swine":         "神圣野猪",
	"Horrible Hog":         "恐怖野猪",
	"Shady Salesman":       "可疑推销员",
	"Sad Phantom Spirit":   "悲伤幻灵",
	"Happy Phantom Spirit": "快乐幻灵",
	"Angry Phantom Spirit": "愤怒幻灵",
	"Treasure Bag":         "宝藏袋",
	"Acidwood Tree":        "酸蚀木树",
}
