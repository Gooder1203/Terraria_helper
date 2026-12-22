# Fargo's Mods 数据接入调研（2026-12-21）

> 目标：把 Fargo（法狗）接入现有 `source` 单表方案，与 vanilla/calamity 共存。
> 数据源：官方 wiki `fargosmods.wiki.gg`（MediaWiki 1.43.6，Cargo API 可用，必须带 User-Agent）。
> 本文是写脚本前的字段映射依据，踩坑记录在末尾。

## 一、数据源总览

| Cargo 表 | 行数 | 用途 | 备注 |
|---|---:|---|---|
| `Items` | 832 | 物品主表（含属性/tooltip/图片） | 45 字段，比灾厄友好得多，接近原版 |
| `Recipes` | 1408 | 配方 | 分隔符 ‡（U+2021），与灾厄相同 |
| `Imageinfo` | 1004 | 页面图片清单 | **不是物品图标映射**，见下文坑 4 |
| `_pageData` | 7125 | MediaWiki 页面数据 | 无直接用处 |

**没有** `Drops` 表，**没有** `NPCs` Cargo 表（查询直接 MWException）。

## 二、字段映射（Fargo → 现有 schema）

### Items 表 → `items`（source='fargo'）

已在 API 实测可读的字段（一次请求不要超过 4~5 个字段，见坑 1）：

| Fargo 字段 | 类型 | 映射到 items 列 | 说明 |
|---|---|---|---|
| `name` | String | `name` | 页面显示名，如 "A Bee In My Nation" |
| `internal_name` | String | `source_id` | 内部类名，如 `Abeemination2`，比页面名稳定 |
| `tooltip` | Wikitext | `description` | 英文描述，需清洗 `[[...]]`、HTML、`<br/>` |
| `type` / `type2` / `type3` | String | `type` | 三个类型拼接，如 "Accessory / Crafting material" |
| `damage` | Integer | `damage` | 武器伤害（部分为空） |
| `defense` | Integer | `defense` | 防御 |
| `critical` | String | `crit` | **不是 `crit`**！查 `crit` 会 MWException |
| `knockback` | String | `knockback` | 文本，需清洗 |
| `usetime` | Integer | `use_time` | |
| `rare` | String | `rare` | 稀有度数字文本 |
| `sell` | String | `sell` | HTML 金币格式，清洗后取 `data-info` 铜币数 |
| `image` | Wikitext | `image_url` | `[[File:xxx.png]]`，需经 imageinfo API 转真实 URL |
| `buy` / `stack` / `setbonus` / `bonus` / `damagetype` / `pick` / `axe` / `hammer` / `mana` / `life` / `velocity` / `consumable` / `placeable` | 混合 | 暂不入库 | 现有表无对应列，留待以后扩展 |

### Recipes 表 → `recipes` + `recipe_ingredients`

| Fargo 字段 | 映射到 | 说明 |
|---|---|---|
| `result` | `result_item_id` | 按物品名查内部 id |
| `amount` | `result_count` | 默认 1 |
| `station` | `station` | 制作站，如 "Work Bench" |
| `ings` | `recipe_ingredients` | `‡名‡数量^‡名‡数量`，与灾厄 `parseIngs` 完全兼容 |
| `_pageName` | — | 过滤 `Module:` 开头的噪声行（灾厄脚本已有 `isRealPage`） |

**导入顺序**（沿用灾厄三趟）：
1. 从 Items 表灌 `items`（拿内部 id 映射）
2. 从 Recipes 的 result/ings 收集遗漏物品名补灌
3. 灌 `recipes` + `recipe_ingredients`（用映射填内部 id）

### 掉落 / NPC

- Cargo 无 Drops/NPCs 表，但 **Boss 页 wikitext 里有 `{{npc infobox}}` 模板，内含掉落行**，格式如：
  `| Abominable Energy | 15-30 | 100% @normal`
  `| Abominationn Relic | 1 | {{modes|eternity=100%|master=100%}} #emode`
- 可用 `action=parse&prop=wikitext` 抓 Boss 页 → 解析 infobox 掉落 → 灌 `drops`（source='fargo'）。
- 战斗数值在 infobox 的 `life = {{modes|normal=750,000|expert=3,000,000|master=4,500,000|masochist=4,050,000}}` 等字段，格式复杂，建议先灌 `npcs` 基础字段 + 把原文存 `documents`，不硬塞数值列。

## 三、永恒模式（Eternity Mode）

- 共 **35 个**相关页面，其中 Boss 专题页约 24 个（`XXX (Eternity Mode)`），另有总览页 `Eternity Mode`、`Eternity Mode/Boss Changes`、`Eternity Mode/General Changes`、`Eternity Mode/Enemy Changes`。
- 每个 Boss 页正文有 `===[[Eternity Mode|{{Masomode|Eternity Mode}}}}===` 段落，描述机制改动。
- 策略：用 `action=query&list=search` 找页面 → `action=parse&prop=wikitext` 或 `prop=extracts` 取正文 → 切块入 `documents`（source='fargo_eternity'），复用 `search_guides` 检索链路。

## 四、中文名来源

- **fandom 中文 wiki**（`terraria-mods.fandom.com/zh/wiki/Fargo/...`）：网络完全不通（HTTP 000），放弃。
- **GitHub zh-Hans 汉化包**：搜索无结果，未找到 Fargo 官方/社区 hjson 本地化。
- **结论**：832 个物品名 + tooltip 只能靠 **DeepSeek 批量翻译**（已验证 `deepseek-v4-flash` 可用），脚本设计要点：
  - 只填空 `name_zh`，不覆盖已有值（幂等）
  - 用 `internal_name` 当稳定 key，避免页面名变更
  - 分批（如 50 个/次）+ 限速，输出 JSON 严格校验
  - 保留英文原名在 `name` / `source_id`，翻译失败不阻塞

## 五、踩坑清单

1. **Cargo `fields` 一次不能超过 4~5 个**：`damage,defense,crit,knockback,usetime` 一起查会 MWException；拆成小批即可。
2. **`crit` 字段不存在**：表字段是 `critical`，查 `crit` 必 MWException。
3. **`internal_name` 的 API 返回 key 是 `internal name`（带空格）**：Go 结构体 tag 要写 `json:"internal name"`。
4. **`Imageinfo` 表不是物品图标映射**：它是页面里出现过的所有图片（地图图标、Boss 图等）。物品图标走 `Items.image` 字段的 `[[File:x.png]]` → 拼 `titles=File:x.png` 查 `prop=imageinfo&iiprop=url`（与灾厄图片脚本相同）。
5. **wiki.gg 必须带 User-Agent**，否则 MWException。
6. **fandom 中文 wiki 访问不通**，中文名只能 LLM 翻译。
7. **配方 `_pageName` 有 `Module:Recipes` 噪声行**，需过滤（灾厄 `isRealPage` 已覆盖）。
