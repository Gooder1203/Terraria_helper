# Boss 样图（回答底部画廊）

> 2026-12-20。需求：把以前「底部样图」的想法加回来，但**专门给 Boss**——问到 Boss 时在回答底部（「小知识」段所在气泡的末尾）展示 Boss 样图，比 16px 的物品内联图大，且按行多列排，不要一列长条。

## 数据链路

### 1. `npcs.image_url`

- 新列 `image_url VARCHAR(512)`，存本地图片地址（`/bosses/xxx`）。
- 应用启动（`kb.NewMySQLRepository`）与抓图脚本都会检查并按需 `ALTER TABLE npcs ADD COLUMN image_url ...`，老库无需手跑 SQL。

### 2. 抓图脚本 `scripts/fetch_npc_images.go`

```powershell
$env:TERRARIA_DSN = "..."
go run ./scripts/fetch_npc_images.go
```

- **原版**（`source='vanilla'`）：只处理 `type` 含 `boss` 的行。用 Terraria 中文 Wiki Cargo `NPCs.npcid, NPCs.image` 批量取图片文件名（如 `Eye of Cthulhu (Phase 1).gif`）。
- **灾厄**（`source='calamity'`）：灾厄 Wiki 没有 NPC Cargo 表；批量抓 `prop=revisions`，解析每页第一块 `{{npc infobox}}`：
  - `type` 字段回填 `npcs.type`（原为空字符串；现在 Boss 页是 `Boss`，其余为 `Enemy` 等）；
  - 图片优先取 `| image =` / `| imagealt = [[File:...]]`，没有则用「页面名.png / 页面名.gif」（如 `Calamitas Clone.png`）；
  - 灾厄 Wiki 很多图是共享自 terraria.wiki.gg（如 `Moon Lord.png`），下载时先试 calamitymod 域名，404 自动回退 terraria.wiki.gg。
- 只给 `type` 含 `boss` 的 NPC 下载图片；图片存 `frontend/public/bosses/`，命名 `<source>_<id>_<slug>.<ext>`，库里写 `/bosses/...`。
- 幂等：本地已存在非空文件就跳过下载；DB 已有 `image_url` 的 Boss 不再抓。
- 抓完**要重新 `wails3 build`**，因为图片靠 `go:embed all:frontend/dist` 打进 exe。

## 后端采集（`assistantservice.go`）

- 新增 `BossCard { ID, NameZH, Name, ImageURL, SourceURL }`，`AnswerDTO` 加字段 `Bosses []BossCard`。
- `collectBoss(ans, npc)`：`type` 含 `boss` 且 `image_url` 非空才收；**按中文名优先（无中文名用英文名）去重**——同一 Boss 的原版/灾厄双记录、以及月亮领主 头/手/核心（同中文页名 `月亮领主`）只留第一条（低 ID 主条目）。
- 挂钩位置：
  - `search_npcs`：结果里每个 Boss 自动收集；
  - `drops_from_npc`：按 `npc_id` 取 NPC，是 Boss 就收集；
  - `search_guides`：用清洗后的关键词做一次 `SearchNPCs`，命中 Boss 就顺带收集（覆盖「星神游龙怎么召唤」这类只查攻略不问数值的问题）；关键词泛命中超过 3 个 Boss 时只保留**完全同名**的，避免铺一屏图。

## 前端渲染（`frontend/src/main.ts` + `style.css`）

- `ChatMsg` 的 bot 消息加 `bosses?: BossCard[]`，随对话记录一起持久化。
- `buildAnswerEl(text, items, bosses)`：正文和内联物品小图照旧，最后 `buildBossGallery(bosses)` 追加到气泡底部：
  - `.boss-gallery`：`display:flex; flex-wrap:wrap` —— 自动按行排，一行放多个；
  - `.boss-tile`：92px 宽卡片（图片 72×72，`object-fit:contain` + `image-rendering:pixelated`），下方是 10px 中文名，整卡可点跳 wiki；
  - 图片加载失败自动移除该卡；全空则整块移除。
  - 比 16px 的 `.inline-item-img` 大得多。
- 流式输出时同样等完整结果返回后由 `recordMsg` 一次性重绘，Boss 图随最终消息出现。

## 边界

- 只展示 `type` 含 `boss` 的 NPC；小怪、非 Boss 不显示。
- 原版多部位 Boss 的样图取第一条主条目（如月总为头部 `Moon Lord's Head.gif`），不会把三部位都铺出；需要看部位图可点开 wiki。
- 没有写到 `type`（脚本没跑过）或图片下载失败时，不显示画廊，不影响回答。
- 图片是 wiki 官方精灵图，非游戏内截图；本地化后离线可用。
