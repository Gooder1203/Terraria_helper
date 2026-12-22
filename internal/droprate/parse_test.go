package droprate

import "testing"

func TestParseModeVanilla(t *testing.T) {
	raw := `<span class="mode-content"><span class="m-normal">1%</span><span class="m-expert-master">[[专家模式|<abbr class="mode-exclusive expert" title="专家模式 ">2%</abbr>]]</span></span>`
	parts, ok := ParseMode(raw)
	if !ok || len(parts) != 2 {
		t.Fatalf("应解析出 2 档：%+v ok=%v", parts, ok)
	}
	if parts[0].Label != "普通" || parts[0].Value != "1%" || parts[1].Label != "专家·大师" || parts[1].Value != "2%" {
		t.Fatalf("解析结果不符：%+v", parts)
	}
	got, qmin, qmax, mask := Compose(raw, "1")
	if got != "普通 1% / 专家·大师 2%" || qmin != 1 || qmax != 1 || mask != 7 {
		t.Fatalf("Compose 不符：%q %d-%d mask=%d", got, qmin, qmax, mask)
	}
}

func TestParseModeVanillaQuantity(t *testing.T) {
	rate := `<span class="mode-content"><span class="m-normal">97.09%</span><span class="m-expert-master">[[专家模式|<abbr class="mode-exclusive expert" title="专家模式 ">100%</abbr>]]</span></span>`
	qty := `<span class="mode-content"><span class="m-normal">1–3</span><span class="m-expert-master">[[专家模式|<abbr class="mode-exclusive expert" title="专家模式 ">2–6</abbr>]]</span></span>`
	got, qmin, qmax, _ := Compose(rate, qty)
	want := "普通 97.09% / 专家·大师 100%（数量 普通 1–3 / 专家·大师 2–6）"
	if got != want || qmin != 1 || qmax != 3 {
		t.Fatalf("数量分难度拼接不符：\n got=%q\nwant=%q\nqty=%d-%d", got, want, qmin, qmax)
	}
}

func TestParseModeVanillaThreeTiers(t *testing.T) {
	raw := `<span class="mode-content"><span class="m-normal m-journey">66.67%</span><span class="m-expert">66.67%</span><span class="m-master">[[大师模式|<abbr class="mode-exclusive master" title="大师模式 ">50%</abbr>]]</span></span>`
	parts, ok := ParseMode(raw)
	if !ok || len(parts) != 3 {
		t.Fatalf("应解析出 3 档：%+v ok=%v", parts, ok)
	}
	if parts[2].Label != "大师" || parts[2].Value != "50%" {
		t.Fatalf("大师档不符：%+v", parts[2])
	}
}

func TestParseModeCalamity(t *testing.T) {
	raw := `8.33%&#32;/&#32;'''<abbr class="expert_value" style="cursor:pointer;" title="Expert Mode">14.29%</abbr>''' <span class="i">[[File:Expert Indicator (borderless).png|link=Expert Mode|Expert Mode|10xpx]]</span>`
	parts, ok := ParseMode(raw)
	if !ok || len(parts) != 2 {
		t.Fatalf("应解析出 2 档：%+v ok=%v", parts, ok)
	}
	if parts[0].Label != "普通" || parts[0].Value != "8.33%" || parts[1].Label != "专家" || parts[1].Value != "14.29%" {
		t.Fatalf("灾厄解析不符：%+v", parts)
	}
	got, _, _, mask := Compose(raw, `8-12&#32;/&#32;'''<abbr class="expert_value" style="cursor:pointer;" title="Expert Mode">11-16</abbr>'''`)
	want := "普通 8.33% / 专家 14.29%（数量 普通 8-12 / 专家 11-16）"
	if got != want || mask != 3 {
		t.Fatalf("灾厄拼接不符：\n got=%q\nwant=%q\nmask=%d", got, want, mask)
	}
}

func TestParseModeCalamitySpecialTiers(t *testing.T) {
	raw := `'''<abbr class="revengeance_value" style="cursor:pointer;" title="Revengeance Mode">100%</abbr>''' <span class="i">[[File:Revengeance Indicator.png|link=Revengeance Mode|Revengeance Mode|25xpx]]</span>`
	parts, ok := ParseMode(raw)
	if !ok || len(parts) != 1 || parts[0].Label != "复仇" || parts[0].Value != "100%" {
		t.Fatalf("复仇档解析不符：%+v ok=%v", parts, ok)
	}
}

func TestParseModeVanillaNestedSpan(t *testing.T) {
	raw := `<span class="mode-content"><span class="m-normal m-journey">1%</span><span class="m-expert-master">[[专家模式|<span class="mode-exclusive expert" >1.99%</span>]]</span></span>`
	got, _, _, _ := Compose(raw, "1")
	want := "普通 1% / 专家·大师 1.99%"
	if got != want {
		t.Fatalf("嵌套 span 解析不符：\n got=%q\nwant=%q", got, want)
	}
}

func TestParseModeNoDiff(t *testing.T) {
	for _, raw := range []string{
		"14.29%",
		`<span class="mode-content"><span class="m-normal m-journey">66.67%</span><span class="m-expert">66.67%</span></span>`,
		"",
	} {
		parts, ok := ParseMode(raw)
		if ok || len(parts) != 0 {
			t.Fatalf("应判定为无难度差异：%q → %+v ok=%v", raw, parts, ok)
		}
	}
	got, qmin, qmax, _ := Compose("14.29%", "5-20")
	if got != "14.29%" || qmin != 5 || qmax != 20 {
		t.Fatalf("无差异拼接不符：%q %d-%d", got, qmin, qmax)
	}
}
