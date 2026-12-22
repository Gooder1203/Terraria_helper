package main

import (
	"context"
	"strings"
	"testing"

	"Terraria_helper/internal/kb"
)

// playModeStubRepo 只实现游玩版本/合成树测试用到的方法，其余方法由嵌入的 nil 接口满足编译。
type playModeStubRepo struct {
	kb.Repository
	items   map[int]kb.Item
	recipes []kb.Recipe
	drops   []kb.Drop
	npcs    map[int]kb.NPC
}

func (r *playModeStubRepo) FindItemByID(ctx context.Context, id int) (*kb.Item, error) {
	it, ok := r.items[id]
	if !ok {
		return nil, nil
	}
	return &it, nil
}

func (r *playModeStubRepo) RecipesProducing(ctx context.Context, itemID int) ([]kb.Recipe, error) {
	var out []kb.Recipe
	for _, rc := range r.recipes {
		if rc.ResultItemID == itemID {
			out = append(out, rc)
		}
	}
	return out, nil
}

func (r *playModeStubRepo) RecipesUsing(ctx context.Context, itemID int) ([]kb.Recipe, error) {
	var out []kb.Recipe
	for _, rc := range r.recipes {
		for _, ing := range rc.Ingredients {
			if ing.ItemID == itemID {
				out = append(out, rc)
				break
			}
		}
	}
	return out, nil
}

func (r *playModeStubRepo) DropsForItem(ctx context.Context, itemID int) ([]kb.Drop, error) {
	var out []kb.Drop
	for _, d := range r.drops {
		if d.ItemID == itemID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (r *playModeStubRepo) FindNPCByID(ctx context.Context, id int) (*kb.NPC, error) {
	n, ok := r.npcs[id]
	if !ok {
		return nil, nil
	}
	return &n, nil
}

func (r *playModeStubRepo) SearchItems(ctx context.Context, keyword string) ([]kb.Item, error) {
	var out []kb.Item
	for _, it := range r.items {
		if strings.Contains(it.Name, keyword) || strings.Contains(it.NameZH, keyword) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (r *playModeStubRepo) FindItemsByExactName(ctx context.Context, name string) ([]kb.Item, error) {
	var out []kb.Item
	for _, it := range r.items {
		if strings.EqualFold(it.Name, name) || strings.EqualFold(it.NameZH, name) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (r *playModeStubRepo) ListItemsForGallery(ctx context.Context, source string) ([]kb.Item, error) {
	var out []kb.Item
	for _, it := range r.items {
		if it.Source == source && it.ImageURL != "" {
			out = append(out, it)
		}
	}
	return out, nil
}

func newPlayModeStubRepo() *playModeStubRepo {
	return &playModeStubRepo{
		items: map[int]kb.Item{
			1: {ID: 1, Source: "vanilla", Name: "Vanilla Blade", NameZH: "原版刃", ImageURL: "https://example.invalid/1.png"},
			2: {ID: 2, Source: "calamity", Name: "Calamity Blade", NameZH: "灾厄刃", ImageURL: "https://example.invalid/2.png"},
			3: {ID: 3, Source: "vanilla", Name: "Vanilla Bar", NameZH: "原版锭"},
			4: {ID: 4, Source: "vanilla", Name: "Vanilla Ore", NameZH: "原版矿"},
			5: {ID: 5, Source: "calamity", Name: "Calamity Bar", NameZH: "灾厄锭"},
		},
		recipes: []kb.Recipe{
			{
				ID: 1, Source: "vanilla", ResultItemID: 1, ResultCount: 1, Station: "Iron Anvil",
				Ingredients: []kb.Ingredient{{ItemID: 3, Count: 2}},
			},
			{
				ID: 2, Source: "calamity", ResultItemID: 2, ResultCount: 1, Station: "Calamity Forge",
				Ingredients: []kb.Ingredient{{ItemID: 5, Count: 2}},
			},
			{
				ID: 3, Source: "vanilla", ResultItemID: 3, ResultCount: 1, Station: "Furnace",
				Ingredients: []kb.Ingredient{{ItemID: 4, Count: 3}},
			},
		},
	}
}

func TestPlayModeNormalize(t *testing.T) {
	if normalizePlayMode("") != playModeCalamity {
		t.Fatalf("空值应回落默认灾厄")
	}
	if normalizePlayMode("Vanilla") != playModeVanilla || normalizePlayMode("原版") != playModeVanilla {
		t.Fatalf("vanilla 归一失败")
	}
	if normalizePlayMode("calamity") != playModeCalamity || normalizePlayMode("灾厄") != playModeCalamity {
		t.Fatalf("calamity 归一失败")
	}
}

func TestCraftTreeStrictPlayMode(t *testing.T) {
	svc := NewAssistantService(newPlayModeStubRepo(), nil)
	if svc.GetPlayMode() != playModeCalamity {
		t.Fatalf("默认游玩版本应为灾厄，got %q", svc.GetPlayMode())
	}

	// 原版模式：只展开原版配方与原版材料
	svc.SetPlayMode("vanilla")
	tree, err := svc.GetCraftTree(1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Mode != playModeVanilla || tree.ModeLabel != "原版" {
		t.Fatalf("版本字段错误: %+v", tree)
	}
	if len(tree.Target.Recipes) != 1 || tree.Target.Recipes[0].Source != "原版" {
		t.Fatalf("原版模式应只含原版配方: %+v", tree.Target.Recipes)
	}
	if len(tree.Leaves) != 1 || tree.Leaves[0].Name != "Vanilla Ore" || tree.Leaves[0].Need != 30 {
		t.Fatalf("原版基础材料汇总错误: %+v", tree.Leaves)
	}
	// 原版模式下查灾厄物品：不借原版/不展开，并说明属于另一版本
	other, err := svc.GetCraftTree(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Target.Recipes) != 0 {
		t.Fatalf("原版模式不应展开灾厄配方: %+v", other.Target.Recipes)
	}
	if txt := formatCraftTreeText(other); !strings.Contains(txt, "属于灾厄") || !strings.Contains(txt, "不展开另一版本") {
		t.Fatalf("版本不匹配提示缺失: %s", txt)
	}

	// 灾厄模式：只展开灾厄配方，原版物品不展开
	svc.SetPlayMode("calamity")
	ctree, err := svc.GetCraftTree(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctree.Target.Recipes) != 1 || ctree.Target.Recipes[0].Source != "灾厄" {
		t.Fatalf("灾厄模式应只含灾厄配方: %+v", ctree.Target.Recipes)
	}
	if len(ctree.Leaves) != 1 || ctree.Leaves[0].Name != "Calamity Bar" || ctree.Leaves[0].Need != 4 {
		t.Fatalf("灾厄基础材料汇总错误: %+v", ctree.Leaves)
	}
	vother, err := svc.GetCraftTree(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(vother.Target.Recipes) != 0 {
		t.Fatalf("灾厄模式不应展开原版配方: %+v", vother.Target.Recipes)
	}
}

func TestToolsFilterByPlayMode(t *testing.T) {
	svc := NewAssistantService(newPlayModeStubRepo(), nil)
	ctx := context.Background()

	svc.SetPlayMode("vanilla")
	var ans AnswerDTO
	out, err := svc.runTool(ctx, "search_items", `{"keyword":"刃"}`, &ans)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "原版刃") || strings.Contains(out, "灾厄刃") {
		t.Fatalf("原版模式 search_items 混入灾厄: %s", out)
	}
	recipes, err := svc.runTool(ctx, "recipes_producing", `{"item_id":1}`, &ans)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recipes, "原版锭") || strings.Contains(strings.ToLower(recipes), "calamity") {
		t.Fatalf("原版模式 recipes_producing 结果错误: %s", recipes)
	}

	svc.SetPlayMode("calamity")
	out, err = svc.runTool(ctx, "search_items", `{"keyword":"刃"}`, &ans)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "灾厄刃") || strings.Contains(out, "原版刃") {
		t.Fatalf("灾厄模式 search_items 混入原版: %s", out)
	}
	// 灾厄模式下查原版物品配方：不给原版配方
	none, err := svc.runTool(ctx, "recipes_producing", `{"item_id":1}`, &ans)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(none, "原版锭") {
		t.Fatalf("灾厄模式不应返回原版配方: %s", none)
	}
}

func TestPromptPlayModeRule(t *testing.T) {
	if s := promptPlayModeRule("vanilla"); !strings.Contains(s, "游玩版本：原版") || !strings.Contains(s, "不要混入其他版本") {
		t.Fatalf("原版规则缺失: %s", s)
	}
	if s := promptPlayModeRule("calamity"); !strings.Contains(s, "游玩版本：灾厄") || !strings.Contains(s, "不要混入其他版本") {
		t.Fatalf("灾厄规则缺失: %s", s)
	}
}
