package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"Terraria_helper/internal/kb"
)

// 视觉 prompt 瘦身不能丢掉样图数据源与首领清单能力
func TestVisionPromptKeepsRecognizedLine(t *testing.T) {
	for _, marker := range []string{"图片内容：", "玩家意图：", "识别到的物品：", "首领清单", "已击败"} {
		if !strings.Contains(visionDescribePrompt, marker) {
			t.Fatalf("视觉 prompt 缺少 %q", marker)
		}
	}
}

func TestParseRecognizedItems(t *testing.T) {
	cases := []struct {
		name string
		desc string
		want []string
	}{
		{
			name: "标准三段格式",
			desc: "图片内容：背包里有一把泰拉刃和星旋机枪。\n玩家意图：想查这些装备怎么获得。\n识别到的物品：泰拉刃、星旋机枪",
			want: []string{"泰拉刃", "星旋机枪"},
		},
		{
			name: "括号英文名与等字",
			desc: "识别到的物品：**泰拉刃（Terra Blade）、星旋机枪等。**",
			want: []string{"泰拉刃", "Terra Blade", "星旋机枪"},
		},
		{
			name: "序号与英文逗号",
			desc: "识别到的物品：1. 天顶剑 2. 泰拉刃",
			want: []string{"天顶剑", "泰拉刃"},
		},
		{
			name: "英文原名",
			desc: "识别到的物品：Terra Blade, Star Wrath",
			want: []string{"Terra Blade", "Star Wrath"},
		},
		{
			name: "无物品",
			desc: "图片内容：这是首领清单界面。\n识别到的物品：无",
			want: nil,
		},
		{
			name: "没有该行",
			desc: "图片内容：一把剑。\n玩家意图：问问怎么合成。",
			want: nil,
		},
		{
			name: "过滤泛词",
			desc: "识别到的物品：武器、装备、天顶剑",
			want: []string{"天顶剑"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRecognizedItems(tc.desc)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseRecognizedItems() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMatchRecognizedItemsByPlayMode(t *testing.T) {
	svc := NewAssistantService(newPlayModeStubRepo(), nil)
	ctx := context.Background()

	svc.SetPlayMode("vanilla")
	got := svc.matchRecognizedItems(ctx, []string{"原版刃", "Vanilla Blade", "灾厄刃"})
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("原版模式只应匹配原版物品，got %+v", got)
	}

	svc.SetPlayMode("calamity")
	got = svc.matchRecognizedItems(ctx, []string{"灾厄刃", "原版刃"})
	if len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("灾厄模式只应匹配灾厄物品，got %+v", got)
	}
}

func TestAttachRecognizedItems(t *testing.T) {
	svc := NewAssistantService(newPlayModeStubRepo(), nil)
	ctx := context.Background()
	item, ok := svc.matchOneRecognizedItem(ctx, "灾厄刃", playModeCalamity)
	if !ok {
		t.Fatal("应匹配到灾厄刃")
	}
	ans := AnswerDTO{Items: []ItemCard{{ID: 2, Name: "Calamity Blade", NameZH: "灾厄刃", ImageURL: "dup"}}}
	svc.attachRecognizedItems(&ans, []kb.Item{item, {ID: 9, Name: "No Image", NameZH: "无图物品"}})
	if len(ans.Recognized) != 1 || ans.Recognized[0].ID != 2 {
		t.Fatalf("识别卡片应去重且只收有图物品: %+v", ans.Recognized)
	}
	if len(ans.Items) != 1 || ans.Items[0].ID != 2 {
		t.Fatalf("Items 应去重合并: %+v", ans.Items)
	}
	if ans.Items[0].ImageURL != "https://example.invalid/2.png" {
		t.Fatalf("识别到的卡片应覆盖到 Items 最前: %+v", ans.Items[0])
	}
}
