package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"sync"

	"Terraria_helper/internal/kb"
)

// 识图候选确认闭环：
// 旧流程是「视觉模型猜名 → 查库 → 直接回答」，猜错时无法纠正。
// 新流程拆成两段：
//  1) RecognizeCandidates 只返回候选（三通道：文字转录 / 样图比对 / 视觉猜名），不生成回答；
//  2) 玩家在候选卡片里点选确认后，AskWithConfirmedItem 以确定的物品为准查库回答。
//
// 三通道按可信度排序：文字转录（读 tooltip 官方名）> 样图比对（感知哈希）> 视觉猜名。
// 样图比对只在相似度足够高时采纳，避免整张截图误命中。

// RecognitionCandidate 单个候选物品：给前端渲染带样图的确认卡片
type RecognitionCandidate struct {
	ID         int
	NameZH     string
	Name       string
	ImageURL   string
	Stage      string
	SourceURL  string
	Method     string // 来源通道：文字 / 样图 / 视觉
	Confidence int    // 0-100，仅用于展示排序
	Reason     string // 命中理由，例如「图中文字：狂星之怒」
}

// RecognitionDTO 识图候选结果
type RecognitionDTO struct {
	Candidates  []RecognitionCandidate // 候选列表（已去重排序）
	Desc        string                 // 视觉模型对图片的原始描述，供无候选时兜底
	Hint        string                 // 给玩家看的提示
	NeedConfirm bool                   // 是否弹确认卡片
}

// ===== 通道一：文字转录（视觉模型充当 OCR，逐字读 tooltip） =====

const transcribePrompt = "请逐字转录这张图片里出现的所有文字，尤其是物品的悬浮提示(tooltip)第一行物品名。" +
	"只输出图中真实存在的文字，一行一条，不要识别物品、不要翻译、不要补充解释、不要猜测。" +
	"没有文字就只输出「无」。"

// extractTranscribedNames 从转录文本里抽出可能是物品名的片段。
func extractTranscribedNames(text string) []string {
	text = strings.ReplaceAll(text, "**", "")
	text = strings.ReplaceAll(text, "`", "")
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// 一行里可能有多个名字，用常见分隔符再切一次
		parts := strings.FieldsFunc(line, func(r rune) bool {
			switch r {
			case '、', '，', ',', '；', ';', '|', '/', '\t':
				return true
			}
			return false
		})
		for _, p := range parts {
			p = strings.TrimSpace(p)
			p = strings.Trim(p, "「」『』《》“”\"'。.！!：: 　")
			// 去掉序号前缀和「物品名：说明」里的说明部分
			p = recognizedPrefixRe.ReplaceAllString(p, "")
			if ci := strings.IndexAny(p, "：:"); ci > 0 {
				p = strings.TrimSpace(p[:ci])
			}
			if p == "" || recognizedPlaceholderWords[strings.ToLower(p)] || recognizedGenericWords[strings.ToLower(p)] {
				continue
			}
			// 纯数字、纯英文标点、过长句子都不要
			if _, err := strconv.Atoi(p); err == nil {
				continue
			}
			n := len([]rune(p))
			if n < 2 || n > 20 {
				continue
			}
			// 纯 ASCII 短串（ende/the/and 等）多半是 OCR 噪声，官方物品名极少这么短
			if n <= 4 && containsASCIILetter(p) && !containsCJK(p) {
				continue
			}
			low := strings.ToLower(p)
			if seen[low] {
				continue
			}
			seen[low] = true
			out = append(out, p)
		}
	}
	return out
}

// transcribeCandidates 用视觉模型逐字转录图中文字，再按中英文名精确匹配资料库。
func (a *AssistantService) transcribeCandidates(ctx context.Context, imageBase64, mimeType string) ([]RecognitionCandidate, string, error) {
	if a.visionClient == nil {
		return nil, "", fmt.Errorf("视觉模型未配置")
	}
	text, err := a.visionClient.VisionChat(ctx, imageBase64, mimeType, transcribePrompt)
	if err != nil {
		return nil, "", err
	}
	names := extractTranscribedNames(text)
	mode := a.GetPlayMode()
	var out []RecognitionCandidate
	seen := map[int]bool{}
	for _, name := range names {
		items, err := a.repo.FindItemsByExactName(ctx, name)
		if err != nil {
			continue
		}
		for _, it := range items {
			if !sourceMatchesPlayMode(it.Source, mode) || it.ImageURL == "" || seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			out = append(out, candidateOf(it, "文字", 96, "图中文字："+name))
			break // 同名的原版/灾厄副本只取第一条，避免刷屏
		}
	}
	return out, text, nil
}

// ===== 通道二：样图比对（感知哈希，本地零成本） =====

type spriteHash struct {
	itemID int
	hash   uint64
}

var (
	spriteHashOnce sync.Once
	spriteHashes   []spriteHash
	spriteHashErr  error
)

// loadSpriteHashes 懒加载全部物品样图的 dHash。只解码一次，之后常驻内存。
func loadSpriteHashes(repo kb.Repository, assets fs.FS) ([]spriteHash, error) {
	spriteHashOnce.Do(func() {
		ctx := context.Background()
		var items []kb.Item
		for _, src := range []string{"vanilla", "calamity"} {
			got, err := repo.ListItemsForGallery(ctx, src)
			if err != nil {
				continue
			}
			items = append(items, got...)
		}
		for _, it := range items {
			if it.ImageURL == "" {
				continue
			}
			path := "frontend/dist" + it.ImageURL
			f, err := assets.Open(path)
			if err != nil {
				continue
			}
			img, _, err := image.Decode(f)
			f.Close()
			if err != nil {
				continue
			}
			spriteHashes = append(spriteHashes, spriteHash{itemID: it.ID, hash: dHash(img)})
		}
		if len(spriteHashes) == 0 {
			spriteHashErr = fmt.Errorf("样图库为空")
		}
	})
	return spriteHashes, spriteHashErr
}

// dHash 差分哈希：缩略到 9x8，比较相邻像素亮度，得到 64 位指纹。
// 对缩放、轻微压缩不敏感，适合比对像素样图。
func dHash(img image.Image) uint64 {
	const w, h = 9, 8
	b := img.Bounds()
	var lum [w * h]uint8
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sx := b.Min.X + (x*b.Dx())/w
			sy := b.Min.Y + (y*b.Dy())/h
			r, g, bl, _ := img.At(sx, sy).RGBA()
			lum[y*w+x] = uint8((r*299 + g*587 + bl*114) / 1000 >> 8)
		}
	}
	var out uint64
	for y := 0; y < h; y++ {
		for x := 0; x < w-1; x++ {
			out <<= 1
			if lum[y*w+x] > lum[y*w+x+1] {
				out |= 1
			}
		}
	}
	return out
}

func hamming(a, b uint64) int {
	x := a ^ b
	n := 0
	for x != 0 {
		n += int(x & 1)
		x >>= 1
	}
	return n
}

// imageHashCandidates 对用户图算哈希，与样图库比对。只有足够相似（距离 <= 10）才采纳，
// 避免整张游戏截图被误判成某个物品。
func (a *AssistantService) imageHashCandidates(ctx context.Context, imageBase64, mimeType string) ([]RecognitionCandidate, error) {
	img, err := decodeBase64Image(imageBase64)
	if err != nil {
		return nil, err
	}
	hashes, err := loadSpriteHashes(a.repo, assets)
	if err != nil {
		return nil, err
	}
	target := dHash(img)
	type hit struct {
		id   int
		dist int
	}
	var hits []hit
	for _, sh := range hashes {
		d := hamming(target, sh.hash)
		if d <= 10 {
			hits = append(hits, hit{sh.itemID, d})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].dist < hits[j].dist })
	mode := a.GetPlayMode()
	var out []RecognitionCandidate
	seen := map[int]bool{}
	for _, h := range hits {
		if len(out) >= 5 {
			break
		}
		it, err := a.repo.FindItemByID(ctx, h.id)
		if err != nil || it == nil || !sourceMatchesPlayMode(it.Source, mode) || it.ImageURL == "" || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		conf := 100 - h.dist*3
		if conf < 40 {
			conf = 40
		}
		out = append(out, candidateOf(*it, "样图", conf, fmt.Sprintf("样图相似度 %d%%", conf)))
	}
	return out, nil
}

// ===== 通道三：视觉猜名（沿用原有解析与库匹配） =====

const describePrompt = "请分三段用中文描述这张泰拉瑞亚游戏截图。第一段以「图片内容：」开头客观描述；" +
	"第二段以「玩家意图：」开头推断玩家想问什么；第三段以「识别到的物品：」开头，" +
	"列出图中能辨认的泰拉瑞亚物品官方中文名（拿不准写英文原名，多个用顿号分隔，只写名称，没有就写「无」）。"

func (a *AssistantService) visionCandidates(ctx context.Context, question, imageBase64, mimeType string) ([]RecognitionCandidate, string, error) {
	if a.visionClient == nil {
		return nil, "", fmt.Errorf("视觉模型未配置")
	}
	prompt := describePrompt
	if strings.TrimSpace(question) != "" {
		prompt += "\n玩家附带的文字问题是：" + question
	}
	desc, err := a.visionClient.VisionChat(ctx, imageBase64, mimeType, prompt)
	if err != nil {
		return nil, "", err
	}
	items := a.matchRecognizedItems(ctx, parseRecognizedItems(desc))
	var out []RecognitionCandidate
	for _, it := range items {
		if it.ImageURL == "" {
			continue
		}
		out = append(out, candidateOf(it, "视觉", 70, "视觉模型猜测"))
	}
	return out, desc, nil
}

// ===== 合并与入口 =====

func candidateOf(it kb.Item, method string, conf int, reason string) RecognitionCandidate {
	return RecognitionCandidate{
		ID: it.ID, NameZH: it.NameZH, Name: it.Name, ImageURL: it.ImageURL,
		Stage: it.Stage, SourceURL: it.SourceURL, Method: method,
		Confidence: conf, Reason: reason,
	}
}

func containsCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// decodeBase64Image 兼容带 data: 前缀与纯 base64 两种输入。
func decodeBase64Image(imageBase64 string) (image.Image, error) {
	s := imageBase64
	if i := strings.Index(s, ","); i >= 0 && strings.HasPrefix(s, "data:") {
		s = s[i+1:]
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, err
}

// RecognizeCandidates 识图候选入口：只识别不回答，返回候选让玩家确认。
func (a *AssistantService) RecognizeCandidates(question, imageBase64, mimeType string) (RecognitionDTO, error) {
	if a.visionClient == nil {
		return RecognitionDTO{Hint: "识图功能未配置：请先设置视觉模型环境变量。"}, nil
	}
	if strings.TrimSpace(imageBase64) == "" {
		return RecognitionDTO{Hint: "没有收到图片，请重新上传。"}, nil
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "image/png"
	}
	ctx := context.Background()
	a.emitStatus("", "正在识别图片内容")

	// 通道一：文字转录（最高可信）
	textCandidates, _, textErr := a.transcribeCandidates(ctx, imageBase64, mimeType)
	// 通道二：样图比对（本地，失败不影响其它通道）
	imageCandidates, _ := a.imageHashCandidates(ctx, imageBase64, mimeType)
	// 通道三：视觉猜名（兜底，同时拿到描述）
	visionCandidates, desc, visionErr := a.visionCandidates(ctx, question, imageBase64, mimeType)

	if textErr != nil && visionErr != nil {
		return RecognitionDTO{Desc: desc, Hint: "图片识别失败，原始错误：" + visionErr.Error() +
			"\n\n常见原因：视觉模型 key / 地址 / 模型名不匹配，或平台过载。可点右上角设置里的「测试识图」诊断。"}, nil
	}

	// 合并去重：按可信度排序，同名只留一个（文字 > 样图 > 视觉）
	all := append(append([]RecognitionCandidate{}, textCandidates...), imageCandidates...)
	all = append(all, visionCandidates...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Confidence > all[j].Confidence })
	var merged []RecognitionCandidate
	seenID, seenName := map[int]bool{}, map[string]bool{}
	for _, c := range all {
		if seenID[c.ID] {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(c.NameZH))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(c.Name))
		}
		if key != "" && seenName[key] {
			continue
		}
		seenID[c.ID], seenName[key] = true, true
		merged = append(merged, c)
		if len(merged) >= 8 {
			break
		}
	}

	if len(merged) == 0 {
		return RecognitionDTO{
			Desc: desc, NeedConfirm: false,
			Hint: "没能在图里可靠地认出物品。你可以直接问我想了解什么，或框选物品图标后重试（框选后样图比对更准）。",
		}, nil
	}
	return RecognitionDTO{
		Candidates: merged, Desc: desc, NeedConfirm: true,
		Hint: "请点选图里的物品确认，我再基于确认的结果查资料回答。认错了可以点「都不是」。",
	}, nil
}

// AskWithConfirmedItem 玩家确认候选物品后回答：以确定的 itemID 为准，不再让文本模型猜。
// itemID <= 0 表示玩家点「都不是」，此时退化成只用图片描述回答。
// requestID 必须与 Ask 一样是可变参数：Wails 前端绑定会把可选参数作为数组传入。
func (a *AssistantService) AskWithConfirmedItem(itemID int, question, imageDesc string, requestID ...string) (AnswerDTO, error) {
	ctx := context.Background()
	var confirmed []kb.Item
	if itemID > 0 {
		if it, err := a.repo.FindItemByID(ctx, itemID); err == nil && it != nil {
			confirmed = []kb.Item{*it}
		}
	}

	enhanced := "[用户上传了一张图片，视觉模型描述如下]\n" + imageDesc
	if len(confirmed) > 0 {
		it := confirmed[0]
		name := it.NameZH
		if name == "" {
			name = it.Name
		}
		enhanced += "\n\n【重要】玩家已确认图中物品是「" + name + "」，请把它当作确定的事实，围绕它回答，不要质疑或改成别的物品。"
	} else {
		enhanced += "\n\n[玩家表示候选都不是图中物品，请根据图片描述和以下问题回答，不要硬套候选物品]"
	}
	if strings.TrimSpace(question) != "" {
		enhanced += "\n\n玩家的问题是：" + question
	} else {
		enhanced += "\n\n请根据图片内容提供有用的帮助。"
	}

	memQ := question
	if strings.TrimSpace(memQ) == "" {
		memQ = "[图片提问] 已确认物品"
	}
	ans, err := a.ask(enhanced, memQ, firstID(requestID))
	if err != nil {
		return ans, err
	}
	a.attachRecognizedItems(&ans, confirmed)
	return ans, nil
}
