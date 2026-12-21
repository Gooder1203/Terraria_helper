// profile.go 玩家冒险存档：记录难度、职业、首领推进进度与当前配装（武器/护甲/饰品/药水）。
// 刻意不记录材料数量与背包库存——这些随时变化，没必要进上下文，也不该让模型假设玩家拥有什么。
// 存档存 MySQL player_profile 表（单行 JSON）；每轮回答把一份固定长度的摘要注入 system prompt，
// 完整名单/配装在需要时通过 get_player_profile 工具读取。
package main

import (
	"context"
	"fmt"
	"strings"

	"Terraria_helper/internal/kb"
	"Terraria_helper/scripts/cnlocalize"
)

// PlayerProfile 前端保存冒险存档时提交的结构（Wails 绑定入参）。
type PlayerProfile struct {
	Difficulty      string // normal/expert/revengeance/master/death；空=未填
	Class           string // melee/ranged/magic/summon/rogue/mixed；空=未填
	DefeatedBossIDs []int  // 推进路线节点的 npc.id
	Weapons         []int  // items.id
	Armor           []int
	Accessories     []int
	Potions         []int
}

// PlayerProfileView 冒险存档面板展示与提示词摘要用的结构（Wails 绑定返回值）。
type PlayerProfileView struct {
	Difficulty    string
	Class         string
	Phases        []ProfilePhase
	DefeatedCount int
	TotalBosses   int
	NextBosses    []ProfileBoss
	Weapons       []ProfileLoadoutItem
	Armor         []ProfileLoadoutItem
	Accessories   []ProfileLoadoutItem
	Potions       []ProfileLoadoutItem
	Summary       string // 小助手每轮看到的存档摘要（中文，供界面预览）
}

type ProfilePhase struct {
	Key    string
	Label  string
	Groups []ProfileBossGroup
}

// ProfileBossGroup 推进路线的一步：1 个首领，或「A 或 B」二选一的一组。
type ProfileBossGroup struct {
	Bosses []ProfileBoss
}

type ProfileBoss struct {
	ID       int
	NameZH   string
	Name     string
	ImageURL string
	Defeated bool
}

type ProfileLoadoutItem struct {
	ID       int
	NameZH   string
	Name     string
	ImageURL string
	Type     string // 已中文化的物品类型
	Stage    string // 已中文化的阶段
}

const (
	maxProfileWeapons     = 4
	maxProfileArmor       = 4
	maxProfileAccessories = 8
	maxProfilePotions     = 6
)

var profileDifficultyDefs = []struct{ Key, ZH, EN string }{
	{"normal", "普通模式", "Normal"},
	{"expert", "专家模式", "Expert"},
	{"revengeance", "复仇模式", "Revengeance"},
	{"master", "大师模式", "Master"},
	{"death", "死亡模式", "Death"},
}

var profileClassDefs = []struct{ Key, ZH, EN string }{
	{"melee", "近战", "Melee"},
	{"ranged", "射手", "Ranger"},
	{"magic", "法师", "Mage"},
	{"summon", "召唤", "Summoner"},
	{"rogue", "盗贼", "Rogue"},
	{"mixed", "混合", "Mixed"},
}

// playerRoutePhases 灾厄首领建议推进路线（来源：库内文档 6604《灾厄Boss推进顺序（Boss清单顺序）》）。
// 同一组里的多个名字是「或」的关系（腐化/猩红线二选一）；路线只是建议，同阶段可自由调整。
var playerRoutePhases = []struct {
	Key, Label string
	Groups     [][]string
}{
	{Key: "pre", Label: "困难模式前", Groups: [][]string{
		{"史莱姆王"},
		{"荒漠灾虫"},
		{"克苏鲁之眼"},
		{"菌生蟹"},
		{"世界吞噬怪", "克苏鲁之脑"},
		{"腐巢意志", "血肉宿主"},
		{"蜂王"},
		{"独眼巨鹿"},
		{"骷髅王"},
		{"史莱姆之神"},
		{"血肉墙"},
	}},
	{Key: "hard", Label: "困难模式", Groups: [][]string{
		{"史莱姆皇后"},
		{"极地之灵"},
		{"双子魔眼"},
		{"渊海灾虫"},
		{"毁灭者"},
		{"硫磺火元素"},
		{"机械骷髅王"},
		{"灾厄之影"},
		{"世纪之花"},
		{"利维坦和阿娜希塔"},
		{"白金星舰"},
		{"石巨人"},
		{"猪龙鱼公爵"},
		{"瘟疫使者歌莉娅"},
		{"光之女皇"},
		{"毁灭魔像"},
		{"拜月教邪教徒"},
		{"星神游龙"},
		{"月亮领主"},
	}},
	{Key: "post", Label: "月球领主后", Groups: [][]string{
		{"亵渎守卫"},
		{"痴愚金龙"},
		{"亵渎天神，普罗维登斯"},
		{"无尽虚空"},
		{"风暴编织者"},
		{"神之使徒，西格纳斯"},
		{"噬魂幽花"},
		{"硫海遗爵"},
		{"神明吞噬者"},
		{"重生之龙，犽戎"},
		{"星流巨械"},
		{"至尊女巫，灾厄"},
	}},
}

type resolvedProfileRoute struct {
	Phases   []resolvedProfilePhase
	ValidIDs map[int]bool
}

type resolvedProfilePhase struct {
	Key, Label string
	Groups     [][]kb.NPC
}

// GetPlayerProfile 读取冒险存档并组装面板视图（Wails 绑定）。
func (a *AssistantService) GetPlayerProfile() (PlayerProfileView, error) {
	a.profileMu.Lock()
	defer a.profileMu.Unlock()
	return a.loadProfileView(context.Background())
}

func (a *AssistantService) loadProfileView(ctx context.Context) (PlayerProfileView, error) {
	saved, err := a.repo.LoadPlayerProfile(ctx)
	if err != nil {
		return PlayerProfileView{}, err
	}
	if saved == nil {
		saved = &kb.PlayerProfile{}
	}
	route, err := a.resolveProfileRoute(ctx)
	if err != nil {
		return PlayerProfileView{}, err
	}
	clean := sanitizeProfileFields(*saved, route.ValidIDs)
	return a.buildProfileView(ctx, clean, route)
}

// SavePlayerProfile 保存冒险存档（校验难度/职业/路线首领/物品存在性，按类别上限裁剪后入库），返回最新视图。
func (a *AssistantService) SavePlayerProfile(in PlayerProfile) (PlayerProfileView, error) {
	a.profileMu.Lock()
	defer a.profileMu.Unlock()

	ctx := context.Background()
	route, err := a.resolveProfileRoute(ctx)
	if err != nil {
		return PlayerProfileView{}, err
	}
	clean := sanitizeProfileFields(kb.PlayerProfile{
		Difficulty:      in.Difficulty,
		Class:           in.Class,
		DefeatedBossIDs: in.DefeatedBossIDs,
		Weapons:         in.Weapons,
		Armor:           in.Armor,
		Accessories:     in.Accessories,
		Potions:         in.Potions,
	}, route.ValidIDs)
	// 配装只接受库里真实存在的物品 ID，避免前端/历史残留脏数据
	clean.Weapons = a.cleanItemIDs(ctx, clean.Weapons, maxProfileWeapons)
	clean.Armor = a.cleanItemIDs(ctx, clean.Armor, maxProfileArmor)
	clean.Accessories = a.cleanItemIDs(ctx, clean.Accessories, maxProfileAccessories)
	clean.Potions = a.cleanItemIDs(ctx, clean.Potions, maxProfilePotions)

	if err := a.repo.SavePlayerProfile(ctx, &clean); err != nil {
		return PlayerProfileView{}, err
	}
	return a.buildProfileView(ctx, clean, route)
}

// SearchProfileItems 供冒险存档的配装搜索框按名称找物品（最多 8 条，过滤传颂之物/背景故事书页）。
func (a *AssistantService) SearchProfileItems(keyword string) ([]ProfileLoadoutItem, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return []ProfileLoadoutItem{}, nil
	}
	items, err := a.repo.SearchItems(context.Background(), kw)
	if err != nil {
		return nil, err
	}
	mode := a.GetPlayMode()
	out := make([]ProfileLoadoutItem, 0, 8)
	for _, it := range items {
		if len(out) >= 8 {
			break
		}
		if !sourceMatchesPlayMode(it.Source, mode) {
			continue
		}
		if strings.Contains(it.Name, "(Lore)") || strings.Contains(it.NameZH, "背景故事") {
			continue
		}
		out = append(out, profileLoadoutItem(it))
	}
	return out, nil
}

// resolveProfileRoute 把路线里的中文名解析成库里的 NPC 记录。
// 同名可能有多条（原版/灾厄/分部位）：优先 真·Boss（type 等于 Boss/boss）→ 非 Part → 灾厄来源 → id 小。
func (a *AssistantService) resolveProfileRoute(ctx context.Context) (*resolvedProfileRoute, error) {
	bosses, err := a.repo.ListProgressBosses(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]kb.NPC)
	rankByName := make(map[string]int)
	for _, n := range bosses {
		zh := strings.TrimSpace(n.NameZH)
		if zh == "" {
			continue
		}
		rank := profileRouteBossRank(n)
		cur, ok := byName[zh]
		if !ok || rank < rankByName[zh] || (rank == rankByName[zh] && n.ID < cur.ID) {
			byName[zh] = n
			rankByName[zh] = rank
		}
	}

	route := &resolvedProfileRoute{ValidIDs: make(map[int]bool)}
	var missing []string
	for _, pd := range playerRoutePhases {
		rp := resolvedProfilePhase{Key: pd.Key, Label: pd.Label}
		for _, groupDef := range pd.Groups {
			group := make([]kb.NPC, 0, len(groupDef))
			for _, name := range groupDef {
				n, ok := byName[name]
				if !ok {
					missing = append(missing, name)
					continue
				}
				group = append(group, n)
				route.ValidIDs[n.ID] = true
			}
			if len(group) > 0 {
				rp.Groups = append(rp.Groups, group)
			}
		}
		route.Phases = append(route.Phases, rp)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("冒险存档推进路线缺少首领数据：%s", strings.Join(missing, "、"))
	}
	return route, nil
}

func profileRouteBossRank(n kb.NPC) int {
	t := strings.ToLower(strings.TrimSpace(n.Type))
	rank := 6
	switch {
	case t == "boss":
		rank = 0
	case strings.HasPrefix(t, "boss") && !strings.Contains(t, "part"):
		rank = 1 // 如 boss^slime
	case strings.Contains(t, "part"):
		rank = 3
	case strings.Contains(t, "boss"):
		rank = 2
	}
	if n.Source != "calamity" {
		rank += 4 // 同名优先取灾厄记录（图更全，且符合灾厄推进线）
	}
	return rank
}

func sanitizeProfileFields(in kb.PlayerProfile, validRouteIDs map[int]bool) kb.PlayerProfile {
	out := kb.PlayerProfile{
		Difficulty: validProfileDifficulty(in.Difficulty),
		Class:      validProfileClass(in.Class),
	}
	// 已击败：去重且只保留推进路线节点
	seenBoss := make(map[int]bool, len(in.DefeatedBossIDs))
	out.DefeatedBossIDs = make([]int, 0, len(in.DefeatedBossIDs))
	for _, id := range in.DefeatedBossIDs {
		if seenBoss[id] || !validRouteIDs[id] {
			continue
		}
		seenBoss[id] = true
		out.DefeatedBossIDs = append(out.DefeatedBossIDs, id)
	}
	out.Weapons = capDedupeIDs(in.Weapons, maxProfileWeapons)
	out.Armor = capDedupeIDs(in.Armor, maxProfileArmor)
	out.Accessories = capDedupeIDs(in.Accessories, maxProfileAccessories)
	out.Potions = capDedupeIDs(in.Potions, maxProfilePotions)
	return out
}

func validProfileDifficulty(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, d := range profileDifficultyDefs {
		if d.Key == s {
			return s
		}
	}
	return ""
}

func validProfileClass(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, c := range profileClassDefs {
		if c.Key == s {
			return s
		}
	}
	return ""
}

func capDedupeIDs(ids []int, limit int) []int {
	out := make([]int, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		if len(out) >= limit {
			break
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// cleanItemIDs 校验物品 ID 是否存在（不存在跳过），保持输入顺序并应用上限。
func (a *AssistantService) cleanItemIDs(ctx context.Context, ids []int, limit int) []int {
	out := make([]int, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] || len(out) >= limit {
			continue
		}
		it, err := a.repo.FindItemByID(ctx, id)
		if err != nil || it == nil {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (a *AssistantService) resolveLoadoutItems(ctx context.Context, ids []int) []ProfileLoadoutItem {
	out := make([]ProfileLoadoutItem, 0, len(ids))
	for _, id := range ids {
		it, err := a.repo.FindItemByID(ctx, id)
		if err != nil || it == nil {
			continue
		}
		out = append(out, profileLoadoutItem(*it))
	}
	return out
}

func profileLoadoutItem(it kb.Item) ProfileLoadoutItem {
	typ := cnlocalize.LocalizeItemType(it.Type)
	if typ == "" {
		typ = cnlocalize.LocalizeDamageType(it.DamageType)
	}
	return ProfileLoadoutItem{
		ID: it.ID, NameZH: it.NameZH, Name: it.Name, ImageURL: it.ImageURL,
		Type: typ, Stage: cnlocalize.LocalizeStage(it.Stage),
	}
}

func (a *AssistantService) buildProfileView(ctx context.Context, p kb.PlayerProfile, route *resolvedProfileRoute) (PlayerProfileView, error) {
	defeatedSet := make(map[int]bool, len(p.DefeatedBossIDs))
	for _, id := range p.DefeatedBossIDs {
		if route.ValidIDs[id] {
			defeatedSet[id] = true
		}
	}

	view := PlayerProfileView{
		Difficulty:    p.Difficulty,
		Class:         p.Class,
		Phases:        make([]ProfilePhase, 0, len(route.Phases)),
		DefeatedCount: 0,
		TotalBosses:   0,
		NextBosses:    []ProfileBoss{},
	}
	for _, rp := range route.Phases {
		phase := ProfilePhase{Key: rp.Key, Label: rp.Label}
		for _, group := range rp.Groups {
			pg := ProfileBossGroup{Bosses: make([]ProfileBoss, 0, len(group))}
			for _, n := range group {
				view.TotalBosses++
				defeated := defeatedSet[n.ID]
				if defeated {
					view.DefeatedCount++
				}
				pg.Bosses = append(pg.Bosses, ProfileBoss{
					ID: n.ID, NameZH: n.NameZH, Name: n.Name, ImageURL: n.ImageURL, Defeated: defeated,
				})
			}
			phase.Groups = append(phase.Groups, pg)
		}
		view.Phases = append(view.Phases, phase)
	}

	// 清单建议的“下一个”：按路线顺序找第一个还没完成的步骤。
	// 二选一步骤（世界吞噬怪/克苏鲁之脑、腐巢意志/血肉宿主）只要打赢其中一个就算完成。
findNext:
	for _, phase := range view.Phases {
		for _, group := range phase.Groups {
			allDefeated, anyDefeated := true, false
			for _, b := range group.Bosses {
				if b.Defeated {
					anyDefeated = true
				} else {
					allDefeated = false
				}
			}
			if allDefeated || (len(group.Bosses) > 1 && anyDefeated) {
				continue
			}
			for _, b := range group.Bosses {
				if !b.Defeated {
					view.NextBosses = append(view.NextBosses, b)
				}
			}
			break findNext
		}
	}

	view.Weapons = a.resolveLoadoutItems(ctx, p.Weapons)
	view.Armor = a.resolveLoadoutItems(ctx, p.Armor)
	view.Accessories = a.resolveLoadoutItems(ctx, p.Accessories)
	view.Potions = a.resolveLoadoutItems(ctx, p.Potions)
	view.Summary = profileSummaryText(view, answerLangZH)
	return view, nil
}

// profileHasData 判断玩家是否填过任何内容（全空时不要把空存档塞进提示词）。
func profileHasData(v PlayerProfileView) bool {
	return v.Difficulty != "" || v.Class != "" || v.DefeatedCount > 0 ||
		len(v.Weapons) > 0 || len(v.Armor) > 0 || len(v.Accessories) > 0 || len(v.Potions) > 0
}

func profileDifficultyLabel(key string, zh bool) string {
	for _, d := range profileDifficultyDefs {
		if d.Key == key {
			if zh {
				return d.ZH
			}
			return d.EN
		}
	}
	return ""
}

func profileClassLabel(key string, zh bool) string {
	for _, c := range profileClassDefs {
		if c.Key == key {
			if zh {
				return c.ZH
			}
			return c.EN
		}
	}
	return ""
}

func profileBossDisplayName(b ProfileBoss, zh bool) string {
	if zh {
		if b.NameZH != "" {
			return b.NameZH
		}
		return b.Name
	}
	if b.Name != "" {
		return b.Name
	}
	return b.NameZH
}

func profileItemDisplayName(it ProfileLoadoutItem, zh bool) string {
	if zh {
		if it.NameZH != "" {
			return it.NameZH
		}
		return it.Name
	}
	if it.Name != "" {
		return it.Name
	}
	return it.NameZH
}

// profileSummaryText 生成存档摘要：固定是几行短文本，不随已击败首领数量膨胀成清单流水账以外的内容。
func profileSummaryText(v PlayerProfileView, lang string) string {
	if !profileHasData(v) {
		return ""
	}
	zh := lang != answerLangEN
	listSep, slotSep := "、", "；"
	if !zh {
		listSep, slotSep = ", ", "; "
	}

	var parts []string
	diff := profileDifficultyLabel(v.Difficulty, zh)
	class := profileClassLabel(v.Class, zh)
	notSet := "未填写"
	if !zh {
		notSet = "not set"
	}
	if diff != "" || class != "" {
		if diff == "" {
			diff = notSet
		}
		if class == "" {
			class = notSet
		}
		if zh {
			parts = append(parts, "难度："+diff+"；职业："+class)
		} else {
			parts = append(parts, "Difficulty: "+diff+"; Class: "+class)
		}
	}

	defeatedNames := make([]string, 0, v.DefeatedCount)
	for _, phase := range v.Phases {
		for _, group := range phase.Groups {
			for _, b := range group.Bosses {
				if b.Defeated {
					defeatedNames = append(defeatedNames, profileBossDisplayName(b, zh))
				}
			}
		}
	}
	nextNames := make([]string, 0, len(v.NextBosses))
	for _, b := range v.NextBosses {
		nextNames = append(nextNames, profileBossDisplayName(b, zh))
	}
	if zh {
		line := fmt.Sprintf("首领进度：已击败 %d/%d", v.DefeatedCount, v.TotalBosses)
		if len(defeatedNames) > 0 {
			line += "（" + strings.Join(defeatedNames, listSep) + "）"
		}
		if len(nextNames) > 0 {
			line += "；清单建议下一个：" + strings.Join(nextNames, " 或 ") + "（同阶段可自由调整，只是建议）"
		} else if v.TotalBosses > 0 && v.DefeatedCount >= v.TotalBosses {
			line += "；已全部击败"
		}
		parts = append(parts, line)
	} else {
		line := fmt.Sprintf("Boss progress: %d/%d defeated", v.DefeatedCount, v.TotalBosses)
		if len(defeatedNames) > 0 {
			line += " (" + strings.Join(defeatedNames, listSep) + ")"
		}
		if len(nextNames) > 0 {
			line += "; suggested next: " + strings.Join(nextNames, " or ") + " (suggestion only; same-stage order is flexible)"
		} else if v.TotalBosses > 0 && v.DefeatedCount >= v.TotalBosses {
			line += "; all cleared"
		}
		parts = append(parts, line)
	}

	slotLines := make([]string, 0, 4)
	addSlot := func(items []ProfileLoadoutItem, zhLabel, enLabel string) {
		if len(items) == 0 {
			return
		}
		names := make([]string, 0, len(items))
		for _, it := range items {
			names = append(names, profileItemDisplayName(it, zh))
		}
		label := zhLabel
		if !zh {
			label = enLabel
		}
		slotLines = append(slotLines, label+"："+strings.Join(names, listSep))
	}
	addSlot(v.Weapons, "武器", "Weapons")
	addSlot(v.Armor, "护甲", "Armor")
	addSlot(v.Accessories, "饰品", "Accessories")
	addSlot(v.Potions, "药水", "Potions")
	if len(slotLines) > 0 {
		if zh {
			parts = append(parts, "配装："+strings.Join(slotLines, slotSep))
		} else {
			parts = append(parts, "Loadout: "+strings.Join(slotLines, slotSep))
		}
	} else if zh {
		parts = append(parts, "配装：未填写")
	} else {
		parts = append(parts, "Loadout: not filled")
	}
	return strings.Join(parts, "\n")
}

// profilePromptBlock 每轮注入 system prompt 的存档摘要；未填写任何内容时返回空串。
func (a *AssistantService) profilePromptBlock(ctx context.Context, lang string) string {
	v, err := a.GetPlayerProfile()
	if err != nil || !profileHasData(v) {
		return ""
	}
	summary := profileSummaryText(v, lang)
	if lang == answerLangEN {
		return "【Player profile (authoritative, filled by the player in the Adventure Save panel; materials and backpack counts are NOT recorded — never assume the player owns an item/material unless listed here)】\n" +
			summary + "\n\n"
	}
	return "【玩家存档（玩家在「冒险存档」面板确认的状态，视为权威；不记录材料与背包数量，未列出的物品/材料不要当作玩家拥有）】\n" +
		summary + "\n\n"
}

// playerProfileToolText 供 get_player_profile 工具返回完整存档信息（摘要已含完整已击败名单与配装）。
func (a *AssistantService) playerProfileToolText(ctx context.Context) (string, error) {
	v, err := a.GetPlayerProfile()
	if err != nil {
		return "", err
	}
	en := a.GetAnswerLanguage() == answerLangEN
	if !profileHasData(v) {
		if en {
			return "The player has not filled in the Adventure Save (difficulty, class, boss progress, and loadout are all empty). Do not assume any equipment; you may suggest opening the Adventure Save button at the top right.", nil
		}
		return "玩家还没有填写冒险存档（难度、职业、首领进度、配装都为空）。不要假设玩家拥有任何装备；可建议玩家点右上角「冒险存档」填写。", nil
	}
	title := "【玩家存档（来自「冒险存档」面板，权威）】"
	if en {
		title = "【Player profile (from the Adventure Save panel, authoritative)】"
	}
	return title + "\n" + profileSummaryText(v, a.GetAnswerLanguage()) + "\n", nil
}
