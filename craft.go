// craft.go 合成树 / 材料规划：从目标物品逐层展开配方到基础材料，并按目标数量累计需求。
// 与冒险存档不同，这里不记录玩家实际拥有的材料数量——只做一次性的“需要多少”规划。
// 前端「合成树」面板与聊天里的 craft_tree 工具共用同一份树数据。
package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"Terraria_helper/internal/kb"
	"Terraria_helper/scripts/cnlocalize"
)

const (
	maxCraftDepth          = 8   // 最大展开层数（防超深链拖垮响应）
	maxCraftRecipesPerNode = 6   // 每个节点最多列出的可选配方数（八音盒这类有上百个配方）
	maxCraftNodes          = 320 // 单棵树节点上限（多配方全展开时兜底）
	maxCraftQuantity       = 9999
	craftToolLeafLimit     = 40
	craftToolTreeLineLimit = 64
)

// CraftRecipe 合成树里的一个可选配方：在哪种合成站、每次产出多少、按当前需求要合成几次、需要哪些材料。
type CraftRecipe struct {
	Station     string      // 已中文化的合成站（如 秘银砧）
	Source      string      // 配方来源：原版 / 灾厄
	ResultCount int         // 每次合成产出数量
	Times       int         // 按本节点需求数量，需要合成几次
	Ingredients []CraftNode // 材料子树（Need 已按 Times 放大）
}

// TwinFallback 历史字段：早期灾厄重复条目会借同名原版配方，现严格按来源分离后恒为 false（保留字段兼容前端绑定）。
// CraftNode 合成树里的一个物品节点。
type CraftNode struct {
	ID           int
	NameZH       string
	Name         string
	ImageURL     string
	Type         string // 已中文化的物品类型
	Stage        string // 已中文化的阶段
	Source       string // 原版 / 灾厄
	Need         int    // 满足目标数量时，本节点需要多少个
	RecipeCount  int    // 该物品可用配方总数（去重后，可能大于 Recipes 长度）
	Recipes      []CraftRecipe
	Cycle        bool // 祖先路径里已经出现过（配方循环），停止展开
	DepthLimited bool // 达到最大展开层数，停止展开
	TwinFallback bool // 历史字段：严格按来源分离后不再借同名原版配方
	Hardmode     bool // 原版阶段为困难模式（前端可标红提示）
}

// CraftLeaf 基础材料清单里的一项：按默认（或界面当前选择）的配方逐层展开后累计的需求。
type CraftLeaf struct {
	ID       int
	NameZH   string
	Name     string
	ImageURL string
	Type     string
	Stage    string
	Source   string
	Need     int
	Hardmode bool
}

// CraftTreeView 合成树接口返回：目标节点 + 基础材料合计 + 统计信息。
type CraftTreeView struct {
	Target         CraftNode
	Quantity       int
	Mode           string      // 当前游玩版本：vanilla（原版）/ calamity（灾厄）
	ModeLabel      string      // 游玩版本中文名：原版 / 灾厄
	Leaves         []CraftLeaf // 按每个节点第一个配方汇总的基础材料
	NodeCount      int
	Truncated      bool // 触发了配方/层数/节点数上限之一
	RecipesOmitted int  // 因上限省略的可选配方总数
}

type craftRecipeSet struct {
	recipes []kb.Recipe
	twin    bool
}

type craftResolver struct {
	ctx         context.Context
	repo        kb.Repository
	mode        string // 严格按来源过滤：vanilla 或 calamity
	items       map[int]*kb.Item
	recipeSets  map[int]craftRecipeSet
	nodeCount   int
	truncated   bool
	recipesOmit int
}

func newCraftResolver(ctx context.Context, repo kb.Repository, mode string) *craftResolver {
	return &craftResolver{
		ctx:        ctx,
		repo:       repo,
		mode:       normalizePlayMode(mode),
		items:      make(map[int]*kb.Item),
		recipeSets: make(map[int]craftRecipeSet),
	}
}

// GetCraftTree 展开某物品的合成树（接口暴露给 Wails，前端合成树面板调用）。
// quantity 为目标制作数量，会被夹到 1..9999；游玩版本取设置里的全局选项（原版/灾厄），严格按来源过滤。
func (a *AssistantService) GetCraftTree(itemID int, quantity int) (CraftTreeView, error) {
	ctx := context.Background()
	return a.buildCraftTreeForMode(ctx, itemID, quantity, a.GetPlayMode())
}

func (a *AssistantService) buildCraftTreeForMode(ctx context.Context, itemID int, quantity int, mode string) (CraftTreeView, error) {
	if itemID <= 0 {
		return CraftTreeView{}, fmt.Errorf("物品不存在")
	}
	if quantity < 1 {
		quantity = 1
	}
	if quantity > maxCraftQuantity {
		quantity = maxCraftQuantity
	}
	mode = normalizePlayMode(mode)
	it, err := a.repo.FindItemByID(ctx, itemID)
	if err != nil || it == nil || it.ID == 0 {
		return CraftTreeView{}, fmt.Errorf("没有找到该物品")
	}
	r := newCraftResolver(ctx, a.repo, mode)
	root, _ := r.buildNode(it, quantity, 0, make(map[string]bool))
	view := CraftTreeView{
		Target:         root,
		Quantity:       quantity,
		Mode:           mode,
		ModeLabel:      playModeLabel(mode),
		NodeCount:      r.nodeCount,
		Truncated:      r.truncated,
		RecipesOmitted: r.recipesOmit,
	}
	view.Leaves = summarizeCraftLeaves(root)
	return view, nil
}

func craftSourceLabel(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "vanilla":
		return "原版"
	case "calamity":
		return "灾厄"
	case "":
		return ""
	default:
		return source
	}
}

func craftTypeLabel(it *kb.Item) string {
	if strings.TrimSpace(it.Type) != "" {
		return cnlocalize.LocalizeItemType(it.Type)
	}
	if strings.TrimSpace(it.DamageType) != "" {
		return cnlocalize.LocalizeDamageType(it.DamageType)
	}
	return ""
}

func (r *craftResolver) item(id int) *kb.Item {
	if it, ok := r.items[id]; ok {
		return it
	}
	it, err := r.repo.FindItemByID(r.ctx, id)
	if err != nil || it == nil || it.ID == 0 {
		r.items[id] = nil
		return nil
	}
	r.items[id] = it
	return it
}

func (r *craftResolver) baseNode(it *kb.Item, need int) CraftNode {
	nameZH := strings.TrimSpace(it.NameZH)
	if nameZH == "" {
		nameZH = it.Name
	}
	stageRaw := strings.ToLower(strings.TrimSpace(it.Stage))
	return CraftNode{
		ID:       it.ID,
		NameZH:   nameZH,
		Name:     it.Name,
		ImageURL: it.ImageURL,
		Type:     craftTypeLabel(it),
		Stage:    cnlocalize.LocalizeStage(it.Stage),
		Source:   craftSourceLabel(it.Source),
		Need:     need,
		Hardmode: stageRaw == "hardmode",
	}
}

// recipesFor 取某物品在当前游玩版本下的有效配方：
// 严格按来源过滤（原版模式只取 source=vanilla，灾厄模式只取 source=calamity），不跨版本借配方；
// 顺带剔除微光嬗变循环配方。结果按配方签名去重并缓存，避免同一个材料在多个分支里反复查库。
func (r *craftResolver) recipesFor(it *kb.Item) craftRecipeSet {
	if set, ok := r.recipeSets[it.ID]; ok {
		return set
	}
	var out craftRecipeSet
	raw, err := r.repo.RecipesProducing(r.ctx, it.ID)
	if err != nil {
		raw = nil
	}
	raw = filterCraftableRecipes(raw)
	mode := normalizePlayMode(r.mode)
	kept := make([]kb.Recipe, 0, len(raw))
	for _, rc := range raw {
		if sourceMatchesPlayMode(rc.Source, mode) {
			kept = append(kept, rc)
		}
	}
	out.recipes = dedupeCraftRecipes(kept)
	r.recipeSets[it.ID] = out
	return out
}

// isShimmerStation 判断配方是否属于微光嬗变（Shimmer / Shimmer Transmutation）。
// 这类条目在库里成链成环（矿↔矿、墙↔块、火把↔火把），不算玩家理解的“合成”：
// 普通合成树直接剔除；获取途径卡则单独列一节展示。
func isShimmerStation(station string) bool {
	s := strings.ToLower(strings.TrimSpace(station))
	return s == "shimmer" || s == "shimmer transmutation"
}

// filterCraftableRecipes 剔除微光嬗变（Shimmer / Shimmer Transmutation）配方：
// 只剩微光配方的物品按基础材料处理，不再继续向下展开。
func filterCraftableRecipes(list []kb.Recipe) []kb.Recipe {
	if len(list) == 0 {
		return list
	}
	out := make([]kb.Recipe, 0, len(list))
	for _, rc := range list {
		if isShimmerStation(rc.Station) {
			continue
		}
		out = append(out, rc)
	}
	return out
}

func dedupeCraftRecipes(list []kb.Recipe) []kb.Recipe {
	if len(list) <= 1 {
		return list
	}
	seen := make(map[string]bool, len(list))
	out := make([]kb.Recipe, 0, len(list))
	for _, rc := range list {
		sig := craftRecipeSignature(rc)
		if seen[sig] {
			continue
		}
		seen[sig] = true
		out = append(out, rc)
	}
	return out
}

func craftRecipeSignature(rc kb.Recipe) string {
	parts := make([]string, 0, len(rc.Ingredients))
	for _, ing := range rc.Ingredients {
		parts = append(parts, fmt.Sprintf("%d:%d", ing.ItemID, ing.Count))
	}
	sort.Strings(parts)
	resultCount := rc.ResultCount
	if resultCount < 1 {
		resultCount = 1
	}
	return strings.ToLower(strings.TrimSpace(rc.Station)) + "|" +
		fmt.Sprintf("%d|", resultCount) + strings.Join(parts, ",")
}

// craftHitSet 是递归展开时冒泡上来的“撞到祖先物品名”集合：
// 撞到哪个祖先，就由那个祖先丢弃自己当前这条配方（把该物品退化成基础材料），
// 不牵连更上层——否则某个深分支的局部循环会把整棵树都截成叶子。
type craftHitSet map[string]bool

func (h craftHitSet) merge(other craftHitSet) {
	for k := range other {
		h[k] = true
	}
}

// buildNode 递归展开一个物品节点。path 记录祖先物品名（小写）用于检测循环配方。
// 第二个返回值是尚未被当前节点处理的“撞祖先”集合，交给上层对应用户名节点消费。
func (r *craftResolver) buildNode(it *kb.Item, need, depth int, path map[string]bool) (CraftNode, craftHitSet) {
	node := r.baseNode(it, need)
	key := strings.ToLower(strings.TrimSpace(it.Name))
	if key == "" {
		key = fmt.Sprintf("#%d", it.ID)
	}
	if path[key] {
		node.Cycle = true
		return node, craftHitSet{key: true}
	}
	if r.nodeCount >= maxCraftNodes {
		r.truncated = true
		return node, nil
	}
	r.nodeCount++

	set := r.recipesFor(it)
	node.RecipeCount = len(set.recipes)
	node.TwinFallback = set.twin
	if len(set.recipes) == 0 {
		return node, nil
	}
	if depth >= maxCraftDepth {
		node.DepthLimited = true
		r.truncated = true
		return node, nil
	}

	shown := set.recipes
	omitted := 0
	if len(shown) > maxCraftRecipesPerNode {
		omitted = len(shown) - maxCraftRecipesPerNode
		shown = shown[:maxCraftRecipesPerNode]
	}

	path[key] = true
	defer delete(path, key)

	valid := make([]CraftRecipe, 0, len(shown))
	hitsOut := craftHitSet{}
	for _, rc := range shown {
		resultCount := rc.ResultCount
		if resultCount < 1 {
			resultCount = 1
		}
		times := (need + resultCount - 1) / resultCount
		if times < 1 {
			times = 1
		}
		cr := CraftRecipe{
			Station:     cnlocalize.LocalizeStation(rc.Station),
			Source:      craftSourceLabel(rc.Source),
			ResultCount: resultCount,
			Times:       times,
			Ingredients: make([]CraftNode, 0, len(rc.Ingredients)),
		}
		cyclic := false
		recipeHits := craftHitSet{}
		for _, ing := range rc.Ingredients {
			if ing.Count <= 0 {
				continue
			}
			childIt := r.item(ing.ItemID)
			if childIt == nil {
				continue
			}
			childNeed := ing.Count * times
			child, hits := r.buildNode(childIt, childNeed, depth+1, path)
			cr.Ingredients = append(cr.Ingredients, child)
			if len(hits) > 0 {
				if hits[key] {
					cyclic = true
					delete(hits, key)
				}
				recipeHits.merge(hits)
			}
		}
		hitsOut.merge(recipeHits)
		if cyclic || len(cr.Ingredients) == 0 {
			continue
		}
		valid = append(valid, cr)
	}
	if len(valid) == 0 {
		// 本物品的所有配方都绕回自己：按基础材料处理，并把更上层的撞名集合继续交回去。
		node.Cycle = true
		node.RecipeCount = 0
		return node, hitsOut
	}
	node.Recipes = valid
	node.RecipeCount = len(valid) + omitted
	if omitted > 0 {
		r.recipesOmit += omitted
		r.truncated = true
	}
	return node, hitsOut
}

// summarizeCraftLeaves 按每个节点第一个配方走一遍，把不再展开的节点需求累计。
// 按英文原名合并——原版与灾厄常各存一份同名物品，不合并会在清单里出现两行“黑曜石”。
func summarizeCraftLeaves(root CraftNode) []CraftLeaf {
	acc := make(map[string]*CraftLeaf)
	var walk func(n CraftNode)
	walk = func(n CraftNode) {
		if len(n.Recipes) > 0 && len(n.Recipes[0].Ingredients) > 0 {
			for _, ch := range n.Recipes[0].Ingredients {
				walk(ch)
			}
			return
		}
		key := strings.ToLower(strings.TrimSpace(n.Name))
		if key == "" {
			key = fmt.Sprintf("#%d", n.ID)
		}
		lf, ok := acc[key]
		if !ok {
			lf = &CraftLeaf{
				ID: n.ID, NameZH: n.NameZH, Name: n.Name, ImageURL: n.ImageURL,
				Type: n.Type, Stage: n.Stage, Source: n.Source, Hardmode: n.Hardmode,
			}
			acc[key] = lf
		} else {
			if lf.Stage == "" && n.Stage != "" {
				lf.Stage = n.Stage
				lf.Hardmode = n.Hardmode
			}
			if lf.Type == "" {
				lf.Type = n.Type
			}
			if lf.ImageURL == "" {
				lf.ImageURL = n.ImageURL
			}
		}
		lf.Need += n.Need
	}
	walk(root)

	out := make([]CraftLeaf, 0, len(acc))
	for _, lf := range acc {
		out = append(out, *lf)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Need != out[j].Need {
			return out[i].Need > out[j].Need
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// formatCraftTreeText 把合成树缩成给 LLM 看的纯文本：目标、默认配方路线与基础材料合计（全中文，不含内部 ID）。
func formatCraftTreeText(v CraftTreeView) string {
	var b strings.Builder
	rootName := v.Target.NameZH
	if rootName == "" {
		rootName = v.Target.Name
	}
	modeLabel := v.ModeLabel
	if modeLabel == "" {
		modeLabel = playModeLabel(v.Mode)
	}
	fmt.Fprintf(&b, "当前游玩版本：%s（严格按来源过滤，只展开%s来源的配方与材料）\n", modeLabel, modeLabel)
	if len(v.Target.Recipes) == 0 {
		if v.Target.Source != "" && v.Target.Source != modeLabel {
			fmt.Fprintf(&b, "合成目标：%s ×%d（该物品属于%s，当前游玩版本为%s；严格按来源分离，不展开另一版本的配方，如需查看请在设置→游玩版本切换）\n",
				rootName, v.Quantity, v.Target.Source, modeLabel)
		} else {
			fmt.Fprintf(&b, "合成目标：%s ×%d\n该物品在%s版本没有可查询的合成配方，本身就是基础材料。\n", rootName, v.Quantity, modeLabel)
		}
	} else {
		fmt.Fprintf(&b, "合成目标：%s ×%d\n", rootName, v.Quantity)
		b.WriteString("合成路线（默认每个节点展示第 1 个配方；同一物品有多个配方时会注明数量）：\n")
		lines := 0
		var write func(n CraftNode, indent int)
		write = func(n CraftNode, indent int) {
			if lines >= craftToolTreeLineLimit {
				return
			}
			pad := strings.Repeat("  ", indent)
			name := n.NameZH
			if name == "" {
				name = n.Name
			}
			if len(n.Recipes) == 0 {
				tail := "基础材料/无配方"
				if n.Cycle {
					tail = "配方存在循环，按基础材料计"
				} else if n.DepthLimited {
					tail = "层级达到上限，未继续展开"
				}
				fmt.Fprintf(&b, "%s- %s ×%d（%s）\n", pad, name, n.Need, tail)
				lines++
				return
			}
			rc := n.Recipes[0]
			note := ""
			if n.RecipeCount > 1 {
				note = fmt.Sprintf("；共 %d 个可选配方，此处按第 1 个", n.RecipeCount)
			}
			if n.TwinFallback {
				note += "；配方取自同名原版物品"
			}
			fmt.Fprintf(&b, "%s- %s ×%d：在%s合成（每次产 %d 个，需合成 %d 次%s）\n",
				pad, name, n.Need, rc.Station, rc.ResultCount, rc.Times, note)
			lines++
			for _, ch := range rc.Ingredients {
				write(ch, indent+1)
			}
		}
		write(v.Target, 0)
		if lines >= craftToolTreeLineLimit {
			b.WriteString("……合成路线较长，已省略更深层级\n")
		}
	}

	if len(v.Leaves) > 0 {
		b.WriteString("基础材料合计（按默认配方逐层展开汇总、同名物品已合并）：\n")
		for i, lf := range v.Leaves {
			if i >= craftToolLeafLimit {
				fmt.Fprintf(&b, "- 其余 %d 种材料未列出\n", len(v.Leaves)-i)
				break
			}
			name := lf.NameZH
			if name == "" {
				name = lf.Name
			}
			tags := []string{}
			if lf.Source != "" {
				tags = append(tags, lf.Source)
			}
			if lf.Stage != "" {
				tags = append(tags, lf.Stage)
			}
			tagText := ""
			if len(tags) > 0 {
				tagText = "（" + strings.Join(tags, "·") + "）"
			}
			fmt.Fprintf(&b, "- %s ×%d%s\n", name, lf.Need, tagText)
		}
	}
	if v.Truncated {
		b.WriteString("提示：合成树存在循环配方、超深层级或配方/节点过多，部分分支已截断；可让玩家在界面「合成树」面板逐节点查看。\n")
	}
	return b.String()
}
