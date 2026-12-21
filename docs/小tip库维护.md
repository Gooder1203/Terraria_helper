# 小 tip 库维护

加载气泡里随机蹦的小 tip 来自数据库 `tips` 表（后端 `AssistantService.Tips()` → `AllTips()`），前端启动时拉一次全量缓存在内存，排除最近 10 条后随机抽取。

## 迭代更新文案

文案清单写在 `scripts/seed_tips.go` 的 `tips` 切片里，改完执行：

```powershell
$env:TERRARIA_DSN = "你的数据库连接串"
go run ./scripts/seed_tips.go            # 默认只追加库里没有的新 tip，不删旧内容
go run ./scripts/seed_tips.go -reset     # 清空 tips 表，整体替换为脚本里的完整清单
```

看到「完成：脚本清单 N 条，新增 M 条……」即成功。表不存在时脚本会自动 `CREATE TABLE IF NOT EXISTS tips`。

## 注意

- 文案尽量是一句话、说人话的小知识或使用提示；事实以原版 Wiki / 灾厄中文维基为准，拿不准的别写进去。
- 前端 `frontend/src/main.ts` 的 `FALLBACK_TIPS` 只在数据库还没拉到时兜底，一般不用动；换了风格可顺手同步。
- 小 tip 在加载满 1 秒后蹦一条，**独立定时**，不会被查库进度行（`answer:status`）或流式回答打断逻辑影响。
