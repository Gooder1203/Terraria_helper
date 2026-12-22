package droprate

import "testing"

func TestSelectByDifficulty(t *testing.T) {
	cases := []struct {
		raw, diff, wantText, wantNote string
	}{
		{"普通 25% / 专家·大师 43.75%", DiffNormal, "25%", ""},
		{"普通 25% / 专家·大师 43.75%", DiffExpert, "43.75%", ""},
		{"普通 25% / 专家·大师 43.75%", DiffMaster, "43.75%", ""},
		{"普通 97.09% / 专家·大师 100%（数量 普通 1–3 / 专家·大师 2–6）", DiffExpert, "100%（数量 普通 1–3 / 专家·大师 2–6）", ""},
		{"0.4% (前代主机版、和3DS版)", DiffNormal, "", "仅旧平台（前代主机版/3DS版）限定"},
		{"1% (电脑版、主机版、和移动版)0.5% (前代主机版、和3DS版)", DiffNormal, "1%", "旧平台 0.5%"},
		{"(电脑版、主机版、和移动版) 1% / (前代主机版、和3DS版) 0.56%", DiffNormal, "1%", "旧平台 0.56%"},
		{"普通 2% (电脑版、主机版、和移动版)1% (前代主机版、和3DS版) / 专家·大师 4%", DiffNormal, "2%", "旧平台 1%"},
		{"普通 2% (电脑版、主机版、和移动版)1% (前代主机版、和3DS版) / 专家·大师 4%", DiffExpert, "4%", "旧平台 1%"},
		{"普通 4.17% - 12.5% (电脑版、主机版、和移动版) / 25% - 50% (前代主机版、和3DS版) / 专家·大师 27.27% - 60%", DiffNormal, "4.17% - 12.5%", "旧平台 25% - 50%"},
		{"普通 4.17% - 12.5% (电脑版、主机版、和移动版) / 25% - 50% (前代主机版、和3DS版) / 专家·大师 27.27% - 60%", DiffExpert, "27.27% - 60%", "旧平台 25% - 50%"},
	}
	for _, c := range cases {
		got, full, note := Select(c.raw, c.diff)
		if got != c.wantText || note != c.wantNote {
			t.Errorf("Select(%q, %s) = (%q, %q), want (%q, %q)", c.raw, c.diff, got, note, c.wantText, c.wantNote)
		}
		if full != c.raw {
			t.Errorf("Select(%q) full = %q, want original", c.raw, full)
		}
	}
}

func TestPercent(t *testing.T) {
	cases := map[string]float64{
		"25%":           25,
		"43.75%":        43.75,
		"4.17% - 12.5%": 4.17,
		"1–3":           -1,
		"":              -1,
	}
	for in, want := range cases {
		if got := Percent(in); got != want {
			t.Errorf("Percent(%q)=%v want %v", in, got, want)
		}
	}
}
