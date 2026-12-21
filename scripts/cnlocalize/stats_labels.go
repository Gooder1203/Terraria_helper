package cnlocalize

import "strings"

// partEntities 是 stats_note 明细标签里出现的部位/子体归属名的中文名。
var partEntities = map[string]string{
	"Amber Crawler":         "琥珀爬虫",
	"Amethyst Crawler":      "紫水晶爬虫",
	"Crystal Crawler":       "水晶爬虫",
	"Diamond Crawler":       "钻石爬虫",
	"Emerald Crawler":       "翡翠爬虫",
	"Ruby Crawler":          "红宝石爬虫",
	"Sapphire Crawler":      "蓝宝石爬虫",
	"Topaz Crawler":         "黄玉爬虫",
	"Aquatic Scourge":       "渊海灾虫",
	"Astralachnea":          "星幻蛛",
	"Astrum Deus":           "星神游龙",
	"Bobbit Worm":           "博比特虫",
	"Brimstone Elemental":   "硫磺火元素",
	"Dark Energy":           "暗能量",
	"Desert Nuisance":       "荒漠害虫",
	"Desert Scourge":        "荒漠灾虫",
	"Eidolon Wyrm":          "幻海妖龙",
	"Golem":                 "石巨人",
	"Guardian Commander":    "统御守卫",
	"Guardian Defender":     "守卫防御者",
	"Guardian Healer":       "圣晶守卫",
	"Gulper Eel":            "大嘴鳗",
	"Anahita":               "阿娜希塔",
	"The Leviathan":         "利维坦",
	"Moon Lord":             "月亮领主",
	"Oarfish":               "桨鱼",
	"Primordial Wyrm":       "始源妖龙",
	"Ravager":               "毁灭魔像",
	"Sea Serpent":           "深海巨蛇",
	"Signus":                "神之使徒，西格纳斯",
	"Storm Weaver":          "风暴编织者",
	"The Destroyer":         "毁灭者",
	"The Devourer of Gods":  "神明吞噬者",
	"The Hive Mind":         "腐巢意志",
	"The Perforator":        "血肉宿主",
	"The Slime God":         "史莱姆之神",
	"Crimulan Paladin":      "猩红圣骑士",
	"Ebonian Paladin":       "黑檀圣骑士",
	"Crimulan Blight Slime": "血腥枯萎史莱姆",
	"Ebonian Blight Slime":  "黑檀枯萎史莱姆",
	"Glomerling":            "星幻子体",
	"Astraglomerate":        "星幻巢",
	"Guardian Commander ":   "统御守卫",
	"XB-∞ Hekate":           "赫卡忒",
}

// partLabelOverrides 是无法用「归属名 + 部位后缀」规则机械拼出的标签。
var partLabelOverrides = map[string]string{
	"XF-09 Ares":                   "阿瑞斯",
	"XF-09 Ares Gauss Nuke":        "阿瑞斯的电磁核弹",
	"XF-09 Ares Laser Cannon":      "阿瑞斯的激光炮",
	"XF-09 Ares Plasma Cannon":     "阿瑞斯的等离子炮",
	"XF-09 Ares Tesla Cannon":      "阿瑞斯的特斯拉炮",
	"XS-01 Artemis":                "阿尔忒弥斯",
	"XS-03 Apollo":                 "阿波罗",
	"XM-05 Thanatos":               "塔纳托斯",
	"Blazing Eye of XB-∞ Hekate":   "赫卡忒的炽焰之眼",
	"Corrosive Eye of XB-∞ Hekate": "赫卡忒的腐蚀之眼",
	"Spine of XB-∞ Hekate":         "赫卡忒之脊",
	"XB-∞ Hekate Gauss Nuke":       "赫卡忒的电磁核弹",
	"XB-∞ Hekate Plasma Cannon":    "赫卡忒的等离子炮",
	"XB-∞ Hekate Tesla Cannon":     "赫卡忒的特斯拉炮",
	"XB-∞ Laser Cannon":            "赫卡忒的激光炮",
	"XB-∞ Hekate":                  "赫卡忒",
	"Signus":                       "神之使徒，西格纳斯",
	"The Hive Mind":                "腐巢意志",
	"Brimstone Elemental":          "硫磺火元素",
	"Ravager Head":                 "毁灭魔像头部",
	"Moon Lord's Core":             "月亮领主的核心",
	"Moon Lord's Hand":             "月亮领主的手部",
	"The Perforator Hive":          "血肉宿主之巢",
	"Guardian Commander":           "统御守卫",
	"Guardian Defender":            "守卫防御者",
	"Guardian Healer":              "圣晶守卫",
	"Dark Energy":                  "暗能量",
	"Glomerling":                   "星幻子体",
	"Crimulan Paladin":             "猩红圣骑士",
	"Ebonian Paladin":              "黑檀圣骑士",
	"Crimulan Blight Slime":        "血腥枯萎史莱姆",
	"Ebonian Blight Slime":         "黑檀枯萎史莱姆",
}

// partQualifiers 是括号里限定的状态/阶段/体型。
var partQualifiers = map[string]string{
	"Normal":       "普通",
	"Sad":          "悲伤",
	"Angry":        "愤怒",
	"Happy":        "快乐",
	"Rage":         "狂怒",
	"On Wall":      "墙面",
	"Phase 1":      "第一阶段",
	"Phase 2":      "第二阶段",
	"Phase 3":      "第三阶段",
	"First Phase":  "第一阶段",
	"Second Phase": "第二阶段",
	"Final Phase":  "最终阶段",
	"Body":         "身体",
	"Armored":      "装甲形态",
	"Unarmored":    "无装甲形态",
	"Attached":     "附着",
	"Free":         "分离",
	"Core":         "核心",
	"Large":        "大型",
	"Medium":       "中型",
	"Small":        "小型",
	"Alternate":    "变体",
	"Young":        "幼体",
}

var partSuffixes = []struct{ en, zh string }{
	{" Head", "头部"},
	{" Body", "身体"},
	{" Tail", "尾部"},
	{" Leg", "腿部"},
	{" Claw", "利爪"},
	{" Fist", "拳头"},
	{" Hive", "之巢"},
}

// LocalizePartLabel 把 Wiki infobox 的英文部位/阶段标签转成中文展示名。
// 已知标签全部覆盖；未知标签原样返回（仅作兜底，不影响已有标签）。
func LocalizePartLabel(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return label
	}
	base := label
	qualifier := ""
	// 拆出末尾括号（全角或半角）
	for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if strings.HasSuffix(base, pair[1]) {
			if i := strings.LastIndex(base, pair[0]); i > 0 {
				q := strings.TrimSpace(base[i+len(pair[0]) : len(base)-len(pair[1])])
				if z, ok := partQualifiers[q]; ok {
					qualifier = z
					base = strings.TrimSpace(base[:i])
				}
			}
			break
		}
	}
	zh := translatePartBase(base)
	if qualifier != "" {
		zh += "（" + qualifier + "）"
	}
	return zh
}

func translatePartBase(base string) string {
	if z, ok := partLabelOverrides[base]; ok {
		return z
	}
	if z, ok := partEntities[base]; ok {
		return z
	}
	// 部位1/部位2 这类已经是中文的标签
	if strings.HasPrefix(base, "部位") {
		return base
	}
	for _, sfx := range partSuffixes {
		if strings.HasSuffix(base, sfx.en) {
			prefix := strings.TrimSuffix(base, sfx.en)
			if z, ok := partEntities[prefix]; ok {
				return z + sfx.zh
			}
			if z, ok := partLabelOverrides[prefix]; ok {
				return z + sfx.zh
			}
		}
	}
	return base
}
