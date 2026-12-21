package main

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"

	"Terraria_helper/internal/kb"
)

// 识图结果里的物品名解析与资料库核对：
// 视觉模型按固定格式输出「识别到的物品：A、B」，这里解析出名称，
// 按当前游玩版本精确匹配（英文名/中文名），未命中时再做一次保守的模糊兜底。

var (
	recognizedPrefixRe  = regexp.MustCompile(`^\s*(?:\d+\s*[.、)）]|[-*•])\s*`)
	recognizedBracketRe = regexp.MustCompile(`[（(]([^（）()]+)[）)]`)
)

var recognizedPlaceholderWords = map[string]bool{
	"无": true, "没有": true, "暂无": true, "未知": true, "无法识别": true, "无法判断": true,
	"看不出来": true, "没有识别到": true, "无物品": true, "无物品或装备": true,
	"none": true, "n/a": true, "na": true, "null": true,
}

var recognizedGenericWords = map[string]bool{
	"物品": true, "装备": true, "武器": true, "饰品": true, "药水": true, "材料": true,
	"道具": true, "工具": true, "防具": true, "时装": true, "家具": true, "方块": true,
	"武器饰品": true, "装备物品": true, "装备或物品": true, "物品或装备": true, "装备和物品": true,
	"多种物品": true, "若干物品": true,
}

// recognizedLine 从视觉模型描述里找出「识别到的物品：…」这一行的冒号后内容。
func recognizedLine(desc string) string {
	for _, line := range strings.Split(desc, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		idx := strings.Index(s, "识别到")
		if idx < 0 {
			continue
		}
		tail := s[idx:]
		if !strings.Contains(tail, "物品") && !strings.Contains(tail, "装备") {
			continue
		}
		ci := strings.IndexAny(tail, "：:")
		if ci < 0 {
			continue
		}
		rest := strings.TrimLeft(tail[ci:], "：:")
		return strings.TrimSpace(rest)
	}
	return ""
}

// parseRecognizedItems 解析识图结果里的物品名称列表：
// 支持顿号/逗号/分号分隔、序号前缀、书名号引号、括号里的中英文对照、中文名之间用空格分隔。
func parseRecognizedItems(desc string) []string {
	raw := strings.TrimSpace(recognizedLine(desc))
	if raw == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "**", "")
	raw = strings.ReplaceAll(raw, "`", "")
	raw = strings.TrimRight(raw, "。.！!；;")
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case '、', '，', ',', '；', ';', '/', '|':
			return true
		}
		return false
	})

	var out []string
	seen := make(map[string]bool)
	const maxNames = 12
	add := func(s string) {
		if len(out) >= maxNames {
			return
		}
		s = strings.TrimSpace(s)
		s = recognizedPrefixRe.ReplaceAllString(s, "")
		s = strings.Trim(s, "「」『』《》“”\"'`*#。. ")
		s = strings.TrimSpace(s)
		if strings.HasSuffix(s, "等") && utf8.RuneCountInString(s) > 2 {
			s = strings.TrimSuffix(s, "等")
		}
		if s == "" {
			return
		}
		low := strings.ToLower(s)
		if recognizedPlaceholderWords[low] || recognizedGenericWords[low] {
			return
		}
		n := utf8.RuneCountInString(s)
		if n < 2 || n > 40 {
			return
		}
		if seen[low] {
			return
		}
		seen[low] = true
		out = append(out, s)
	}

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// 主名去掉括号附注；括号里的英文名/中文别名也作为候选
		main := strings.TrimSpace(recognizedBracketRe.ReplaceAllString(part, ""))
		var brackets []string
		for _, m := range recognizedBracketRe.FindAllStringSubmatch(part, -1) {
			if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				brackets = append(brackets, strings.TrimSpace(m[1]))
			}
		}
		if main != "" {
			// 中文物品名之间用空格分隔（不含英文字母时）逐个拆开；英文名里的空格保留
			if !containsASCIILetter(main) && strings.ContainsAny(main, " \t") {
				for _, f := range strings.Fields(main) {
					add(f)
				}
			} else {
				add(main)
			}
		}
		for _, b := range brackets {
			b = recognizedBracketRe.ReplaceAllString(b, "")
			add(b)
		}
	}
	return out
}

func containsASCIILetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// matchRecognizedItems 按当前游玩版本把识别到的名称匹配成资料库物品（最多 8 个）。
func (a *AssistantService) matchRecognizedItems(ctx context.Context, names []string) []kb.Item {
	mode := a.GetPlayMode()
	var out []kb.Item
	seen := make(map[int]bool)
	for _, name := range names {
		if len(out) >= 8 {
			break
		}
		it, ok := a.matchOneRecognizedItem(ctx, name, mode)
		if !ok || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	return out
}

// matchOneRecognizedItem 先按中英文精确名查；没命中再用模糊搜索兜底，
// 模糊兜底只接受名称互相包含、且长度最接近的一个候选，避免把通用词误认成某个物品。
func (a *AssistantService) matchOneRecognizedItem(ctx context.Context, name, mode string) (kb.Item, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return kb.Item{}, false
	}
	items, err := a.repo.FindItemsByExactName(ctx, name)
	if err == nil {
		for _, it := range items {
			if sourceMatchesPlayMode(it.Source, mode) {
				return it, true
			}
		}
	}
	keyword := strings.NewReplacer("%", "", "_", "").Replace(name)
	if keyword == "" {
		return kb.Item{}, false
	}
	items, err = a.repo.SearchItems(ctx, keyword)
	if err != nil {
		return kb.Item{}, false
	}
	nameRunes := utf8.RuneCountInString(name)
	bestScore := 1 << 30
	var best kb.Item
	found := false
	for _, it := range items {
		if !sourceMatchesPlayMode(it.Source, mode) {
			continue
		}
		if !recognizedNameRelated(name, it.Name) && !recognizedNameRelated(name, it.NameZH) {
			continue
		}
		cand := it.NameZH
		if cand == "" {
			cand = it.Name
		}
		score := utf8.RuneCountInString(cand) - nameRunes
		if score < 0 {
			score = -score
		}
		if score < bestScore {
			bestScore = score
			best = it
			found = true
		}
	}
	return best, found
}

// recognizedNameRelated 两个名称是否互为包含（忽略大小写，短的一方至少 2 个字）。
func recognizedNameRelated(a, b string) bool {
	a = strings.TrimSpace(strings.ToLower(a))
	b = strings.TrimSpace(strings.ToLower(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	short, long := a, b
	if utf8.RuneCountInString(short) > utf8.RuneCountInString(long) {
		short, long = long, short
	}
	if utf8.RuneCountInString(short) < 2 {
		return false
	}
	return strings.Contains(long, short)
}
