package main

import (
	"context"
	"strings"
	"testing"

	"Terraria_helper/internal/kb"
)

// newSourcesStub 构造测试用：物品 20（灾厄，可合成 + 微光 + 掉落）、
// 物品 21（原版，仅配方）、物品 22（仅掉落）、物品 23（仅微光）。
func newSourcesStub() *playModeStubRepo {
	r := newPlayModeStubRepo()
	r.items[20] = kb.Item{ID: 20, Source: "calamity", Name: "Star Gun", NameZH: "星旋机枪", ImageURL: "/items/20.png", DamageType: "ranged", Stage: "hardmode", SourceURL: "https://example.invalid/20"}
	r.items[21] = kb.Item{ID: 21, Source: "vanilla", Name: "Vanilla Bow", NameZH: "原版弓"}
	r.items[22] = kb.Item{ID: 22, Source: "calamity", Name: "Drop Only", NameZH: "仅掉落物"}
	r.items[23] = kb.Item{ID: 23, Source: "calamity", Name: "Shimmer Only", NameZH: "仅嬗变物"}
	r.npcs = map[int]kb.NPC{
		100: {ID: 100, Source: "calamity", Name: "Star Lord", NameZH: "星神游龙", Type: "boss", Stage: "hardmode", ImageURL: "/bosses/100.png"},
		101: {ID: 101, Source: "calamity", Name: "Star Slime", NameZH: "星史莱姆", Type: "enemy", Stage: "pre-hardmode"},
		102: {ID: 102, Source: "vanilla", Name: "Vanilla Boss", NameZH: "原版首领", Type: "boss"},
	}
	r.recipes = []kb.Recipe{
		{ID: 101, Source: "calamity", ResultItemID: 20, ResultCount: 2, Station: "Ancient Manipulator",
			Ingredients: []kb.Ingredient{{ItemID: 4, Count: 3}}},
		{ID: 102, Source: "vanilla", ResultItemID: 20, ResultCount: 1, Station: "Iron Anvil",
			Ingredients: []kb.Ingredient{{ItemID: 3, Count: 9}}},
		{ID: 103, Source: "calamity", ResultItemID: 20, ResultCount: 1, Station: "Shimmer Transmutation",
			Ingredients: []kb.Ingredient{{ItemID: 4, Count: 1}}},
		{ID: 104, Source: "vanilla", ResultItemID: 21, ResultCount: 1, Station: "Iron Anvil",
			Ingredients: []kb.Ingredient{{ItemID: 3, Count: 1}}},
		{ID: 105, Source: "calamity", ResultItemID: 23, ResultCount: 1, Station: "Shimmer",
			Ingredients: []kb.Ingredient{{ItemID: 4, Count: 1}}},
	}
	r.drops = []kb.Drop{
		{ID: 201, Source: "calamity", NPCID: 101, ItemID: 20, QuantityMin: 1, QuantityMax: 3, RateText: "5%", Normal: true, Expert: true, Master: true},
		{ID: 202, Source: "calamity", NPCID: 100, ItemID: 20, QuantityMin: 1, QuantityMax: 1, RateText: "25%", Normal: true},
		{ID: 203, Source: "vanilla", NPCID: 102, ItemID: 20, QuantityMin: 1, QuantityMax: 1, RateText: "100%", Normal: true, Expert: true, Master: true},
		{ID: 204, Source: "calamity", NPCID: 101, ItemID: 22, QuantityMin: 2, QuantityMax: 2, RateText: "12.5%", Normal: true},
	}
	return r
}

func TestItemSourcesAggregatesAndFilters(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	svc.SetPlayMode("calamity")

	view, err := svc.GetItemSources(20)
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != playModeCalamity || view.ModeLabel != "灾厄" {
		t.Fatalf("版本字段错误: %+v", view)
	}
	if view.Type != "远程" || view.Stage != "困难模式" || view.Source != "灾厄" {
		t.Fatalf("物品标签应中文化: %+v", view)
	}
	// 普通合成只留灾厄那条，且去重；微光单独放 Shimmers；原版配方不混入
	if len(view.Crafts) != 1 || view.Crafts[0].Station != "远古操纵机" || view.Crafts[0].ResultCount != 2 {
		t.Fatalf("普通合成筛选错误: %+v", view.Crafts)
	}
	if len(view.Shimmers) != 1 || !view.Shimmers[0].Shimmer {
		t.Fatalf("微光嬗变应单独列出: %+v", view.Shimmers)
	}
	// 掉落只留灾厄来源（2 条），按阶段排序：困难模式前（5%）在前，困难模式（25% 首领）在后
	if len(view.Drops) != 2 {
		t.Fatalf("掉落筛选错误: %+v", view.Drops)
	}
	if view.Drops[0].NPCID != 101 || view.Drops[0].RatePercent != 5 || view.Drops[0].Kind != "怪物" || view.Drops[0].NPCStage != "困难模式前" {
		t.Fatalf("第一条掉落错误: %+v", view.Drops[0])
	}
	if view.Drops[0].NPCNameZH != "星史莱姆" {
		t.Fatalf("掉落怪物信息错误: %+v", view.Drops[0])
	}
	if view.Drops[1].NPCID != 100 || view.Drops[1].RatePercent != 25 || !view.Drops[1].IsBoss || view.Drops[1].Kind != "首领" {
		t.Fatalf("掉落排序/解析错误: %+v", view.Drops[1])
	}
	if view.Drops[1].NPCNameZH != "星神游龙" || view.Drops[1].NPCStage != "困难模式" {
		t.Fatalf("掉落怪物信息错误: %+v", view.Drops[1])
	}
	if len(view.Drops[1].NPCName) == 0 || view.Drops[1].NPCImageURL != "/bosses/100.png" {
		t.Fatalf("掉落怪物名称/样图缺失: %+v", view.Drops[1])
	}
	if !strings.Contains(view.Advice, "优先合成") || !strings.Contains(view.Advice, "星神游龙") || !strings.Contains(view.Advice, "25%") {
		t.Fatalf("获取建议错误: %s", view.Advice)
	}

	text := formatItemSourcesText(view)
	for _, want := range []string{"当前游玩版本：灾厄", "【合成】", "远古操纵机", "【微光嬗变】", "不参与普通合成树", "【掉落】", "星神游龙", "25%", "获取建议"} {
		if !strings.Contains(text, want) {
			t.Fatalf("工具文本缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "原版弓") || strings.Contains(text, "Iron Anvil") {
		t.Fatalf("灾厄模式结果混入原版配方: %s", text)
	}
}

func TestItemSourcesPlayModeSwitch(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	svc.SetPlayMode("vanilla")

	view, err := svc.GetItemSources(20)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Crafts) != 1 || view.Crafts[0].Source != "原版" {
		t.Fatalf("原版模式应只含原版合成: %+v", view.Crafts)
	}
	if len(view.Shimmers) != 0 {
		t.Fatalf("原版模式不应含灾厄微光配方: %+v", view.Shimmers)
	}
	if len(view.Drops) != 1 || view.Drops[0].NPCID != 102 || view.Drops[0].RatePercent != 100 {
		t.Fatalf("原版模式掉落筛选错误: %+v", view.Drops)
	}
	if !strings.Contains(view.Advice, "优先合成") || !strings.Contains(view.Advice, "原版首领") {
		t.Fatalf("原版获取建议错误: %s", view.Advice)
	}
}

func TestItemSourcesFallbacks(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	svc.SetPlayMode("calamity")

	// 仅掉落
	dropOnly, err := svc.GetItemSources(22)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropOnly.Crafts) != 0 || len(dropOnly.Drops) != 1 || dropOnly.Drops[0].RatePercent != 12.5 {
		t.Fatalf("仅掉落物品解析错误: %+v", dropOnly)
	}
	if !strings.Contains(dropOnly.Advice, "主要靠掉落") || !strings.Contains(dropOnly.Advice, "星史莱姆") {
		t.Fatalf("仅掉落建议错误: %s", dropOnly.Advice)
	}

	// 仅微光
	shimmerOnly, err := svc.GetItemSources(23)
	if err != nil {
		t.Fatal(err)
	}
	if len(shimmerOnly.Crafts) != 0 || len(shimmerOnly.Shimmers) != 1 {
		t.Fatalf("仅微光物品解析错误: %+v", shimmerOnly)
	}
	if !strings.Contains(shimmerOnly.Advice, "微光嬗变") || !strings.Contains(shimmerOnly.Advice, "不参与合成树") {
		t.Fatalf("仅微光建议错误: %s", shimmerOnly.Advice)
	}

	// 无任何途径（未录入物品的掉落/配方）
	svc.repo.(*playModeStubRepo).items[24] = kb.Item{ID: 24, Source: "calamity", Name: "Unknown Thing", NameZH: "未知物品"}
	none, err := svc.GetItemSources(24)
	if err != nil {
		t.Fatal(err)
	}
	if len(none.Crafts) != 0 || len(none.Shimmers) != 0 || len(none.Drops) != 0 {
		t.Fatalf("无途径物品不应有来源: %+v", none)
	}
	if !strings.Contains(none.Advice, "暂未收录") {
		t.Fatalf("无途径建议错误: %s", none.Advice)
	}

	// 非法/不存在的物品
	if _, err := svc.GetItemSources(0); err == nil {
		t.Fatalf("itemID=0 应报错")
	}
	if _, err := svc.GetItemSources(9999); err == nil {
		t.Fatalf("不存在的物品应报错")
	}
}

func TestParseRatePercent(t *testing.T) {
	cases := map[string]float64{
		"25%":           25,
		"12.5%":         12.5,
		"1/100 (1%)":    1,
		"1/10":          -1,
		"":              -1,
		"150%":          100,
		"未标注":           -1,
		"50% in expert": 50,
	}
	for in, want := range cases {
		if got := parseRatePercent(in); got != want {
			t.Fatalf("parseRatePercent(%q)=%v want %v", in, got, want)
		}
	}
}

func TestGetItemDetailHarmonizedWithPlayMode(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	svc.SetPlayMode("calamity")

	d, err := svc.GetItemDetail(20)
	if err != nil {
		t.Fatal(err)
	}
	// 展示框：普通合成只剩灾厄配方（不含原版、不含微光）；微光只在获取途径卡里
	if len(d.MadeFrom) != 1 || d.MadeFrom[0].Station != "远古操纵机" {
		t.Fatalf("展示框配方未按版本/微光过滤: %+v", d.MadeFrom)
	}
	if len(d.MadeFrom[0].Ingredients) != 1 || d.MadeFrom[0].Ingredients[0].ID != 4 || d.MadeFrom[0].Ingredients[0].Count != 3 {
		t.Fatalf("展示框材料错误: %+v", d.MadeFrom[0].Ingredients)
	}
	if !d.HasSources {
		t.Fatalf("有合成/微光/掉落时应标记 HasSources")
	}
	// UsedIn：材料 4 参与的配方有灾厄配方 101/105 与原版配方 104（不同产物），这里按配方来源过滤
	d4, err := svc.GetItemDetail(4)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range d4.UsedIn {
		if u.ID == 21 {
			t.Fatalf("灾厄模式 UsedIn 不应含原版配方产物: %+v", d4.UsedIn)
		}
	}

	// 只有原版配方的物品在灾厄模式下：展示框不显示配方，也不显示获取途径入口
	svc2 := NewAssistantService(newSourcesStub(), nil)
	svc2.SetPlayMode("calamity")
	d21, err := svc2.GetItemDetail(21)
	if err != nil {
		t.Fatal(err)
	}
	if len(d21.MadeFrom) != 0 || d21.HasSources {
		t.Fatalf("灾厄模式下原版物品不应有配方/获取途径: %+v", d21)
	}
}

func TestItemSourcesToolAndPrompt(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	ctx := context.Background()
	svc.SetPlayMode("calamity")

	var ans AnswerDTO
	out, err := svc.runTool(ctx, "item_sources", `{"item_id":20}`, &ans)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "星旋机枪") || !strings.Contains(out, "【微光嬗变】") || !strings.Contains(out, "星神游龙") {
		t.Fatalf("item_sources 工具输出错误:\n%s", out)
	}
	if len(ans.Items) == 0 {
		t.Fatalf("item_sources 应把目标物品收进卡片")
	}

	// 工具列表包含 item_sources
	found := false
	for _, tool := range svc.tools() {
		if tool.Function.Name == "item_sources" {
			found = true
			if !strings.Contains(tool.Function.Description, "获取途径") || !strings.Contains(tool.Function.Description, "微光嬗变") {
				t.Fatalf("item_sources 工具描述缺少要点: %s", tool.Function.Description)
			}
		}
	}
	if !found {
		t.Fatalf("tools() 缺少 item_sources")
	}
	if got := toolStatusText("item_sources", `{"item_id":20}`); got != "正在整理获取途径" {
		t.Fatalf("工具状态文案错误: %s", got)
	}
}

func TestItemSourcesDifficultyAndPlatformFilter(t *testing.T) {
	r := newPlayModeStubRepo()
	r.items[30] = kb.Item{ID: 30, Source: "vanilla", Name: "Broken Hero Sword", NameZH: "断裂英雄剑"}
	r.npcs = map[int]kb.NPC{
		301: {ID: 301, Source: "vanilla", Name: "Mothron", NameZH: "蛾怪", Type: "enemy", Stage: "hardmode"},
		302: {ID: 302, Source: "vanilla", Name: "Swamp Thing", NameZH: "沼泽怪", Type: "enemy", Stage: "hardmode"},
		303: {ID: 303, Source: "vanilla", Name: "Modern Mob", NameZH: "现代怪", Type: "enemy", Stage: "pre-hardmode"},
	}
	r.drops = []kb.Drop{
		{ID: 301, Source: "vanilla", NPCID: 301, ItemID: 30, RateText: "普通 25% / 专家·大师 43.75%", Normal: true, Expert: true, Master: true},
		{ID: 302, Source: "vanilla", NPCID: 302, ItemID: 30, RateText: "0.4% (前代主机版、和3DS版)", Normal: true, Expert: true, Master: true},
		{ID: 303, Source: "vanilla", NPCID: 303, ItemID: 30, RateText: "1% (电脑版、主机版、和移动版)0.5% (前代主机版、和3DS版)", Normal: true},
	}
	svc := NewAssistantService(r, nil)
	svc.SetPlayMode("vanilla")

	cases := []struct {
		diff, wantRate, wantAdvice string
	}{
		{"normal", "25%", "普通难度"},
		{"expert", "43.75%", "专家难度"},
		{"master", "43.75%", "大师难度"},
	}
	for _, c := range cases {
		view, err := svc.GetItemSourcesForDifficulty(30, c.diff)
		if err != nil {
			t.Fatal(err)
		}
		if view.Difficulty != c.diff || view.DifficultyLabel == "" {
			t.Fatalf("难度字段错误: %+v", view)
		}
		// 旧平台限定（沼泽怪 0.4%）必须被过滤，只剩 2 条
		if len(view.Drops) != 2 {
			t.Fatalf("难度 %s 掉落数错误: %+v", c.diff, view.Drops)
		}
		for _, d := range view.Drops {
			if d.NPCID == 302 {
				t.Fatalf("旧平台限定掉落不应出现: %+v", d)
			}
			if d.NPCID == 301 && (d.RateText != c.wantRate || d.RatePercent != 25 && c.diff == "normal" || d.RatePercent != 43.75 && c.diff != "normal") {
				t.Fatalf("难度 %s 蛾怪掉率错误: %+v", c.diff, d)
			}
			if d.NPCID == 303 && d.RateNote != "旧平台 0.5%" {
				t.Fatalf("平台差异说明缺失: %+v", d)
			}
		}
		if !strings.Contains(view.Advice, c.wantAdvice) || !strings.Contains(view.Advice, c.wantRate) {
			t.Fatalf("难度 %s 获取建议错误: %s", c.diff, view.Advice)
		}
		if !strings.Contains(formatItemSourcesText(view), "当前难度") {
			t.Fatalf("工具文本缺少难度说明")
		}
	}
}

func TestSetPlayDifficultyNormalize(t *testing.T) {
	svc := NewAssistantService(newSourcesStub(), nil)
	if got := svc.GetPlayDifficulty(); got != "normal" {
		t.Fatalf("默认难度应为 normal，实际 %q", got)
	}
	if got := svc.SetPlayDifficulty("复仇"); got != "expert" {
		t.Fatalf("复仇应归一为 expert，实际 %q", got)
	}
	if got := svc.SetPlayDifficulty("大师"); got != "master" {
		t.Fatalf("大师应归一为 master，实际 %q", got)
	}
	if got := svc.SetPlayDifficulty("未知"); got != "normal" {
		t.Fatalf("未知难度应退回 normal，实际 %q", got)
	}
}
