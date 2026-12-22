package droprate

import (
	"regexp"
	"strconv"
	"strings"
)

// 难度档位（与原版三档对齐；灾厄「复仇/死亡」归入专家/大师档）。
const (
	DiffNormal = "normal"
	DiffExpert = "expert"
	DiffMaster = "master"
)

// DifficultyLabel 返回难度的中文名。
func DifficultyLabel(d string) string {
	switch normalizeDiff(d) {
	case DiffExpert:
		return "专家"
	case DiffMaster:
		return "大师"
	default:
		return "普通"
	}
}

func normalizeDiff(d string) string {
	switch strings.ToLower(strings.TrimSpace(d)) {
	case "expert", "专家", "复仇", "revengeance", "死亡", "death":
		return DiffExpert
	case "master", "大师", "传奇", "恶意":
		return DiffMaster
	default:
		return DiffNormal
	}
}

var (
	// 一条分难度片段的开头标签，如「普通 25%」「专家·大师 43.75%」。
	diffLabelRe  = regexp.MustCompile(`^(普通|专家·大师|专家|大师|复仇|死亡)\s+`)
	legacyTagRe  = regexp.MustCompile(`前代主机版|3DS版|旧主机版`)
	modernTagRe  = regexp.MustCompile(`电脑版|主机版|移动版|Switch版`)
	bracketRe    = regexp.MustCompile(`\([^)]*\)|（[^）]*）`)
	percentNumRe = regexp.MustCompile(`\d+(?:\.\d+)?\s*%(?:\s*[-–]\s*\d+(?:\.\d+)?\s*%)?`)
	beforeNumRe  = regexp.MustCompile(`(\d+(?:\.\d+)?\s*%(?:\s*[-–]\s*\d+(?:\.\d+)?\s*%)?)\s*$`)
	afterNumRe   = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?\s*%(?:\s*[-–]\s*\d+(?:\.\d+)?\s*%)?)`)
)

type cutRange struct{ start, end int }

// Select 按指定难度从一条掉率文本里挑出对应档位的展示文本。
//
// 返回：
//   - text：该难度下应展示的文本；空串表示「仅旧平台限定，现代版不适用」，调用方应过滤该条。
//   - full：原始完整文本（保留分难度与平台说明，供悬浮提示或复制）。
//   - note：平台/难度补充说明（如「旧平台 0.5%」）。
func Select(rateText, difficulty string) (text, full, note string) {
	full = strings.TrimSpace(rateText)
	if full == "" {
		return "", "", ""
	}
	diff := normalizeDiff(difficulty)
	modern, legacy := splitPlatform(full)
	notes := make([]string, 0, 2)

	// 没有现代平台数值 → 纯旧平台限定，不展示在默认掉落列表中。
	if modern == "" {
		return "", full, "仅旧平台（前代主机版/3DS版）限定"
	}
	if v := percentNumRe.FindString(legacy); v != "" {
		notes = append(notes, "旧平台 "+strings.TrimSpace(v))
	}

	selected, diffNote := pickDifficulty(modern, diff)
	if diffNote != "" {
		notes = append(notes, diffNote)
	}
	return selected, full, strings.Join(notes, "；")
}

// splitPlatform 把「现代平台数值」和「前代主机版/3DS版数值」拆开。
// 现代平台括号（如「(电脑版、主机版、和移动版)」）只删除注释、保留数值；
// 旧平台括号连同紧邻的数值一并剔除，返回 (现代文本, 旧平台片段)。
func splitPlatform(s string) (modern, legacy string) {
	locs := bracketRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return normalizeSlash(s), ""
	}
	var cuts []cutRange
	var legacyParts []string
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		tag := s[start:end]
		if legacyTagRe.MatchString(tag) {
			// 向前吞掉紧邻的数值（如「0.4% (前代主机版、和3DS版)」）
			if m := beforeNumRe.FindStringSubmatchIndex(s[:start]); len(m) == 4 {
				start = m[2]
			}
			// 向后吞掉紧邻的数值（如「(前代主机版、和3DS版) 0.56%」）
			if m := afterNumRe.FindStringSubmatchIndex(s[end:]); len(m) == 4 {
				end += m[3]
			}
			legacyParts = append(legacyParts, strings.TrimSpace(s[start:end]))
			cuts = append(cuts, cutRange{start, end})
		} else if modernTagRe.MatchString(tag) {
			cuts = append(cuts, cutRange{start, end})
		}
	}
	// 从后往前删除，避免下标偏移
	modern = s
	for i := len(cuts) - 1; i >= 0; i-- {
		c := cuts[i]
		modern = modern[:c.start] + modern[c.end:]
	}
	return normalizeSlash(modern), strings.Join(legacyParts, " / ")
}

var multiSlashRe = regexp.MustCompile(`\s*/\s*(?:/\s*)+`)

func normalizeSlash(s string) string {
	s = multiSlashRe.ReplaceAllString(s, " / ")
	s = spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	return strings.Trim(strings.TrimSpace(s), "/ ")
}

// splitTopLevelSlash 按顶层 " / " 切分，忽略全角/半角括号内的斜杠
// （如「专家·大师 100%（数量 普通 1–3 / 专家·大师 2–6）」不应被切开）。
func splitTopLevelSlash(s string) []string {
	rs := []rune(s)
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(rs); {
		switch rs[i] {
		case '（', '(':
			depth++
			i++
		case '）', ')':
			if depth > 0 {
				depth--
			}
			i++
		case '/':
			if depth == 0 && i+1 < len(rs) && rs[i+1] == ' ' {
				parts = append(parts, string(rs[start:i]))
				i += 2
				start = i
			} else {
				i++
			}
		default:
			i++
		}
	}
	parts = append(parts, string(rs[start:]))
	return parts
}

// pickDifficulty 在分难度文本里按难度取对应档位。
func pickDifficulty(s string, diff string) (selected, note string) {
	parts := splitTopLevelSlash(s)
	hasDiffLabel := false
	var matched []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		m := diffLabelRe.FindStringSubmatch(p)
		if len(m) < 2 {
			matched = append(matched, p)
			continue
		}
		hasDiffLabel = true
		if labelMatches(m[1], diff) {
			if val := strings.TrimSpace(diffLabelRe.ReplaceAllString(p, "")); val != "" {
				matched = append(matched, val)
			}
		}
	}
	if !hasDiffLabel {
		return s, ""
	}
	if len(matched) == 0 {
		return s, "当前难度未单独标注"
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(matched))
	for _, v := range matched {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return strings.Join(out, " / "), ""
}

func labelMatches(label, diff string) bool {
	switch label {
	case "普通":
		return diff == DiffNormal
	case "专家", "复仇":
		return diff == DiffExpert
	case "大师":
		return diff == DiffMaster
	case "专家·大师", "死亡":
		return diff == DiffExpert || diff == DiffMaster
	default:
		return false
	}
}

var firstFloatRe = regexp.MustCompile(`\d+(?:\.\d+)?`)

// Percent 返回文本里第一个百分比数值；解析不到返回 -1。
func Percent(s string) float64 {
	m := percentNumRe.FindString(s)
	if m == "" {
		return -1
	}
	v, err := strconv.ParseFloat(firstFloatRe.FindString(m), 64)
	if err != nil || v < 0 {
		return -1
	}
	if v > 100 {
		return 100
	}
	return v
}
