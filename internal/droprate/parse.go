// Package droprate 解析 Terraria / Calamity Wiki 掉落字段里按难度区分的 HTML 结构，
// 把「普通 / 专家 / 大师 / 复仇 / 死亡」各自的掉率与数量区间拼成一段可读文本。
//
// 原版 Wiki (terraria.wiki.gg) 的 Drops.rate / Drops.quantity 示例：
//
//	<span class="mode-content"><span class="m-normal">1%</span><span class="m-expert-master">[[专家模式|<abbr class="mode-exclusive expert" title="专家模式 ">2%</abbr>]]</span></span>
//
// 灾厄 Wiki (calamity.wiki.gg) 的 Drops.Chance / Drops.Amount 示例：
//
//	8.33%&#32;/&#32;'''<abbr class="expert_value" style="cursor:pointer;" title="Expert Mode">14.29%</abbr>''' <span class="i">[[File:Expert Indicator...]]</span>
package droprate

import (
	"html"
	"regexp"
	"strconv"
	"strings"
)

type diffPart struct {
	Label string
	Value string
}

var (
	tagRe         = regexp.MustCompile(`<[^>]*>`)
	fileLinkRe    = regexp.MustCompile(`(?s)\[\[File:[^\]]*\]\]`)
	wikiLinkRe    = regexp.MustCompile(`(?s)\[\[([^\]\|#]*\|)?([^\]]*)\]\]`)
	entityRe      = regexp.MustCompile(`&#\d+;|&[a-z]+;`)
	quoteRe       = regexp.MustCompile(`'{2,}`)
	spaceRe       = regexp.MustCompile(`\s+`)
	modeSpanTagRe = regexp.MustCompile(`<span class="(m-[^"]+)">`)
	trailingRe    = regexp.MustCompile(`(?s)(?:</span>\s*)+$`)
	openWikiLink  = regexp.MustCompile(`\[\[[^\]|#]*\|`)
	abbrRe        = regexp.MustCompile(`(?s)<abbr class="([^"]*)"[^>]*>(.*?)</abbr>`)
	iconSpanRe    = regexp.MustCompile(`(?s)<span class="i">.*?</span>`)
	// 只切「&#32;/&#32;」或「 / 」，别把 HTML 闭合标签 </abbr> 的斜杠当成难度分隔符
	calamitySplit = regexp.MustCompile(`(?:&#32;)+/(?:&#32;)+|\s+/\s+`)
)

// CleanText 去掉 Wiki 标记与 HTML，保留纯文本数值（含 % 与 –/-）。
func CleanText(s string) string {
	s = fileLinkRe.ReplaceAllString(s, "")
	s = wikiLinkRe.ReplaceAllString(s, "$2")
	s = openWikiLink.ReplaceAllString(s, "") // 兜底：未闭合的 [[专家模式| 前缀
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = entityRe.ReplaceAllString(s, "")
	s = quoteRe.ReplaceAllString(s, "")
	s = spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	return s
}

func vanillaModeLabel(class string) string {
	fields := strings.Fields(class)
	for _, f := range fields {
		switch f {
		case "m-expert-master":
			return "专家·大师"
		case "m-expert":
			return "专家"
		case "m-master":
			return "大师"
		case "m-normal", "m-journey":
			return "普通"
		}
	}
	return ""
}

func calamityModeLabel(class string) string {
	fields := strings.Fields(class)
	for _, f := range fields {
		switch f {
		case "expert_value":
			return "专家"
		case "revengeance_value":
			return "复仇"
		case "death_value":
			return "死亡"
		case "master_value":
			return "大师"
		}
	}
	return ""
}

// ParseMode 返回按难度拆分后的 (标签, 值) 列表；hasDiff=false 表示没有分难度差异。
func ParseMode(raw string) (parts []diffPart, hasDiff bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	if parts, ok := parseVanilla(s); ok {
		return finalize(parts)
	}
	if parts, ok := parseCalamity(s); ok {
		return finalize(parts)
	}
	return nil, false
}

func parseVanilla(s string) ([]diffPart, bool) {
	idx := strings.Index(s, `class="mode-content"`)
	if idx < 0 {
		return nil, false
	}
	rest := s[idx:]
	// 按每个 <span class="m-..."> 的起点切段，避免内部嵌套 <span class="mode-exclusive ...">
	// 导致非贪婪正则提前截断（如 [[专家模式|<span ...>1.99%</span>]]）
	starts := modeSpanTagRe.FindAllStringSubmatchIndex(rest, -1)
	var parts []diffPart
	for i, loc := range starts {
		class := rest[loc[2]:loc[3]]
		end := len(rest)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		body := trailingRe.ReplaceAllString(rest[loc[1]:end], "")
		label := vanillaModeLabel(class)
		val := CleanText(body)
		if label == "" || val == "" {
			continue
		}
		parts = append(parts, diffPart{Label: label, Value: val})
	}
	return parts, len(parts) > 0
}

func parseCalamity(s string) ([]diffPart, bool) {
	if !strings.Contains(s, "_value") {
		return nil, false
	}
	s = iconSpanRe.ReplaceAllString(s, "")
	segs := calamitySplit.Split(s, -1)
	var parts []diffPart
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if m := abbrRe.FindStringSubmatch(seg); len(m) == 3 {
			label := calamityModeLabel(m[1])
			val := CleanText(m[2])
			if label != "" && val != "" {
				parts = append(parts, diffPart{Label: label, Value: val})
			}
			continue
		}
		val := CleanText(seg)
		if val != "" {
			parts = append(parts, diffPart{Label: "普通", Value: val})
		}
	}
	return parts, len(parts) > 0
}

func finalize(parts []diffPart) ([]diffPart, bool) {
	if len(parts) == 1 {
		// 灾厄存在「仅复仇 / 仅专家 / 仅死亡」这类单档写法，标签要保留
		if parts[0].Label != "普通" {
			return parts, true
		}
		return nil, false
	}
	if len(parts) == 0 {
		return nil, false
	}
	// 所有档位数值相同就视为无差异，不啰嗦
	first := parts[0].Value
	same := true
	for _, p := range parts[1:] {
		if p.Value != first {
			same = false
			break
		}
	}
	if same {
		return nil, false
	}
	// 合并重复标签（如多个「普通」段）
	var out []diffPart
	seen := map[string]int{}
	for _, p := range parts {
		if i, ok := seen[p.Label]; ok {
			out[i].Value += " / " + p.Value
		} else {
			seen[p.Label] = len(out)
			out = append(out, p)
		}
	}
	return out, true
}

// JoinParts 把分难度片段拼成「普通 1% / 专家·大师 2%」。
func JoinParts(parts []diffPart) string {
	list := make([]string, 0, len(parts))
	for _, p := range parts {
		list = append(list, p.Label+" "+p.Value)
	}
	return strings.Join(list, " / ")
}

// ParseQuantity 解析数量文本，取普通档（没有则取第一档）的最小/最大值。
func ParseQuantity(raw string) (int, int) {
	parts, hasDiff := ParseMode(raw)
	s := CleanText(raw)
	if hasDiff {
		for _, p := range parts {
			if p.Label == "普通" {
				s = p.Value
				break
			}
		}
	}
	s = strings.ReplaceAll(s, "–", "-")
	s = strings.ReplaceAll(s, "—", "-")
	fields := strings.Fields(s)
	if len(fields) > 0 {
		s = fields[0]
	}
	parts2 := strings.Split(s, "-")
	min, _ := strconv.Atoi(strings.TrimSpace(parts2[0]))
	if len(parts2) > 1 {
		if max, _ := strconv.Atoi(strings.TrimSpace(parts2[1])); max > 0 {
			return min, max
		}
	}
	if min <= 0 {
		min = 1
	}
	return min, min
}

// DifficultyMask 返回适用的难度位掩码：bit0=普通, bit1=专家(含复仇/死亡), bit2=大师。
// hasDiff=false 时返回 0（ caller 沿用 Wiki 的 normal/expert/master 标记）。
func DifficultyMask(parts []diffPart) int {
	mask := 0
	for _, p := range parts {
		switch p.Label {
		case "普通":
			mask |= 1
		case "专家", "复仇", "死亡":
			mask |= 2
		case "专家·大师":
			mask |= 2 | 4
		case "大师":
			mask |= 4
		}
	}
	return mask
}

// Compose 把 Wiki 的 rate 与 quantity 原始字段合成一条 drops.rate_text，
// 同时给出普通档数量区间与难度适用范围掩码。
func Compose(rateRaw, qtyRaw string) (rateText string, qtyMin, qtyMax int, diffMask int) {
	rateParts, rateDiff := ParseMode(rateRaw)
	qtyParts, qtyDiff := ParseMode(qtyRaw)

	if rateDiff {
		rateText = JoinParts(rateParts)
	} else {
		rateText = CleanText(rateRaw)
	}
	if qtyDiff {
		if rateText != "" {
			rateText += "（数量 " + JoinParts(qtyParts) + "）"
		} else {
			rateText = "数量 " + JoinParts(qtyParts)
		}
	}
	qtyMin, qtyMax = ParseQuantity(qtyRaw)
	diffMask = DifficultyMask(rateParts)
	if diffMask == 0 {
		diffMask = DifficultyMask(qtyParts)
	}
	return rateText, qtyMin, qtyMax, diffMask
}
