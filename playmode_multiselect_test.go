package main

import (
	"strings"
	"testing"
)

func TestNormalizePlayModeMulti(t *testing.T) {
	cases := map[string]string{
		"vanilla":                  "vanilla",
		"calamity":                 "calamity",
		"fargo":                    "fargo",
		"原版":                       "vanilla",
		"vanilla,calamity,fargo":   "vanilla,calamity,fargo",
		"原版,法狗":                   "vanilla,fargo",
		"fargo,原版,fargo,calamity": "fargo,vanilla,calamity",
		"":                         "calamity",
		"garbage":                  "calamity",
	}
	for in, want := range cases {
		if got := normalizePlayMode(in); got != want {
			t.Errorf("normalizePlayMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSourceMatchesPlayModeMulti(t *testing.T) {
	mode := "vanilla,fargo"
	if !sourceMatchesPlayMode("vanilla", mode) {
		t.Error("vanilla 应命中")
	}
	if !sourceMatchesPlayMode("fargo", mode) {
		t.Error("fargo 应命中")
	}
	if sourceMatchesPlayMode("calamity", mode) {
		t.Error("calamity 未启用，不应命中")
	}
	// 单选兼容
	if !sourceMatchesPlayMode("calamity", "calamity") {
		t.Error("单选 calamity 应命中")
	}
}

func TestDocMatchesPlayModeMulti(t *testing.T) {
	// 仅法狗：法狗专题放行，灾厄专题拦截
	mode := "fargo"
	if !docMatchesPlayMode("fargo_eternity", mode) {
		t.Error("fargo_eternity 应放行")
	}
	if docMatchesPlayMode("calamity_guides", mode) {
		t.Error("calamity_guides 未启用灾厄，应拦截")
	}
	if !docMatchesPlayMode("vanilla", mode) {
		t.Error("通用 vanilla 攻略应始终放行")
	}
	// 灾厄+法狗共存：两者都放行
	mode = "calamity,fargo"
	if !docMatchesPlayMode("calamity_guides", mode) {
		t.Error("灾厄已启用，calamity_guides 应放行")
	}
	if !docMatchesPlayMode("fargo_eternity", mode) {
		t.Error("法狗已启用，fargo_eternity 应放行")
	}
}

func TestPlayModeLabelMulti(t *testing.T) {
	if got := playModeLabel("vanilla,fargo"); got != "原版+法狗" {
		t.Errorf("label = %q", got)
	}
	if got := playModeLabelEN("vanilla,calamity,fargo"); got != "Vanilla+Calamity+Fargo" {
		t.Errorf("labelEN = %q", got)
	}
}

func TestPromptPlayModeRuleMulti(t *testing.T) {
	rule := promptPlayModeRule("fargo")
	if !strings.Contains(rule, "法狗") || !strings.Contains(rule, "fargo") {
		t.Error("法狗规则应含版本中文名与 source 名")
	}
	if strings.Contains(rule, "灾厄(calamity)") {
		t.Error("仅法狗时不应列出灾厄 source")
	}
	rule2 := promptPlayModeRule("vanilla,fargo")
	if !strings.Contains(rule2, "原版(vanilla)") || !strings.Contains(rule2, "法狗/Fargo(fargo)") {
		t.Error("组合规则应含所有启用 source")
	}
	if !strings.Contains(rule2, "未启用") {
		t.Error("多选规则应提醒不混入未启用版本")
	}
}
