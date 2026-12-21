package main

import (
	"testing"

	"Terraria_helper/internal/kb"
)

func TestItemGallery(t *testing.T) {
	repo := newPlayModeStubRepo()
	repo.items[10] = kb.Item{ID: 10, Source: "calamity", Name: "Test Blade A", NameZH: "测试武器甲", ImageURL: "/items/a.png", Type: "weapon", Stage: "hardmode"}
	repo.items[11] = kb.Item{ID: 11, Source: "calamity", Name: "Test Blade B", NameZH: "测试武器乙", ImageURL: "/items/b.png", Type: "weapon", Stage: "hardmode"}
	repo.items[12] = kb.Item{ID: 12, Source: "calamity", Name: "Test Bow", NameZH: "测试弓", ImageURL: "/items/c.png", DamageType: "ranged", Stage: "pre-hardmode"}
	repo.items[14] = kb.Item{ID: 14, Source: "calamity", Name: "No Pic", NameZH: "无图测试", Type: "weapon"}

	svc := NewAssistantService(repo, nil)
	svc.SetPlayMode("calamity")

	page, err := svc.GetItemGallery("", "", "", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	// 灾厄带图物品：2（灾厄刃）、10、11、12；无图的 14/5 不收
	if page.Total != 4 || len(page.Items) != 2 {
		t.Fatalf("分页总数错误: total=%d items=%d", page.Total, len(page.Items))
	}
	if page.Mode != playModeCalamity || page.ModeLabel != "灾厄" {
		t.Fatalf("版本字段错误: %+v", page)
	}
	if page.Items[0].ID != 2 || page.Items[1].ID != 10 {
		t.Fatalf("第一页应按 id 升序: %+v", page.Items)
	}
	if page.Items[1].Type != "武器" || page.Items[1].Stage != "困难模式" {
		t.Fatalf("类型/阶段应中文化: %+v", page.Items[1])
	}
	if page.Items[0].Type != galleryEmptyType || page.Items[0].Stage != galleryEmptyStage {
		t.Fatalf("空类型/阶段应归入其他/未标注: %+v", page.Items[0])
	}

	second, err := svc.GetItemGallery("", "", "", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 2 || second.Items[0].ID != 11 || second.Items[1].ID != 12 {
		t.Fatalf("第二页错误: %+v", second.Items)
	}

	// 类型筛选：武器（10、11）
	onlyWeapon, err := svc.GetItemGallery("", "武器", "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if onlyWeapon.Total != 2 || len(onlyWeapon.Items) != 2 {
		t.Fatalf("类型筛选错误: %+v", onlyWeapon)
	}
	// 阶段筛选：困难模式（10、11）
	onlyHard, err := svc.GetItemGallery("", "", "困难模式", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if onlyHard.Total != 2 {
		t.Fatalf("阶段筛选错误: total=%d", onlyHard.Total)
	}
	// 关键词：中文与英文（大小写不敏感）
	if kw, err := svc.GetItemGallery("测试", "", "", 0, 60); err != nil || kw.Total != 3 {
		t.Fatalf("中文关键词筛选错误: %+v err=%v", kw, err)
	}
	if kw, err := svc.GetItemGallery("test blade", "", "", 0, 60); err != nil || kw.Total != 2 {
		t.Fatalf("英文关键词筛选错误: %+v err=%v", kw, err)
	}
	if kw, err := svc.GetItemGallery("不存在的东西", "", "", 0, 60); err != nil || kw.Total != 0 || len(kw.Items) != 0 || kw.Items == nil {
		t.Fatalf("空结果应返回空切片: %+v err=%v", kw, err)
	}

	// facets：包含中文化后的分类与计数
	kinds := map[string]int{}
	for _, f := range page.Kinds {
		kinds[f.Value] = f.Count
	}
	if kinds["武器"] != 2 || kinds["远程"] != 1 || kinds[galleryEmptyType] != 1 {
		t.Fatalf("类型 faceted 统计错误: %+v", page.Kinds)
	}

	// 切换原版：只看原版带图物品（1 原版刃）
	svc.SetPlayMode("vanilla")
	vanilla, err := svc.GetItemGallery("", "", "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if vanilla.Total != 1 || vanilla.Items[0].ID != 1 || vanilla.ModeLabel != "原版" {
		t.Fatalf("原版图鉴错误: %+v", vanilla)
	}
}
