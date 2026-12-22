package main

import (
	"context"
	"sort"
	"strings"

	"Terraria_helper/internal/kb"
	"Terraria_helper/scripts/cnlocalize"
)

// 物品图鉴墙：按当前游玩版本列出带图片的物品，支持关键词、类型、阶段筛选与分页。
// 全量物品数据一次性从库里读出后在内存里缓存（两个版本各一份），筛选分页不重复查库。

const (
	galleryDefaultLimit = 60
	galleryMaxLimit     = 120
	galleryEmptyType    = "其他"
	galleryEmptyStage   = "未标注"
)

// GalleryItem 图鉴墙里的一个物品卡片。
type GalleryItem struct {
	ID       int
	NameZH   string
	Name     string
	ImageURL string
	Type     string // 已中文化的类型（没有类型时为「其他」）
	Stage    string // 已中文化的阶段（没有阶段时为「未标注」）
	Source   string // 原版 / 灾厄
}

// GalleryFacet 图鉴筛选项：类型/阶段名称及该分类下的物品数。
type GalleryFacet struct {
	Value string
	Count int
}

// GalleryPage 图鉴接口返回的一页物品与筛选项。
type GalleryPage struct {
	Items     []GalleryItem
	Total     int
	Offset    int
	Limit     int
	Kinds     []GalleryFacet
	Stages    []GalleryFacet
	Mode      string
	ModeLabel string
}

// GetItemGallery 查询物品图鉴（Wails 绑定，前端图鉴面板调用）。
// keyword 按中英文名模糊匹配（空格分隔的多个词需全部命中）；kind/stage 为筛选值，空串不过滤。
func (a *AssistantService) GetItemGallery(keyword, kind, stage string, offset, limit int) (GalleryPage, error) {
	mode := a.GetPlayMode()
	all, err := a.galleryItems(mode)
	if err != nil {
		return GalleryPage{}, err
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = galleryDefaultLimit
	}
	if limit > galleryMaxLimit {
		limit = galleryMaxLimit
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(keyword)))
	kind = strings.TrimSpace(kind)
	stage = strings.TrimSpace(stage)

	filtered := make([]GalleryItem, 0, len(all))
	for _, it := range all {
		if kind != "" && it.Type != kind {
			continue
		}
		if stage != "" && it.Stage != stage {
			continue
		}
		if !galleryMatchesKeyword(it, terms) {
			continue
		}
		filtered = append(filtered, it)
	}

	page := GalleryPage{
		Items:     []GalleryItem{},
		Total:     len(filtered),
		Offset:    offset,
		Limit:     limit,
		Kinds:     galleryFacets(all, func(it GalleryItem) string { return it.Type }),
		Stages:    galleryFacets(all, func(it GalleryItem) string { return it.Stage }),
		Mode:      mode,
		ModeLabel: playModeLabel(mode),
	}
	if offset < len(filtered) {
		end := offset + limit
		if end > len(filtered) {
			end = len(filtered)
		}
		page.Items = append(page.Items, filtered[offset:end]...)
	}
	return page, nil
}

// galleryItems 取某游玩版本的图鉴物品（带内存缓存，首次读取时构建）。
func (a *AssistantService) galleryItems(mode string) ([]GalleryItem, error) {
	mode = normalizePlayMode(mode)
	a.galleryMu.Lock()
	if items, ok := a.galleryCache[mode]; ok {
		a.galleryMu.Unlock()
		return items, nil
	}
	a.galleryMu.Unlock()

	// 多选共存：对每个启用版本分别查询再合并（repo 的 ListItemsForGallery 只接受单一 source）
	var raw []kb.Item
	for _, src := range strings.Split(mode, ",") {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		part, err := a.repo.ListItemsForGallery(context.Background(), src)
		if err != nil {
			return nil, err
		}
		raw = append(raw, part...)
	}
	items := make([]GalleryItem, 0, len(raw))
	seen := make(map[int]bool, len(raw))
	for _, it := range raw {
		if it.ID <= 0 || it.ImageURL == "" || !sourceMatchesPlayMode(it.Source, mode) || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		typeName := ""
		if strings.TrimSpace(it.Type) != "" {
			typeName = cnlocalize.LocalizeItemType(it.Type)
		} else if strings.TrimSpace(it.DamageType) != "" {
			typeName = cnlocalize.LocalizeDamageType(it.DamageType)
		}
		typeName = strings.TrimSpace(typeName)
		if typeName == "" {
			typeName = galleryEmptyType
		}
		stageName := strings.TrimSpace(cnlocalize.LocalizeStage(it.Stage))
		if stageName == "" {
			stageName = galleryEmptyStage
		}
		nameZH := it.NameZH
		if nameZH == "" {
			nameZH = it.Name
		}
		srcLabel := playModeLabel(it.Source) // 单条物品显示自己的来源，不是整个组合
		items = append(items, GalleryItem{
			ID:       it.ID,
			NameZH:   nameZH,
			Name:     it.Name,
			ImageURL: it.ImageURL,
			Type:     typeName,
			Stage:    stageName,
			Source:   srcLabel,
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ID < items[j].ID })

	a.galleryMu.Lock()
	if existing, ok := a.galleryCache[mode]; ok {
		a.galleryMu.Unlock()
		return existing, nil
	}
	a.galleryCache[mode] = items
	a.galleryMu.Unlock()
	return items, nil
}

func galleryMatchesKeyword(it GalleryItem, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	zh := strings.ToLower(it.NameZH)
	en := strings.ToLower(it.Name)
	for _, t := range terms {
		if !strings.Contains(zh, t) && !strings.Contains(en, t) {
			return false
		}
	}
	return true
}

func galleryFacets(all []GalleryItem, pick func(GalleryItem) string) []GalleryFacet {
	counts := make(map[string]int)
	for _, it := range all {
		v := pick(it)
		if v == "" {
			continue
		}
		counts[v]++
	}
	out := make([]GalleryFacet, 0, len(counts))
	for v, c := range counts {
		out = append(out, GalleryFacet{Value: v, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}
