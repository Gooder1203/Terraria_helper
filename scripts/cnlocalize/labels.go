package cnlocalize

import "strings"

// 本文件负责把数据库里的英文枚举（物品类型、NPC 类型、阶段、伤害类型、环境、合成站）
// 转成给玩家看的中文标签。数据库里仍保留英文原值供检索/逻辑判断（如 type 含 boss），
// 只在工具输出与前端展示时通过这里翻译，避免中文回答夹带英文。

var itemTypeZH = map[string]string{
	"accessory":         "饰品",
	"ammunition":        "弹药",
	"aquatic":           "水生",
	"armor":             "盔甲",
	"background object": "背景物体",
	"bag loot":          "宝藏袋掉落",
	"bait":              "鱼饵",
	"bar":               "锭",
	"block":             "物块",
	"boots":             "靴子",
	"boss":              "首领",
	"boss part":         "首领部位",
	"boss summon":       "首领召唤物",
	"boss summoning":    "首领召唤物",
	"brick":             "砖",
	"burrowing enemy":   "钻地敌怪",
	"consumable":        "消耗品",
	"crafting material": "制作材料",
	"crafting station":  "制作站",
	"crate":             "宝匣",
	"critter":           "小动物",
	"developer":         "开发者",
	"dye":               "染料",
	"enemy":             "敌怪",
	"etherian enemy":    "埃特尼亚敌怪",
	"event summon":      "事件召唤物",
	"flying enemy":      "飞行敌怪",
	"food":              "食物",
	"furniture":         "家具",
	"gem":               "宝石",
	"goblin":            "哥布林",
	"gold critter":      "金色小动物",
	"grab bag":          "宝藏袋",
	"hair dye":          "染发剂",
	"invincible":        "无敌",
	"item summon":       "物品召唤物",
	"key":               "钥匙",
	"light pet":         "照明宠物",
	"light source":      "光源",
	"mechanism":         "机关",
	"miniboss":          "小首领",
	"miscellaneous":     "杂项",
	"mount summon":      "坐骑召唤物",
	"npc":               "城镇角色",
	"ore":               "矿石",
	"permanent booster": "永久强化道具",
	"pet summon":        "宠物召唤物",
	"potion":            "药水",
	"projectile":        "弹幕",
	"projectile npc":    "弹幕生物",
	"seeds":             "种子",
	"shield":            "盾牌",
	"slime":             "史莱姆",
	"spawner":           "生成器",
	"storage":           "存储",
	"tool":              "工具",
	"undead enemy":      "不死敌怪",
	"vanity":            "时装",
	"wall":              "墙",
	"weapon":            "武器",
}

var damageTypeZH = map[string]string{
	"melee":      "近战",
	"ranged":     "远程",
	"magic":      "魔法",
	"summon":     "召唤",
	"rogue":      "盗贼",
	"true melee": "真近战",
	"classless":  "无职业",
}

var stageZH = map[string]string{
	"pre-hardmode": "困难模式前",
	"hardmode":     "困难模式",
}

var environmentZH = map[string]string{
	"aether":                 "以太",
	"bee hive (biome)":       "蜂巢（生物群落）",
	"blizzard":               "暴风雪",
	"blood moon":             "血月",
	"cavern":                 "洞穴",
	"christmas":              "圣诞节",
	"corrupted desert":       "腐化沙漠",
	"crimson desert":         "猩红沙漠",
	"day":                    "白天",
	"desert":                 "沙漠",
	"dungeon":                "地牢",
	"dungeon entrance":       "地牢入口",
	"forest":                 "森林",
	"frost legion":           "雪人军团",
	"frost moon":             "霜月",
	"full moon":              "满月",
	"glowing mushroom biome": "发光蘑菇生物群落",
	"goblin army":            "哥布林军队",
	"granite cave":           "花岗岩洞穴",
	"graveyard":              "墓地",
	"hallowed desert":        "神圣沙漠",
	"halloween":              "万圣节",
	"ice biome":              "冰雪生物群落",
	"jungle":                 "丛林",
	"jungle temple":          "丛林神庙",
	"living tree":            "生命树",
	"lunar events":           "月亮事件",
	"marble cave":            "大理石洞穴",
	"martian madness":        "火星暴乱",
	"meteor shower":          "流星雨",
	"meteorite (biome)":      "陨石（生物群落）",
	"night":                  "夜晚",
	"ocean":                  "海洋",
	"old one's army":         "撒旦军队",
	"pirate invasion":        "海盗入侵",
	"pumpkin moon":           "南瓜月",
	"rain":                   "雨天",
	"sandstorm":              "沙尘暴",
	"snow biome":             "雪原生物群落",
	"slime rain":             "史莱姆雨",
	"solar eclipse":          "日食",
	"space":                  "太空",
	"spider nest":            "蜘蛛巢",
	"surface":                "地表",
	"the corruption":         "腐化之地",
	"the crimson":            "猩红之地",
	"the hallow":             "神圣之地",
	"the underworld":         "地狱",
	"underground":            "地下",
	"underground corruption": "地下腐化之地",
	"underground crimson":    "地下猩红之地",
	"underground desert":     "地下沙漠",
	"underground hallow":     "地下神圣之地",
	"underground jungle":     "地下丛林",
	"valid house":            "合格房屋",
	"windy day":              "大风天",
}

var stationZH = map[string]string{
	"adamantite forge":                  "精金熔炉",
	"alchemy table":                     "炼药桌",
	"altar of the accursed":             "诅咒祭坛",
	"ancient manipulator":               "远古操纵机",
	"ashen altar":                       "灰烬祭坛",
	"ashen altar and ecto mist":         "灰烬祭坛与灵雾",
	"autohammer":                        "自动锤",
	"blend-o-matic":                     "搅拌机",
	"bone welder":                       "骨头焊机",
	"bone welder and ecto mist":         "骨头焊机与灵雾",
	"bookcase":                          "书架",
	"by hand":                           "徒手",
	"campfire":                          "篝火",
	"chlorophyte extractinator":         "叶绿提炼机",
	"cooking pot":                       "烹饪锅",
	"cosmic anvil":                      "星宇砧",
	"crystal ball":                      "水晶球",
	"crystal ball and honey":            "水晶球与蜂蜜",
	"crystal ball and lava":             "水晶球与岩浆",
	"crystal ball and water":            "水晶球与水",
	"decay chamber":                     "腐变室",
	"demon altar":                       "恶魔祭坛",
	"draedon's forge":                   "嘉登熔炉",
	"dye vat":                           "染料缸",
	"exhume":                            "掘墓台",
	"flesh cloning vat":                 "血肉克隆台",
	"furnace":                           "熔炉",
	"glass kiln":                        "玻璃窑",
	"heavy assembler":                   "重型装配台",
	"heavy assembler and ecto mist":     "重型装配台与灵雾",
	"heavy work bench":                  "重型工作台",
	"hellforge":                         "地狱熔炉",
	"honey":                             "蜂蜜",
	"honey dispenser":                   "蜂蜜分配机",
	"ice machine":                       "冰雪机",
	"imbuing station":                   "灌注站",
	"iron anvil":                        "铁砧",
	"iron anvil and ecto mist":          "铁砧与灵雾",
	"keg":                               "酒桶",
	"lava":                              "岩浆",
	"lihzahrd furnace":                  "丛林蜥蜴熔炉",
	"living loom":                       "生命木织机",
	"loom":                              "织布机",
	"loom and ecto mist":                "织布机与灵雾",
	"meat grinder":                      "绞肉机",
	"mythril anvil":                     "秘银砧",
	"mythril anvil and ecto mist":       "秘银砧与灵雾",
	"particle accelerator":              "粒子加速器",
	"placed bottle":                     "放置的瓶子",
	"plague infuser":                    "瘟疫灌注器",
	"profaned crucible":                 "亵渎坩埚",
	"sawmill":                           "锯木机",
	"shimmer":                           "微光",
	"shimmer transmutation":             "微光嬗变",
	"sky mill":                          "天磨",
	"sky mill and snow biome":           "天磨与雪原生物群落",
	"sky mill and water":                "天磨与水",
	"solidifier":                        "固化机",
	"steampunk boiler":                  "蒸汽朋克锅炉",
	"table and chair":                   "桌子与椅子",
	"teapot":                            "茶壶",
	"tinkerer's workshop":               "工匠作坊",
	"tinkerer's workshop and ecto mist": "工匠作坊与灵雾",
	"void condenser":                    "虚空压缩机",
	"water":                             "水",
	"work bench":                        "工作台",
	"work bench and ecto mist":          "工作台与灵雾",
}

func hasLatin(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// localizeTokens 把用 sep 分隔的英文枚举逐项翻成中文；已经是中文或未知项原样保留。
func localizeTokens(raw, sep string, dict map[string]string, outSep string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !hasLatin(p) {
			out = append(out, p)
			continue
		}
		if z, ok := dict[strings.ToLower(p)]; ok {
			out = append(out, z)
		} else {
			out = append(out, p)
		}
	}
	return strings.Join(out, outSep)
}

// LocalizeItemType 物品类型（type 字段，可能用 ^ 连接多个标签）。
func LocalizeItemType(raw string) string {
	return localizeTokens(raw, "^", itemTypeZH, "、")
}

// LocalizeNPCType NPC 类型（type 字段，可能用 ^ 连接多个标签）。
func LocalizeNPCType(raw string) string {
	return localizeTokens(raw, "^", itemTypeZH, "、")
}

// LocalizeDamageType 灾厄伤害类型（Melee/Ranged/Rogue…，可能用 / 并列）。
func LocalizeDamageType(raw string) string {
	return localizeTokens(raw, "/", damageTypeZH, "、")
}

// LocalizeStage 阶段（pre-hardmode/hardmode）。
func LocalizeStage(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !hasLatin(raw) {
		return raw
	}
	if z, ok := stageZH[strings.ToLower(raw)]; ok {
		return z
	}
	return raw
}

// LocalizeEnvironment 生物群落/事件环境（如 Surface+Night、Underground/Cavern）。
// 用 / 表示“或”，+ 表示“同时”，翻译后保留分隔关系。
func LocalizeEnvironment(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	segments := strings.Split(raw, "/")
	out := make([]string, 0, len(segments))
	for _, seg := range segments {
		tokens := strings.Split(seg, "+")
		translated := make([]string, 0, len(tokens))
		for _, t := range tokens {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			if !hasLatin(t) {
				translated = append(translated, t)
				continue
			}
			if z, ok := environmentZH[strings.ToLower(t)]; ok {
				translated = append(translated, z)
			} else {
				translated = append(translated, t)
			}
		}
		if len(translated) > 0 {
			out = append(out, strings.Join(translated, "·"))
		}
	}
	return strings.Join(out, "/")
}

// LocalizeStation 合成站/环境名（如 Iron Anvil、By Hand、Crystal Ball and Lava）。
func LocalizeStation(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !hasLatin(raw) {
		return raw
	}
	if z, ok := stationZH[strings.ToLower(raw)]; ok {
		return z
	}
	// 复合站名（X and Y）逐段翻译兜底
	if parts := strings.Split(raw, " and "); len(parts) == 2 {
		left, lok := stationZH[strings.ToLower(strings.TrimSpace(parts[0]))]
		right, rok := stationZH[strings.ToLower(strings.TrimSpace(parts[1]))]
		if lok && rok {
			return left + "与" + right
		}
	}
	return raw
}
