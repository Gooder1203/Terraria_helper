// sources.go 获取途径卡：把某物品在当前游玩版本下的全部获取方式聚合到一处
// （普通合成、微光嬗变、怪物掉落），并给出一句获取建议。
// 与展示框的职责分开：展示框只负责物品本体速览；获取途径卡由悬浮框/合成树里的按钮打开。
package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"Terraria_helper/internal/droprate"
	"Terraria_helper/internal/kb"
	"Terraria_helper/scripts/cnlocalize"
)

// ItemSourceRecipe 获取途径卡里的一种合成/转化方式（普通合成或微光嬗变）。
type ItemSourceRecipe struct {
	Station     string
	Source      string // 原版 / 灾厄
	ResultCount int
	Ingredients []DetailIngredient
	Shimmer     bool
}

// ItemSourceDrop 获取途径卡里的一条怪物掉落来源。
type ItemSourceDrop struct {
	NPCID        int
	NPCNameZH    string
	NPCName      string
	NPCImageURL  string
	NPCStage     string
	NPCSourceURL string
	IsBoss       bool
	Kind         string // 首领 / 怪物
	QuantityMin  int
	QuantityMax  int
	RateText     string  // 当前难度下的掉率文本（用于概率条与展示）
	RateTextFull string  // 原始完整掉率文本（含分难度与平台说明）
	RateNote     string  // 平台/难度补充说明（如「旧平台 0.5%」）
	RatePercent  float64 // 0..100；无法解析时为 -1（前端不画概率条）
	Normal       bool
	Expert       bool
	Master       bool
}

// ItemSourcesView 获取途径接口返回：物品摘要 + 各类来源 + 获取建议。
type ItemSourcesView struct {
	ID              int
	NameZH          string
	Name            string
	ImageURL        string
	Type            string
	Stage           string
	Source          string // 原版 / 灾厄
	SourceURL       string // Wiki 链接
	Mode            string // 当前游玩版本
	ModeLabel       string
	Difficulty      string // 当前难度：normal / expert / master
	DifficultyLabel string // 当前难度中文名
	Crafts          []ItemSourceRecipe // 普通合成（已按版本过滤、去重）
	Shimmers        []ItemSourceRecipe // 微光嬗变（已按版本过滤、去重）
	Drops           []ItemSourceDrop   // 怪物掉落（已按版本与难度过滤）
	Advice          string             // 一句获取建议（中文）
}

// GetItemSources 查询某物品在当前游玩版本与难度下的获取途径（Wails 绑定，前端获取途径卡调用）。
func (a *AssistantService) GetItemSources(itemID int) (ItemSourcesView, error) {
	return a.GetItemSourcesForDifficulty(itemID, a.GetPlayDifficulty())
}

// GetItemSourcesForDifficulty 按指定难度查询获取途径，供难度切换时即时刷新。
func (a *AssistantService) GetItemSourcesForDifficulty(itemID int, difficulty string) (ItemSourcesView, error) {
	return a.buildItemSources(context.Background(), itemID, a.GetPlayMode(), difficulty)
}

func (a *AssistantService) buildItemSources(ctx context.Context, itemID int, mode, difficulty string) (ItemSourcesView, error) {
	if itemID <= 0 {
		return ItemSourcesView{}, fmt.Errorf("物品不存在")
	}
	mode = normalizePlayMode(mode)
	difficulty = normalizePlayDifficulty(difficulty)
	it, err := a.repo.FindItemByID(ctx, itemID)
	if err != nil || it == nil || it.ID == 0 {
		return ItemSourcesView{}, fmt.Errorf("没有找到该物品")
	}
	nameZH := strings.TrimSpace(it.NameZH)
	if nameZH == "" {
		nameZH = it.Name
	}
	view := ItemSourcesView{
		ID:        it.ID,
		NameZH:    nameZH,
		Name:      it.Name,
		ImageURL:  it.ImageURL,
		Type:      craftTypeLabel(it),
		Stage:     cnlocalize.LocalizeStage(it.Stage),
		Source:    craftSourceLabel(it.Source),
		SourceURL: it.SourceURL,
		Mode:            mode,
		ModeLabel:       playModeLabel(mode),
		Difficulty:      difficulty,
		DifficultyLabel: droprate.DifficultyLabel(difficulty),
	}

	// 合成 / 微光嬗变：严格按来源过滤，去重后拆成普通合成和微光嬗变两组
	if raw, err := a.repo.RecipesProducing(ctx, itemID); err == nil {
		kept := make([]kb.Recipe, 0, len(raw))
		for _, rc := range raw {
			if sourceMatchesPlayMode(rc.Source, mode) {
				kept = append(kept, rc)
			}
		}
		for _, rc := range dedupeCraftRecipes(kept) {
			rec := a.sourceRecipeFrom(ctx, rc)
			if rec.Shimmer {
				view.Shimmers = append(view.Shimmers, rec)
			} else {
				view.Crafts = append(view.Crafts, rec)
			}
		}
	}

	// 掉落：按来源过滤，补齐怪物名字/样图/阶段，去重后按阶段、掉率排序
	if rawDrops, err := a.repo.DropsForItem(ctx, itemID); err == nil {
		npcCache := make(map[int]*kb.NPC)
		seen := make(map[string]bool)
		for _, d := range rawDrops {
			if !sourceMatchesPlayMode(d.Source, mode) {
				continue
			}
			key := fmt.Sprintf("%d|%d|%d|%s|%t|%t|%t",
				d.NPCID, d.QuantityMin, d.QuantityMax, d.RateText, d.Normal, d.Expert, d.Master)
			if seen[key] {
				continue
			}
			seen[key] = true

			// 按当前难度挑对应档位；纯旧平台（前代主机版/3DS版）限定条目直接过滤
			rateText, rateFull, rateNote := droprate.Select(d.RateText, difficulty)
			if rateText == "" {
				continue
			}
			drop := ItemSourceDrop{
				NPCID:        d.NPCID,
				QuantityMin:  d.QuantityMin,
				QuantityMax:  d.QuantityMax,
				RateText:     rateText,
				RateTextFull: rateFull,
				RateNote:     rateNote,
				RatePercent:  droprate.Percent(rateText),
				Normal:       d.Normal,
				Expert:       d.Expert,
				Master:       d.Master,
				Kind:         "怪物",
			}
			npc, ok := npcCache[d.NPCID]
			if !ok {
				npc, _ = a.repo.FindNPCByID(ctx, d.NPCID)
				npcCache[d.NPCID] = npc
			}
			if npc != nil && npc.ID != 0 {
				drop.NPCNameZH = strings.TrimSpace(npc.NameZH)
				drop.NPCName = npc.Name
				drop.NPCImageURL = npc.ImageURL
				drop.NPCStage = cnlocalize.LocalizeStage(npc.Stage)
				drop.NPCSourceURL = npc.SourceURL
				drop.IsBoss = strings.Contains(strings.ToLower(npc.Type), "boss")
				if drop.IsBoss {
					drop.Kind = "首领"
				}
				if drop.NPCNameZH == "" {
					drop.NPCNameZH = npc.Name
				}
			}
			if drop.NPCNameZH == "" && drop.NPCName == "" {
				drop.NPCName = fmt.Sprintf("怪物 #%d", d.NPCID)
				drop.NPCNameZH = drop.NPCName
			}
			view.Drops = append(view.Drops, drop)
		}
		sort.Slice(view.Drops, func(i, j int) bool {
			a, b := view.Drops[i], view.Drops[j]
			ra, rb := sourceStageRank(a.NPCStage), sourceStageRank(b.NPCStage)
			if ra != rb {
				return ra < rb
			}
			if a.RatePercent != b.RatePercent {
				return a.RatePercent > b.RatePercent
			}
			return a.NPCID < b.NPCID
		})
	}

	view.Advice = buildSourcesAdvice(view)
	return view, nil
}

// sourceRecipeFrom 把 kb.Recipe 转成获取途径卡用的配方 DTO。
func (a *AssistantService) sourceRecipeFrom(ctx context.Context, rc kb.Recipe) ItemSourceRecipe {
	resultCount := rc.ResultCount
	if resultCount < 1 {
		resultCount = 1
	}
	rec := ItemSourceRecipe{
		Station:     cnlocalize.LocalizeStation(rc.Station),
		Source:      craftSourceLabel(rc.Source),
		ResultCount: resultCount,
		Shimmer:     isShimmerStation(rc.Station),
	}
	for _, ing := range rc.Ingredients {
		if ing.Count <= 0 {
			continue
		}
		rec.Ingredients = append(rec.Ingredients, a.detailIngredient(ctx, ing.ItemID, ing.Count))
	}
	return rec
}

// parseRatePercent 从掉率文本里解析百分比数值（用于前端概率条）；解析不到返回 -1。
func parseRatePercent(text string) float64 {
	return droprate.Percent(text)
}

func sourceStageRank(stage string) int {
	switch strings.TrimSpace(stage) {
	case "困难模式前":
		return 0
	case "困难模式":
		return 1
	case "":
		return 3
	default:
		return 2
	}
}

func sourceDropNPCName(d ItemSourceDrop) string {
	if n := strings.TrimSpace(d.NPCNameZH); n != "" {
		return n
	}
	if n := strings.TrimSpace(d.NPCName); n != "" {
		return n
	}
	return fmt.Sprintf("怪物 #%d", d.NPCID)
}

// bestSourceDrop 取掉率最高的一条掉落（全部未标注掉率时取排序后的第一条）。
func bestSourceDrop(drops []ItemSourceDrop) (ItemSourceDrop, bool) {
	if len(drops) == 0 {
		return ItemSourceDrop{}, false
	}
	best := drops[0]
	for _, d := range drops[1:] {
		if d.RatePercent > best.RatePercent {
			best = d
		}
	}
	return best, true
}

// buildSourcesAdvice 生成一句获取建议：合成优先，其次微光嬗变，再次掉落。
func buildSourcesAdvice(v ItemSourcesView) string {
	if len(v.Crafts) > 0 {
		rc := v.Crafts[0]
		station := rc.Station
		if station == "" {
			station = "徒手合成"
		}
		msg := fmt.Sprintf("优先合成：在%s制作，每次产出 %d 个", station, rc.ResultCount)
		if len(v.Crafts) > 1 {
			msg += fmt.Sprintf("（共 %d 种合成配方）", len(v.Crafts))
		}
		if best, ok := bestSourceDrop(v.Drops); ok {
			msg += fmt.Sprintf("；也可以刷%s掉落（%s）", sourceDropNPCName(best), sourceDropRateLabel(best))
		}
		return msg
	}
	if len(v.Shimmers) > 0 {
		if best, ok := bestSourceDrop(v.Drops); ok {
			return fmt.Sprintf("可通过微光嬗变转化，或刷%s掉落（%s）；微光嬗变不属于普通合成，不参与合成树",
				sourceDropNPCName(best), sourceDropRateLabel(best))
		}
		return "只能通过微光嬗变转化获得（不属于普通合成，不参与合成树）"
	}
	if best, ok := bestSourceDrop(v.Drops); ok {
		diffTag := ""
		if v.DifficultyLabel != "" {
			diffTag = "（" + v.DifficultyLabel + "难度）"
		}
		msg := fmt.Sprintf("主要靠掉落%s：推荐刷%s（%s）", diffTag, sourceDropNPCName(best), sourceDropRateLabel(best))
		if len(v.Drops) > 1 {
			msg += fmt.Sprintf("，共 %d 条掉落来源", len(v.Drops))
		}
		return msg
	}
	return fmt.Sprintf("当前游玩版本（%s）暂未收录该物品的合成或掉落途径，可查看 Wiki 或切换游玩版本后再查", v.ModeLabel)
}

func sourceDropRateLabel(d ItemSourceDrop) string {
	label := strings.TrimSpace(d.RateText)
	if label == "" {
		label = "掉率未标注"
	}
	if note := strings.TrimSpace(d.RateNote); note != "" {
		label += "（" + note + "）"
	}
	return label
}

// formatItemSourcesText 把获取途径缩成给 LLM 看的纯文本（全中文，不含内部 ID）。
func formatItemSourcesText(v ItemSourcesView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "当前游玩版本：%s（严格按来源过滤）\n", v.ModeLabel)
	if v.DifficultyLabel != "" {
		fmt.Fprintf(&b, "当前难度：%s（掉率已按该难度取对应档位，旧平台限定已过滤）\n", v.DifficultyLabel)
	}
	fmt.Fprintf(&b, "物品：%s\n", v.NameZH)
	meta := make([]string, 0, 3)
	if v.Type != "" {
		meta = append(meta, v.Type)
	}
	if v.Stage != "" {
		meta = append(meta, v.Stage)
	}
	if v.Source != "" {
		meta = append(meta, v.Source)
	}
	if len(meta) > 0 {
		fmt.Fprintf(&b, "标签：%s\n", strings.Join(meta, " · "))
	}
	if len(v.Crafts) > 0 {
		b.WriteString("【合成】\n")
		for _, rc := range v.Crafts {
			station := rc.Station
			if station == "" {
				station = "徒手合成"
			}
			fmt.Fprintf(&b, "- 在%s合成，每次产出 %d 个，材料：", station, rc.ResultCount)
			for i, ing := range rc.Ingredients {
				if i > 0 {
					b.WriteString("、")
				}
				fmt.Fprintf(&b, "%s x%d", detailIngredientName(ing), ing.Count)
			}
			b.WriteString("\n")
		}
	} else {
		b.WriteString("【合成】当前版本没有普通合成配方\n")
	}
	if len(v.Shimmers) > 0 {
		b.WriteString("【微光嬗变】（不参与普通合成树）\n")
		for _, rc := range v.Shimmers {
			fmt.Fprintf(&b, "- 微光嬗变，每次产出 %d 个，材料：", rc.ResultCount)
			for i, ing := range rc.Ingredients {
				if i > 0 {
					b.WriteString("、")
				}
				fmt.Fprintf(&b, "%s x%d", detailIngredientName(ing), ing.Count)
			}
			b.WriteString("\n")
		}
	}
	if len(v.Drops) > 0 {
		b.WriteString("【掉落】\n")
		for _, d := range v.Drops {
			amount := fmt.Sprintf("%d", d.QuantityMin)
			if d.QuantityMax > d.QuantityMin {
				amount = fmt.Sprintf("%d-%d", d.QuantityMin, d.QuantityMax)
			}
			diff := make([]string, 0, 3)
			if d.Normal {
				diff = append(diff, "普通")
			}
			if d.Expert {
				diff = append(diff, "专家")
			}
			if d.Master {
				diff = append(diff, "大师")
			}
			diffText := ""
			if len(diff) > 0 {
				diffText = "，适用难度：" + strings.Join(diff, "/")
			}
			stage := ""
			if d.NPCStage != "" {
				stage = "（" + d.NPCStage + "）"
			}
			fmt.Fprintf(&b, "- %s%s（%s）：数量 %s，掉率 %s%s\n",
				sourceDropNPCName(d), stage, d.Kind, amount, sourceDropRateLabel(d), diffText)
		}
	} else {
		b.WriteString("【掉落】当前版本没有掉落记录\n")
	}
	fmt.Fprintf(&b, "获取建议：%s\n", v.Advice)
	return b.String()
}

func detailIngredientName(d DetailIngredient) string {
	if strings.TrimSpace(d.NameZH) != "" {
		return d.NameZH
	}
	return fmt.Sprintf("物品%d", d.ID)
}
