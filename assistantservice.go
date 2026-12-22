package main

import (
	"Terraria_helper/internal/droprate"
	"Terraria_helper/internal/kb"
	"Terraria_helper/internal/llm"
	"Terraria_helper/scripts/cnlocalize"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ItemCard 物品卡片：前端展示用的精简信息
type ItemCard struct {
	ID        int
	NameZH    string
	Name      string
	Stage     string
	ImageURL  string //物品图片地址
	SourceURL string
}

// BossCard Boss 样图卡片：前端在回答底部按行展示官方精灵图（比物品内联图大）
type BossCard struct {
	ID        int
	NameZH    string
	Name      string
	ImageURL  string
	SourceURL string
}

// AnswerDTO 一次回答的返回，字段首字母大写，Wails 才能生成 TS 绑定。
type AnswerDTO struct {
	Text       string     //文字回答
	Items      []ItemCard //相关物品卡片
	Bosses     []BossCard //相关 Boss 样图（只收 type 含 boss 且有图的 NPC）
	Recognized []ItemCard //识图时识别并核对到资料库的物品（前端单独展示样图区）
	Sources    []string   //来源链接
}

// ===== 悬浮信息框 DTO：前端 hover 物品小图时调 GetItemDetail 拿这些 =====
// 字段首字母大写，Wails 才会生成 TS 绑定。

// DetailIngredient 合成关系里的一个物品（材料或产物），供框内嵌套显示名称
type DetailIngredient struct {
	ID       int
	NameZH   string
	ImageURL string
	Count    int
}

// DetailRecipe 一条合成配方：由哪些材料、在什么工作站、产出几个
type DetailRecipe struct {
	Station     string
	ResultCount int
	Ingredients []DetailIngredient
}

// ItemDetail 单个物品的完整详情，供悬浮框展示
type ItemDetail struct {
	ID          int
	NameZH      string
	Name        string
	Type        string //原版 type / 灾厄 damage_type，取其一非空的
	Stage       string
	Description string //游戏内 tooltip 简介
	ImageURL    string
	Damage      int
	Defense     int
	Rare        int
	Sell        int64
	Crit        int
	Knockback   int
	UseTime     int
	MadeFrom    []DetailRecipe     //该物品由什么合成（产物=本物品的配方，已按游玩版本过滤，不含微光嬗变）
	UsedIn      []DetailIngredient //该物品能合成什么（作为材料的配方的产物，已按游玩版本过滤）
	HasSources  bool               //当前游玩版本下是否存在合成/微光嬗变/掉落任一获取途径（决定悬浮框是否显示「获取途径 →」）
}

// defaultHistoryRounds 默认对话记忆轮数（一轮=用户问题+助手回答=2条消息）
// 轮数越多 token 越贵，10 轮足够支撑多轮追问；用户可在设置面板里调整。
const defaultHistoryRounds = 10

// maxHistoryRoundsLimit 设置面板允许的最大记忆轮数（防止历史无限膨胀、token 爆炸）
const maxHistoryRoundsLimit = 50

// maxToolRounds agent loop 最多查询轮数。复杂问题（多NPC+多物品）链路长，
// 4 轮不够；到上限不再丢弃已查数据，而是强制收尾作答（见 Ask 末尾）。
const maxToolRounds = 8

// 回答语言：目前只支持简体中文（zh，默认）与英文（en），由设置面板切换。
const (
	answerLangZH = "zh"
	answerLangEN = "en"
)

// 游玩版本：可多选共存（vanilla 原版 / calamity 灾厄 / fargo 法狗），由设置面板切换并同步给后端。
// 严格按来源过滤：只展示 source 属于「已启用版本集合」的数据，互不混用未启用的版本。
// 后端用逗号分隔串承载组合（如 "vanilla,calamity,fargo"），单个值（如 "calamity"）照常兼容。
// 默认按灾厄（本助手主力场景），玩家可在设置里调整。
const (
	playModeVanilla  = "vanilla"
	playModeCalamity = "calamity"
	playModeFargo    = "fargo"
)

const defaultPlayMode = playModeCalamity

// normalizePlayModeToken 把单个写法归一成 vanilla/calamity/fargo，无法识别返回空串。
func normalizePlayModeToken(token string) string {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case playModeVanilla, "原版":
		return playModeVanilla
	case playModeCalamity, "灾厄":
		return playModeCalamity
	case playModeFargo, "法狗", "fargo's", "fargos", "法狗s":
		return playModeFargo
	}
	return ""
}

// normalizePlayMode 把逗号分隔的组合串归一化（去重、丢非法值、保持顺序）。
// 全部非法时回落默认（灾厄）。例："原版,法狗" → "vanilla,fargo"。
func normalizePlayMode(mode string) string {
	parts := strings.Split(mode, ",")
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		tok := normalizePlayModeToken(p)
		if tok != "" && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	if len(out) == 0 {
		return defaultPlayMode
	}
	return strings.Join(out, ",")
}

// enabledPlayModes 返回当前启用的版本集合（已归一化）。
func enabledPlayModes(mode string) map[string]bool {
	m := map[string]bool{}
	for _, p := range strings.Split(normalizePlayMode(mode), ",") {
		if p != "" {
			m[p] = true
		}
	}
	return m
}

// playModeLabel 返回游玩版本的中文名（用于工具输出、提示词与合成树标签）。
// 组合串返回拼接标签，如 "原版+灾厄+法狗"。
func playModeLabel(mode string) string {
	labels := map[string]string{
		playModeVanilla: "原版", playModeCalamity: "灾厄", playModeFargo: "法狗",
	}
	enabled := enabledPlayModes(mode)
	var parts []string
	for _, key := range []string{playModeVanilla, playModeCalamity, playModeFargo} {
		if enabled[key] {
			parts = append(parts, labels[key])
		}
	}
	if len(parts) == 0 {
		return labels[defaultPlayMode]
	}
	return strings.Join(parts, "+")
}

func playModeLabelEN(mode string) string {
	labels := map[string]string{
		playModeVanilla: "Vanilla", playModeCalamity: "Calamity", playModeFargo: "Fargo",
	}
	enabled := enabledPlayModes(mode)
	var parts []string
	for _, key := range []string{playModeVanilla, playModeCalamity, playModeFargo} {
		if enabled[key] {
			parts = append(parts, labels[key])
		}
	}
	if len(parts) == 0 {
		return labels[defaultPlayMode]
	}
	return strings.Join(parts, "+")
}

// sourceMatchesPlayMode 判断一条数据（items/npcs/recipes/drops 的 source）是否属于当前游玩版本。
// 多选共存：source 属于任一启用版本即返回 true。
func sourceMatchesPlayMode(source, mode string) bool {
	return enabledPlayModes(mode)[strings.ToLower(strings.TrimSpace(source))]
}

// docMatchesPlayMode 攻略文档过滤：按启用版本集合放行对应专题资料，通用文档（mod/vanilla 攻略）始终保留。
func docMatchesPlayMode(docSource, mode string) bool {
	s := strings.ToLower(strings.TrimSpace(docSource))
	// 非 mod 专属来源（vanilla 攻略、mod 通用知识）始终保留
	if !strings.HasPrefix(s, "calamity") && s != playModeFargo && !strings.HasPrefix(s, "fargo") {
		return true
	}
	enabled := enabledPlayModes(mode)
	// 灾厄专题：仅在启用灾厄时保留
	if strings.HasPrefix(s, "calamity") {
		return enabled[playModeCalamity]
	}
	// Fargo 专题（fargo / fargo_eternity）：仅在启用法狗时保留
	if s == playModeFargo || strings.HasPrefix(s, "fargo") {
		return enabled[playModeFargo]
	}
	return true
}

// playVersionEmptyMsg 工具按当前游玩版本过滤后没有结果时的提示（按回答语言输出）。
func (a *AssistantService) playVersionEmptyMsg(whatZH, whatEN string) string {
	mode := a.GetPlayMode()
	if a.GetAnswerLanguage() == answerLangEN {
		return fmt.Sprintf("Current play version is %s: no %s found for this version (switch Play Version in Settings to check the other version).",
			playModeLabelEN(mode), whatEN)
	}
	return fmt.Sprintf("当前游玩版本为「%s」，没有找到%s（如需查询另一版本，请在设置里切换游玩版本）。",
		playModeLabel(mode), whatZH)
}

// AssistantService 把数据层能力包裹成前端能调的办法
type AssistantService struct {
	repo         kb.Repository
	llmClient    *llm.Client
	visionClient *llm.Client // 视觉模型客户端（识图用），nil=未配置，识图功能不可用

	mu               sync.Mutex               // 保护 history、maxHistoryRounds、answerLanguage、playMode、playDifficulty 的并发读写
	history          []llm.Message            // 对话记忆：只存干净的 user 问题 + assistant 回答对
	maxHistoryRounds int                      // 记忆保留轮数（0=不记忆），默认 defaultHistoryRounds
	answerLanguage   string                   // 回答语言：zh（默认）或 en，由前端设置面板切换
	playMode         string                   // 游玩版本：vanilla（原版）或 calamity（灾厄，默认），由设置面板切换
	playDifficulty   string                   // 游玩难度：normal（普通，默认）/ expert（专家）/ master（大师）
	profileMu        sync.Mutex               // 保护冒险存档读取/保存（player_profile 单行 JSON）
	galleryMu        sync.Mutex               // 保护物品图鉴内存缓存
	galleryCache     map[string][]GalleryItem // 图鉴缓存：key=游玩版本（vanilla/calamity）

	emit    func(name string, data any) // 流式事件推送回调，由 main.go 注入 Wails 的 Event.Emit；nil=不推送
	updater *updateController           // 数据更新检查与下载（发布版由 main.go 注入；开发/单测可为 nil）
}

// streamChunkEvent 是 answer:chunk 事件携带的数据，id 用于前端过滤，避免并发串台。
type streamChunkEvent struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// setEmitter 注入事件推送回调（main.go 调用，把 Wails 的 Event.Emit 接进来）。
// 小写开头：只给 Go 内部用，不让 Wails 生成绑定（func 类型无法绑定）。
// 不在构造函数里接，是为了让服务层不依赖具体的 Wails app 实例，便于单测。
func (a *AssistantService) setEmitter(fn func(name string, data any)) {
	a.emit = fn
}

// emitChunk 推送一小段流式文字；未注入 emitter 时静默（兼容单测与无 Wails 环境）。
func (a *AssistantService) emitChunk(id, text string) {
	if a.emit != nil && text != "" {
		a.emit("answer:chunk", streamChunkEvent{ID: id, Text: text})
	}
}

// emitStatus 推送查库/整理进度的一行文字（answer:status 事件，载荷与流式文字同构）。
// 前端把它显示成与加载气泡一致的样式（转圈 + 动态省略号），回答文字开始到达后由流式气泡替换。
func (a *AssistantService) emitStatus(id, text string) {
	if a.emit != nil && id != "" && text != "" {
		a.emit("answer:status", streamChunkEvent{ID: id, Text: text})
	}
}

// toolStatusText 把一次工具调用翻成给玩家看的一行进度文字（带查的关键词，不暴露内部工具名）。
func toolStatusText(name, args string) string {
	var p struct {
		Keyword string `json:"keyword"`
	}
	_ = json.Unmarshal([]byte(args), &p)
	kw := strings.TrimSpace(p.Keyword)
	if kw != "" {
		kw = "「" + kw + "」"
	}
	switch name {
	case "search_items":
		return "正在翻物品图鉴" + kw
	case "recipes_producing":
		return "正在查合成配方"
	case "recipes_using":
		return "正在查这个材料能做什么"
	case "drops_for_item":
		return "正在查掉落来源"
	case "search_npcs":
		return "正在翻怪物图鉴" + kw
	case "drops_from_npc":
		return "正在查怪物掉落表"
	case "search_guides":
		return "正在翻攻略资料" + kw
	case "get_player_profile":
		return "正在查看你的冒险存档"
	case "craft_tree":
		return "正在展开合成树"
	case "item_sources":
		return "正在整理获取途径"
	default:
		return "正在翻资料"
	}
}

// NewAssistantService 由外部注入 repo （依赖注入）。
// vision 是可选的视觉模型客户端（可变参数，兼容只传两个参数的旧调用/单测）。
func NewAssistantService(repo kb.Repository, llm *llm.Client, vision ...*llm.Client) *AssistantService {
	s := &AssistantService{
		repo:             repo,
		llmClient:        llm,
		maxHistoryRounds: defaultHistoryRounds,
		answerLanguage:   answerLangZH,
		playMode:         defaultPlayMode,
		playDifficulty:   droprate.DiffNormal,
		galleryCache:     make(map[string][]GalleryItem),
	}
	if len(vision) > 0 {
		s.visionClient = vision[0]
	}
	return s
}

// Tips 返回全部小tip，供前端加载动画随机取用（wails 自动生成绑定）
func (a *AssistantService) Tips() ([]string, error) {
	return a.repo.AllTips(context.Background())
}

// GetItemDetail 取单个物品的完整详情，供前端 hover 小图时显示悬浮框（wails 自动生成绑定）。
// 合成查询较重，所以只在 hover 时现查，不在每次 Ask 里做；前端会按 ID 缓存结果。
func (a *AssistantService) GetItemDetail(id int) (ItemDetail, error) {
	ctx := context.Background()
	it, err := a.repo.FindItemByID(ctx, id)
	if err != nil || it == nil {
		return ItemDetail{}, err
	}

	// 类型：原版存 type，灾厄存 damage_type，取非空的那个并转成中文展示
	typeName := ""
	if strings.TrimSpace(it.Type) != "" {
		typeName = cnlocalize.LocalizeItemType(it.Type)
	} else if strings.TrimSpace(it.DamageType) != "" {
		typeName = cnlocalize.LocalizeDamageType(it.DamageType)
	}

	d := ItemDetail{
		ID: it.ID, NameZH: it.NameZH, Name: it.Name, Type: typeName,
		Stage: cnlocalize.LocalizeStage(it.Stage), Description: cleanItemDescription(it.Description), ImageURL: it.ImageURL,
		Damage: it.Damage, Defense: it.Defense, Rare: it.Rare, Sell: it.Sell,
		Crit: it.Crit, Knockback: it.Knockback, UseTime: it.UseTime,
	}

	// 该物品由什么合成：产物=本物品的配方，材料列表带名字/图供框内显示。
	// 与合成树/获取途径卡统一口径：严格按当前游玩版本过滤；微光嬗变不在展示框里混排，只在获取途径卡单独展示。
	mode := a.GetPlayMode()
	hasSources := false
	made, err := a.repo.RecipesProducing(ctx, id)
	if err == nil {
		kept := make([]kb.Recipe, 0, len(made))
		for _, rc := range made {
			if !sourceMatchesPlayMode(rc.Source, mode) {
				continue
			}
			hasSources = true
			if isShimmerStation(rc.Station) {
				continue
			}
			kept = append(kept, rc)
		}
		for _, rc := range dedupeCraftRecipes(kept) {
			line := DetailRecipe{Station: cnlocalize.LocalizeStation(rc.Station), ResultCount: rc.ResultCount}
			for _, ing := range rc.Ingredients {
				line.Ingredients = append(line.Ingredients, a.detailIngredient(ctx, ing.ItemID, ing.Count))
			}
			d.MadeFrom = append(d.MadeFrom, line)
		}
	}

	// 该物品能合成什么：以它材料的配方，取产物列表（同样按当前游玩版本过滤）
	used, err := a.repo.RecipesUsing(ctx, id)
	if err == nil {
		seen := make(map[int]bool)
		for _, rc := range used {
			if !sourceMatchesPlayMode(rc.Source, mode) {
				continue
			}
			if seen[rc.ResultItemID] {
				continue
			}
			seen[rc.ResultItemID] = true
			d.UsedIn = append(d.UsedIn, a.detailIngredient(ctx, rc.ResultItemID, rc.ResultCount))
		}
	}

	// 掉落：只要当前版本存在掉落记录，悬浮框就显示「获取途径 →」入口（具体概率条在途径卡里看）
	if drops, err := a.repo.DropsForItem(ctx, id); err == nil {
		for _, dr := range drops {
			if sourceMatchesPlayMode(dr.Source, mode) {
				hasSources = true
				break
			}
		}
	}
	d.HasSources = hasSources
	return d, nil
}

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// cleanItemDescription 把 Wiki/游戏导出的富文本简介洗成纯文字，
// 避免前端把 <span class="gameText"> 这类标签原样显示出来。
func cleanItemDescription(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(s)
}

// detailIngredient 把材料/产物的 ID 转成带名字和图片的 DTO（框内嵌套显示用）
func (a *AssistantService) detailIngredient(ctx context.Context, itemID, count int) DetailIngredient {
	di := DetailIngredient{ID: itemID, Count: count}
	it, err := a.repo.FindItemByID(ctx, itemID)
	if err != nil || it == nil {
		di.NameZH = fmt.Sprintf("物品%d", itemID)
		return di
	}
	di.NameZH = it.NameZH
	if di.NameZH == "" {
		di.NameZH = it.Name
	}
	di.ImageURL = it.ImageURL
	return di
}

// Ask 回答一个问题。方法名首字母大写 -→ Wails 自动生成前端绑定。
// 先查 repo 得到结构化事实，再让 LLM 润色成口语回答。
// requestID 可选：前端传入时，回答文字会通过 answer:chunk 事件边生成边推送。
func (a *AssistantService) Ask(question string, requestID ...string) (AnswerDTO, error) {
	return a.ask(question, question, firstID(requestID))
}

// firstID 取可变参数的第一个 requestID，没传返回空串（此时不推送流式事件）。
func firstID(ids []string) string {
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// visionDescribePrompt 精简版视觉提示词：输出压到三行短句以缩短免费档生成耗时。
// 「识别到的物品：」是样图卡片与候选确认卡的数据源，首领清单例外保留但限定场景。
const visionDescribePrompt = "你是泰拉瑞亚游戏助手，正在看一张游戏截图或物品图片。用简洁中文只输出三行，不要多余解释：" +
	"\n图片内容：一句话概括图中主要物品/界面/数值（不超过 40 字）。" +
	"\n玩家意图：一句话推断玩家想问什么。" +
	"\n识别到的物品：只列图中能辨认出的泰拉瑞亚装备/物品名称（武器、饰品、盔甲、药水、材料、工具都算），" +
	"多个用顿号分隔；优先官方中文名，拿不准写英文原名；只写名称，不写解释或数量；" +
	"没有可辨认物品或只有首领/怪物/界面时写「无」。" +
	"\n例外：仅当这确实是首领清单/进度追踪界面（如首领清单模组、灾厄内置首领日志）时，" +
	"在「图片内容」写明界面类型与各阶段完成度百分比，并在「识别到的物品」行按阶段列出首领名及状态" +
	"（已击败/未击败/无法判断）；普通物品截图忽略本例外，不要长篇转录。"

// AskWithImage 识图入口：先让视觉模型描述图片内容并推断意图，
// 再把描述拼进问题，复用现有 ask 流程（工具查库、记忆、溯源原样不动）。
// question 可为空（用户只发图没打字），此时让模型自己判断意图。
func (a *AssistantService) AskWithImage(question, imageBase64, mimeType string, requestID ...string) (AnswerDTO, error) {
	if a.visionClient == nil {
		return AnswerDTO{Text: "识图功能未配置：请点右上角「设置 → 模型配置」填写视觉 API Key、接口地址与模型名后保存。"}, nil
	}
	if strings.TrimSpace(imageBase64) == "" {
		return AnswerDTO{Text: "没有收到图片，请重新上传。"}, nil
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "image/png"
	}

	ctx := context.Background()
	// 精简版视觉 prompt：输出压到三行短句，缩短免费档生成耗时；
	// 「识别到的物品：」这一行是样图卡片与候选确认卡的数据源，必须保留。
	prompt := visionDescribePrompt
	if strings.TrimSpace(question) != "" {
		prompt += "\n玩家附带的文字问题是：" + question + "。请结合这个问题来推断意图。"
	}

	rid := firstID(requestID)
	a.emitStatus(rid, "正在识别图片内容")
	// 免费平台高峰期排队可能超过 10 秒，定时刷新等待秒数，避免用户以为卡死
	done := make(chan struct{})
	defer close(done)
	go func() {
		start := time.Now()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				select {
				case <-done:
					return
				default:
				}
				a.emitStatus(rid, fmt.Sprintf("正在识别图片内容（已等待 %d 秒，免费平台可能排队）", int(time.Since(start).Seconds())))
			}
		}
	}()
	desc, err := a.visionClient.VisionChat(ctx, imageBase64, mimeType, prompt)
	if err != nil {
		// 识图失败：直接把原始错误显示给用户，不再喂给文本 LLM 吞掉。
		// 之前把 err 拼进 note 交给 DeepSeek，DeepSeek 会消化成笼统的"看不到图片"，
		// 真正的失败原因（401 认证失败 / 1305 过载 / 模型名不对）就被掩盖了。
		return AnswerDTO{Text: "图片识别失败，原始错误：" + err.Error() +
			"\n\n常见原因：① VISION_API_KEY 与 VISION_BASE_URL / VISION_MODEL 不匹配（换了 key 但没换厂商地址）；" +
			"② 环境变量只在启动程序那个终端生效，改完需重启程序；③ 免费档平台过载，稍后重试。" +
			"可点右上角设置里的「测试识图」一键诊断。"}, nil
	}

	// 识别到的物品名与资料库核对：命中的物品会作为样图卡片返回，并提示给文本模型
	recognized := a.matchRecognizedItems(ctx, parseRecognizedItems(desc))

	// 喂给 LLM 的问题 = 图片描述 + 用户原话；存入记忆的仍是用户原话（或简短占位），避免图片描述污染记忆。
	enhanced := "[用户上传了一张图片，视觉模型识别结果如下]\n" + desc
	if len(recognized) > 0 {
		names := make([]string, 0, len(recognized))
		for _, it := range recognized {
			name := it.NameZH
			if name == "" {
				name = it.Name
			}
			names = append(names, name)
		}
		enhanced += "\n\n[资料库核对到的物品] " + strings.Join(names, "、")
	}
	if strings.TrimSpace(question) != "" {
		enhanced += "\n\n玩家的问题是：" + question
	} else {
		enhanced += "\n\n请根据图片内容和推断的意图，给出相应的帮助。"
	}
	memQ := question
	if strings.TrimSpace(memQ) == "" {
		memQ = "[图片提问] " + desc
		if len([]rune(memQ)) > 40 {
			memQ = string([]rune(memQ)[:40]) + "…"
		}
	}
	ans, err := a.ask(enhanced, memQ, rid)
	if err != nil {
		return ans, err
	}
	a.attachRecognizedItems(&ans, recognized)
	return ans, nil
}

// attachRecognizedItems 把识图核对到的物品挂到回答上：
// Recognized 供前端底部样图区；同一批卡片也放到 Items 最前面，
// 这样回答正文提到这些物品名时能像普通提问一样内联小图并挂悬浮详情框。
func (a *AssistantService) attachRecognizedItems(ans *AnswerDTO, items []kb.Item) {
	if ans == nil || len(items) == 0 {
		return
	}
	seen := make(map[int]bool, len(items)+len(ans.Items))
	cards := make([]ItemCard, 0, len(items))
	for _, it := range items {
		if it.ImageURL == "" || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		card := itemCardOf(it)
		cards = append(cards, card)
		a.addSource(ans, card.SourceURL)
	}
	if len(cards) == 0 {
		return
	}
	merged := make([]ItemCard, 0, len(cards)+len(ans.Items))
	merged = append(merged, cards...)
	for _, c := range ans.Items {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		merged = append(merged, c)
	}
	ans.Items = merged
	ans.Recognized = cards
}

// itemCardOf 把库里的物品转成前端卡片结构。
func itemCardOf(it kb.Item) ItemCard {
	return ItemCard{
		ID: it.ID, NameZH: it.NameZH, Name: it.Name,
		Stage: it.Stage, ImageURL: it.ImageURL, SourceURL: it.SourceURL,
	}
}

// TestVision 一键诊断视觉模型配置：用一张极小的测试图真正调用一次，
// 成功返回识别到的内容，失败返回原始错误 + 当前生效的 model/baseURL。
// 用于区分「key 与厂商不匹配」「过载」「模型名错误」等情况。
func (a *AssistantService) TestVision() (string, error) {
	if a.visionClient == nil {
		return "视觉模型未配置：请设置 VISION_API_KEY 后重启程序。", nil
	}
	// 64x64 纯色 PNG，足够让视觉模型走完整链路（1x1 太小可能被判无效图）
	const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAIAAAAlC+aJAAAAeklEQVR4nO3PUQkAIBTAwBfMnGYyliH8OITBAtzm7PV1wwUNaEEDWtCAFjSgBQ1oQQNa0IAWNKAFDWhBA1rQgBY0oAUNaEEDWtCAFjSgBQ1oQQNa0IAWNKAFDWhBA1rQgBY0oAUNaEEDWtCAFjSgBQ1oQQNa0IAWPHYBK++heGgw1U4AAAAASUVORK5CYII="
	desc, err := a.visionClient.VisionChat(context.Background(), tinyPNG, "image/png",
		"这是一张测试图片。请只回答两个字：正常。不要描述图片内容。")
	if err != nil {
		return "测试失败，原始错误：" + err.Error() +
			"\n\n当前生效配置：model=" + a.visionClient.ModelName() +
			"，baseURL=" + a.visionClient.Endpoint() +
			"\n请确认 VISION_API_KEY 属于这个 baseURL 对应的厂商；若刚改过环境变量，需重启程序才生效。", nil
	}
	return "视觉模型连接正常。模型返回：" + desc +
		"\n当前配置：model=" + a.visionClient.ModelName() + "，baseURL=" + a.visionClient.Endpoint(), nil
}

// promptLanguageRule 生成 system prompt 开头的回答语言硬规则（目前支持中文/英文两种）。
func promptLanguageRule(lang string) string {
	if lang == answerLangEN {
		return "【Answer language: English · mandatory】The user selected English in Settings. " +
			"Answer entirely in English regardless of the question's language; do not leave any Chinese characters or Chinese labels " +
			"(use Tip: or Note: instead of 「小知识：」); tool results may contain Chinese names/content — translate them and output English names " +
			"from the tool's English name field; if only a Chinese name exists, keep it with a brief English gloss, never invent a literal translation. " +
			"This rule overrides all other language rules.\n\n"
	}
	return "【回答语言：简体中文 · 必须遵守】用户已在设置里选择中文回答。无论用户用什么语言提问，整段回答只能使用简体中文；" +
		"不得出现任何英文字母、英文单词、缩写或英文原名（包括物品名、首领名、技能名、地名、模组名、难度档名、合成站名），" +
		"不要写成「中文（English）」的形式；工具结果里的英文维基攻略、阶段机制和专名必须先译成中文再用中文表述，" +
		"拿不准的就用意译中文描述，绝不能照抄英文原文；本条优先于其他所有关于语言的规则。\n\n"
}

// promptPlayModeRule 生成 system prompt 开头的游玩版本硬规则：
// 严格按来源分离，工具结果已按该版本过滤，模型不得混用另一版本的数据。
func promptPlayModeRule(mode string) string {
	enabled := enabledPlayModes(mode)
	label := playModeLabel(mode)
	// 列出所有来源名，让模型明确知道哪些版本的数据"在场"
	var sources []string
	if enabled[playModeVanilla] {
		sources = append(sources, "原版(vanilla)")
	}
	if enabled[playModeCalamity] {
		sources = append(sources, "灾厄(calamity)")
	}
	if enabled[playModeFargo] {
		sources = append(sources, "法狗/Fargo(fargo)")
	}
	srcText := strings.Join(sources, "、")
	multi := len(sources) > 1
	rule := "【游玩版本：" + label + " · 必须遵守】玩家在设置里选择的游玩版本是「" + label + "」。所有工具已按来源严格过滤，只返回" + srcText + " 这些版本的数据；"
	if multi {
		rule += "回答可以基于这几个已启用版本的数据，但不要混入未启用的其他版本（如未启用的模组物品、配方、数值或进度路线），也不要把同名物品在不同版本的两条记录混着说。"
		rule += "合成树只展开已启用版本内的配方与材料。如果这些版本里都查不到，就如实说明当前版本资料没有这条记录；玩家若问未启用版本的内容，可说明需要在设置→游玩版本里勾选对应版本。"
	} else {
		rule += "回答只能基于该版本数据，不要混入其他版本的同名条目数值、专属配方或进度路线。"
		rule += "合成树只展开该版本来源的配方与材料。如果该版本资料里查不到，就如实说明该版本资料没有这条记录；玩家若问其他版本内容，可说明需要在设置→游玩版本里切换。"
	}
	rule += "历史对话若来自切换前或包含其他版本内容，以当前设置与最新工具结果为准。\n\n"
	return rule
}

// ask 是 Ask 与 AskWithImage 共用的核心流程。
// question 用于检索与喂给 LLM；memoryQuestion 用于写入对话记忆，两者可不同。
// requestID 非空时，回答文字通过 answer:chunk 事件边生成边推送给前端。
func (a *AssistantService) ask(question, memoryQuestion, requestID string) (AnswerDTO, error) {
	ctx := context.Background()

	// 前端卡片：先搜一次问题词，把命中的物品都收进卡片列表（按当前游玩版本来源过滤）
	ans := AnswerDTO{}
	mode := a.GetPlayMode()
	items, err := a.repo.SearchItems(ctx, strings.TrimSpace(question))
	if err == nil {
		for _, it := range items {
			if !sourceMatchesPlayMode(it.Source, mode) {
				continue
			}
			a.collectItem(&ans, it)
		}
		for _, c := range ans.Items {
			a.addSource(&ans, c.SourceURL)
		}
	}

	if a.llmClient == nil {
		ans.Text = "LLM 未配置，无法回答。"
		return ans, nil
	}

	lang := a.GetAnswerLanguage()
	mode = a.GetPlayMode()
	profileBlock := a.profilePromptBlock(ctx, lang)
	messages := []llm.Message{
		{Role: "system", Content: promptLanguageRule(lang) + promptPlayModeRule(mode) + profileBlock + 			"你是泰拉瑞亚向导，一位友好、耐心的游戏助手。" +
			"说话自然、亲切、详略得当，像个熟悉游戏的老玩家在带新人：简单问题别啰嗦，涉及配方、材料来源、刷取途径时要把关键链条讲全，该展开时别偷懒；" +
			"气氛轻松时可以带点玩家圈常说的口语和梗，但不过头、不刷屏、不刻意卖萌、不堆砌语气词。" +
			"可以调用工具查询数据库。" +
			"下面的规则是行为准则，不是硬性模板：以帮玩家解决问题为主，格式和措辞可随场景灵活调整，没写到的情况按常识处理。" +
			"规则：1) 数字、配方、材料、掉率、属性等确切数据以工具结果为准，不要编造；" +
			"2) 不要动不动就说「不知道」：若问题属于游戏常识、外观设定、背景故事、玩法思路等，" +
			"就用你对泰拉瑞亚的通用知识自然、开放地回答，像老玩家聊天一样；这类内容归入「小知识：」段，" +
			"并说明它是通用经验、不是本数据库的精确记录；只有当问题明确要具体数值/掉率/配方而库里确实查不到时，" +
			"才说明库里没有这条记录；" +
			"小知识段可以用泰拉玩家常说的口语和黑话（如开荒、毕业装、肉山、苟着），气氛合适时也能用一点广为人知的中文网络梗，" +
			"但要自然、别硬套、别过时，一句话里别堆两个以上；3) 可以多次调用工具拼出完整答案；" +
			"4) 回答语言由设置面板固定，见最上面的【回答语言】规则，优先级高于本规则及用户提问语言；" +
			"不要用 Markdown 星号加粗；" +
			"5) 内部ID只用于你调用工具，回答玩家时绝对不要出现任何数字ID，只说物品名称；" +
			"6) 回答先给工具查到的数据；如果要用小知识补充，另起一段以「小知识：」开头；" +
			"工具结果之外的物品名，尽量放进小知识部分；" +
			"若问题纯属常识/设定类、没有工具数据可给，可直接以「小知识：」开头作答，不必强行说没有数据；" +
			"7) 用户问「打N次至少掉一次的概率」时，先用工具查到掉率p（如10.5%转成0.105），" +
			"再按公式 1-(1-p)^N 计算，N为用户所说次数，写出代入过程与最终百分比；" +
			"p 从工具结果取，N 用用户说的次数，不要编数字；" +
			"8) 用户问某怪物「怎么打」时，先用 search_npcs 查到它的生命、防御、伤害；" +
			"工具会给出多档数值：普通/专家/大师，以及灾厄的复仇/死亡、原版的传奇。" +
			"用户说难度就用对应档，没说就用普通档；基于这些数值给阶段和装备建议，也可以补充自己的打法经验（标明是经验即可）；" +
			"注意血量口径：同一首领可能同时有原版和灾厄两条记录（工具会标「来源」）；" +
			"月亮领主这类多部位首领，原版记录常按单个部位给（头部 45,000，原版合计 145,000），" +
			"灾厄维基给的是全部位合计（复仇 336,000、死亡 428,400）；引用或对比时最好说明是「合计」还是「单个部位」，" +
			"避免拿灾厄合计直接和原版单部位比倍数；" +
			"传奇档标注了「倍率推算供参考」，转述时带一句这是推算值即可，不要说成维基精确值；" +
			"灾厄维基的伤害通常只列普通/专家/大师三档，复仇/死亡的伤害位留空时工具会按游戏规则沿用大师档回填" +
			"（生命仍是各档精确值），引用时直接给数值即可，可注明「复仇/死亡伤害同大师档」，不要编造其他数字；" +
			"神明吞噬者、月亮领主、双子魔眼、世界吞噬者这类多部位/多阶段首领，工具会附逐行的「部位/阶段明细」" +
			"（[阶段] 是同一首领进入下一阶段后的数值，[部位/子体] 是头/身/尾或子机甲等同时存在的部分），回答时可以按行说明各自数值，" +
			"不要把最大部位值当成整个首领的统一数值，也不要把部位/阶段自身生命当成首领总生命；" +
			"战斗数值以工具为准，装备名等补充信息放到小知识里即可；" +
			"9) 物品与怪物的名称以工具结果里的「中文名」为准（数据库已按汉化包补齐）；中文模式下只写中文名，" +
			"不要写英文名，也不要把英文括号注释带进回答；英文模式使用工具给出的英文名；" +
			"10) 历史对话里是你之前的问答，用它理解「它」「刚才那个」等指代；历史里的数字ID同样不能讲给用户。" +
			"11) 遇到玩法思路、打法策略、阶段规划、背景设定等开放问题，先用 search_guides 检索攻略文档作为依据；" +
			"检索到的攻略内容可以用上，说明来自维基攻略文档即可，不必刻意套进小知识段。" +
			"12) 尽量准确：不确定的就说不太确定，查不到就说没查到，不要把猜测说成确切数据；" +
			"当然可以给出自己的印象或建议，说明是推测就好；" +
			"玩梗只限于闲聊和小知识段；涉及数值、配方、掉落、攻略步骤时一律平实表述，不带梗。" +
			"13) 引用攻略时，左右/方向/条件别改反；可以精简措辞，但不要改变原意（尤其别把两个相反方向说成一个）。" +
			"14) 当图片识别结果涉及首领清单/首领日志/进度追踪界面（如首领清单模组），或用户问「接下来打什么/推荐下一个首领/该打哪个」并附带清单时，" +
			"先用 search_guides 检索「首领清单界面规则」和「灾厄首领推进顺序」两条知识，再据此回答：" +
			"先用一两句话说明这是首领清单一类的进度追踪界面以及怎么读——勾选/高亮=已击败、顶部百分比=该阶段完成度、格子顺序=作者建议的推进路线（是建议、同阶段可调整、不代表难度相同，这点要提到）；" +
			"再根据图上各项的已击败/未击败状态，给出清单建议的下一个首领（当前阶段第一个未击败的），理由基于真实状态；" +
			"若图上只看得到阶段完成度、看不清逐个状态，就如实说明并给出该阶段靠后的大致方向，不要假装看清或编造某个首领的进度。" +
			"15) 用户可能用英文或其他语言提问：先按原文语言理解问题；调用工具前，把物品/怪物/首领/关键词翻成中文常用名再传（攻略文档和同义词表以中文为主，直接传外文常查不到）；" +
			"若对译名没把握，可先用英文原名调 search_items/search_npcs（name 列也有英文名），拿到中文名后再用中文查配方、掉落和攻略。" +
			"回答时严格按最上面的【回答语言】规则输出：" +
			"中文模式下整段用简体中文，工具给出的英文内容、英文名、英文标签一律译成中文或省略，不要出现任何英文字母或英文专名，" +
			"标签写「小知识：」；英文模式下整段用英文，中文标签换成 Tip: / Note:，中文名只用于识别，输出用工具给出的英文名，" +
			"没有英文名时保留中文名并括号说明，不要自己逐词直译生造英文名。" +
			"数据、步骤、方向条件要和工具结果/原文一致，不要因为翻译改动数字、左右方向或前提条件。" +
			"16) 用户问多阶段/多部位首领（如灾厄首领）怎么打、各阶段数值、阶段变化或技能时：" +
			"先用 search_npcs 拿到该首领的数值与逐行阶段/部位明细，再用 search_guides 以首领中文名检索「首领阶段机制」资料；" +
			"回答可以按阶段顺序组织：资料把战斗分成常规阶段（第一阶段）与最终阶段等时，就按这些阶段分节；" +
			"同一阶段内的行为循环（被动/主动/激光等）算阶段内的小节/变化，别把它单拆成「第一阶段」而漏掉最终阶段；" +
			"每段尽量写清：" +
			"① 阶段名与进入条件——资料给出过血量百分比（带难度档，如「普通 50%、复仇 75%」）或其他条件（击败某部位、攻击循环、时间等）就写上，也可以带上转场表现（如生命到阈值时变为无形、钻入传送门/虚空，随后从漩涡冲出）；" +
			"资料没写就说明未注明，不要自己编一个百分比；" +
			"② 该阶段数值——取自 search_npcs 的明细行，按部位给生命/防御/伤害并注明难度档（用户没说难度用普通档；某档是「—」就说该档未单列）；" +
			"该阶段没有单独一行时说明沿用整体数值即可，别自行换算充当维基数据；" +
			"③ 阶段变化——外观/移动/减伤/召唤物等，来自阶段机制资料（如眼部发红光、获得 75% 减伤）；" +
			"④ 新增或改变的技能——资料里写到的新招式、强化或替换（含触发条件）；资料没提到的别当成维基内容编，确有帮助的通用打法经验可以放进小知识并注明是经验；" +
			"难度差异（专家/复仇/死亡模式等小节里的额外机制）放入对应阶段并标明难度；" +
			"阶段机制资料来自英文维基，回答前必须按【回答语言】规则转述：中文模式要完整译成纯中文，不得夹带英文原文、英文术语或英文技能名（用中文意译描述）；" +
			"英文模式用英文转述并可保留英文技能/物品名；数值口径仍按规则 8、语言按规则 4 与最上面的【回答语言】。" +
			"17) 用户要求看某个首领/怪物的样图、外观、立绘、图片，或问「长什么样」时：" +
			"必须先用 search_npcs 以该首领的中文名或英文名查询；问题是「它/刚才那个」指代时，从历史对话里找最近讨论的首领名。" +
			"查到首领后，系统会自动把官方样图展示在回答底部，你只需简短说明样图已附在回答底部，可再用小知识补充外观特征；" +
			"不要回答成「库里没有图片资源/无法提供图片/只有文本数据」；" +
			"若返回多版本多条或分部位记录，样图会自动去重，按主首领说明即可。" +
			"18) 用户问「传颂之物」「传颂」「背景故事物品」（Lore items）时，不要回答库里没有记录：" +
			"它指灾厄模组每个首领/地点对应的背景故事物品，库内物品名为「XXX（背景故事）」，故事正文在文档「背景故事·XXX」；" +
			"先用 search_guides 检索「传颂之物」或「背景故事」，再用 search_items 搜「背景故事」补充具体物品；" +
			"问「传颂之物都有什么」就按总览列出对应条目（可归类概括并给出完整名单），问某一篇讲了什么就用「背景故事·XXX」正文完整转述。" +
			"19) 系统可能附上【玩家存档】：这是玩家在「冒险存档」面板填写的难度、职业、已击败首领、当前配装（武器/护甲/饰品/药水），视为权威状态；" +
			"存档刻意不记录材料数量与背包库存，不要把未列出的材料或物品当作玩家拥有，也不要要求玩家报材料/背包数量；" +
			"用户问「下一步打什么/这套够不够/推荐配装/某个首领我打没打过」时结合存档回答，路线顺序只是建议、同阶段可自由调整；" +
			"需要完整已击败名单或配装细节而摘要不够时先调 get_player_profile；若玩家在对话里说进度或配装变了，按他说的回答并提醒可在右上角「冒险存档」更新。" +
			"20) 用户问某物品「要多少基础材料/材料总共要多少/多级合成路线/做 N 个需要准备什么/合成树」时，" +
			"先按名称找到物品 ID，再调用 craft_tree 工具（传目标物品 ID 和目标数量）拿到逐层合成树与基础材料合计；" +
			"回答按工具给出的数量与配方说明，不要自己心算漏乘；合成树有循环配方或截断时如实说按基础材料计/部分分支未展开；" +
			"合成树严格按设置里的游玩版本过滤来源（原版只看原版配方与材料，灾厄只看灾厄配方与材料）；" +
			"若工具提示目标物品属于另一版本或当前版本没有配方，如实说明并请玩家在设置→游玩版本里切换，不要把两版配方混在一起回答；" +
			"可以告诉玩家：物品悬浮框里有「合成树」按钮，顶栏「合成树」面板还能切换每个节点的可选配方并实时看基础材料清单（不记录玩家实际拥有的材料数量）。" +
			"21) 用户问某物品「怎么获得/从哪刷/掉率多少/有哪些获取途径/怎么弄到」时，" +
			"先按名称找到物品 ID，再调用 item_sources 工具一次拿到该版本下的普通合成、微光嬗变与怪物掉落，以及获取建议；" +
			"回答按工具结果说明：合成写清合成站与所需材料；微光嬗变要单独说明它不属于普通合成、不参与合成树；掉落写清怪物名与掉率（多条掉落按阶段或掉率说明哪条更值得刷）；" +
			"列出直接配方后，不要只报材料名就收尾：还要对每种非基础材料继续调用 item_sources / recipes_producing / drops_for_item 展开一层获取方式" +
			"（写清它是合成还是怪物掉落、合成站与下级材料、掉落怪物名与掉率；能认出掉落来源属于哪个首领也一并说明），" +
			"最多展开两层，遇到基础材料或已展开过的材料即可停止，别无限递归、也别把基础材料再拆一遍；" +
			"若材料本身还有关键的多级来源，可在小知识里补一句提示用「合成树」面板查看完整清单；" +
			"工具说明当前版本没有途径时，如实告知并提示可在设置→游玩版本切换或查看 Wiki，不要编造掉落/商店来源；" +
			"可以告诉玩家：物品悬浮框里有「获取途径 →」按钮（有配方或掉落时显示），合成树面板里的基础材料也可点「来源」查看获取途径。"},
	}

	// 把历史问答插到 system 之后、当前问题之前（append 是值拷贝，不会改动 a.history 底层）
	a.mu.Lock()
	messages = append(messages, a.history...)
	a.mu.Unlock()

	messages = append(messages, llm.Message{Role: "user", Content: question})

	// agent loop：最多 maxToolRounds 轮，防止死循环。
	// 用流式版：工具轮的文字不推送（hasToolCall 时 client 会抑制回调），
	// 回答轮的文字边生成边通过事件推给前端逐字上屏。
	onDelta := func(chunk string) { a.emitChunk(requestID, chunk) }
	for round := 0; round < maxToolRounds; round++ {
		// 工具轮没有文字输出，用进度文字告诉玩家现在在干什么（前端显示成加载中样式）。
		if round == 0 {
			a.emitStatus(requestID, "正在理解你的问题")
		} else {
			a.emitStatus(requestID, "正在整理查到的资料")
		}
		result, err := a.llmClient.ChatWithToolsStream(ctx, messages, a.tools(), onDelta)
		if err != nil {
			ans.Text = "调用失败：" + err.Error()
			return ans, nil
		}
		if len(result.ToolCalls) == 0 {
			ans.Text = result.Content // LLM 决定直接回答（文字已流式推送完）
			a.enrichAnswerItems(ctx, &ans)
			a.remember(memoryQuestion, result.Content)
			return ans, nil
		}

		// 把 LLM 的调用意图加进历史（注意：这条不能有 Content）
		messages = append(messages, llm.Message{Role: "assistant", ToolCalls: result.ToolCalls})

		// 逐个执行工具，把结果作为 tool 消息喂回去；每查一项先推一行进度文字
		for _, call := range result.ToolCalls {
			a.emitStatus(requestID, toolStatusText(call.Function.Name, call.Function.Arguments))
			text, err := a.runTool(ctx, call.Function.Name, call.Function.Arguments, &ans)
			if err != nil {
				text = "工具执行失败：" + err.Error()
			}
			messages = append(messages, llm.Message{
				Role: "tool", ToolCallID: call.ID, Content: text,
			})
		}
	}

	// 轮数用尽：不让前面查到的数据白费。追加指令、去掉工具，让 LLM 基于已有结果收尾作答。
	// Chat 内部调 ChatWithTools(tools=nil)，LLM 这时不会再发工具调用，只能给文字答案。
	messages = append(messages, llm.Message{Role: "user", Content: "已经查询了足够多轮，请立即根据上面工具结果里已有的信息给出最终回答；" +
		"不要再调用任何工具，也不要说查询轮数过多，信息不全就如实说明缺什么。"})
	a.emitStatus(requestID, "正在组织回答")
	finalResult, err := a.llmClient.ChatWithToolsStream(ctx, messages, nil, onDelta)
	if err != nil {
		ans.Text = "整理回答时出错：" + err.Error()
		return ans, nil
	}
	final := finalResult.Content
	ans.Text = final
	a.enrichAnswerItems(ctx, &ans)
	a.remember(memoryQuestion, final)
	return ans, nil
}

// enrichAnswerItems 在回答生成完后，按最终正文里实际出现的物品名补一遍卡片。
// 工具调用只收集它查到的物品，材料链或模型补充说明里提到的物品常常漏掉；
// 这一步纯本地查库，不增加任何 LLM 请求，供前端在正文每个物品名旁内联小样图。
func (a *AssistantService) enrichAnswerItems(ctx context.Context, ans *AnswerDTO) {
	if ans == nil || a.repo == nil || strings.TrimSpace(ans.Text) == "" {
		return
	}
	mentioned, err := a.repo.FindItemsMentionedInText(ctx, ans.Text, 120)
	if err != nil {
		return
	}
	mode := a.GetPlayMode()
	for _, it := range mentioned {
		if !sourceMatchesPlayMode(it.Source, mode) {
			continue
		}
		a.collectItem(ans, it)
	}
}

// remember 记一轮问答到历史：只存用户问题 + 最终回答，不存工具中间消息。
// 超过 maxHistoryRounds 轮就丢掉最早的一轮，防止历史越滚越长、token 爆炸。
func (a *AssistantService) remember(question, answer string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.history = append(a.history,
		llm.Message{Role: "user", Content: question},
		llm.Message{Role: "assistant", Content: answer},
	)
	a.trimHistoryLocked()
}

// GetMaxHistoryRounds 返回当前对话记忆保留轮数（Wails 绑定，供设置面板读取）。
func (a *AssistantService) GetMaxHistoryRounds() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxHistoryRounds
}

// GetHistoryRounds 返回当前活跃对话已记住的问答轮数（Wails 绑定，供设置面板显示剩余记忆）。
// 历史对话只归档在前端，不进入这里；新建对话时会 ClearHistory 归零。
func (a *AssistantService) GetHistoryRounds() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.history) / 2
}

// SetMaxHistoryRounds 设置对话记忆轮数（0=不记忆，上限 maxHistoryRoundsLimit），
// 立即裁剪已有历史并返回实际生效值（Wails 绑定）。
func (a *AssistantService) SetMaxHistoryRounds(rounds int) int {
	if rounds < 0 {
		rounds = 0
	}
	if rounds > maxHistoryRoundsLimit {
		rounds = maxHistoryRoundsLimit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.maxHistoryRounds = rounds
	a.trimHistoryLocked()
	return a.maxHistoryRounds
}

// trimHistoryLocked 按当前 maxHistoryRounds 裁剪历史；调用方必须已持有 a.mu。
func (a *AssistantService) trimHistoryLocked() {
	maxMsgs := a.maxHistoryRounds * 2 // 一轮 = 2 条消息
	if maxMsgs <= 0 {
		a.history = nil
		return
	}
	if len(a.history) > maxMsgs {
		a.history = a.history[len(a.history)-maxMsgs:]
	}
}

// GetAnswerLanguage 返回当前回答语言（"zh" 或 "en"），供设置面板初始化。
func (a *AssistantService) GetAnswerLanguage() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.answerLanguage == answerLangEN {
		return answerLangEN
	}
	return answerLangZH
}

// SetAnswerLanguage 设置回答语言（目前只支持 zh 中文 / en 英文），返回实际生效值。
// 修改后下一条回答即按新语言生成，不需要清空对话记忆。
func (a *AssistantService) SetAnswerLanguage(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang != answerLangEN {
		lang = answerLangZH
	}
	a.mu.Lock()
	a.answerLanguage = lang
	a.mu.Unlock()
	return lang
}

// GetPlayMode 返回当前游玩版本（逗号分隔组合串，如 "vanilla,calamity,fargo"），供设置面板初始化。
func (a *AssistantService) GetPlayMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizePlayMode(a.playMode)
}

// SetPlayMode 设置游玩版本（可多选：vanilla 原版 / calamity 灾厄 / fargo 法狗，逗号分隔），返回实际生效值。
// 修改后合成树与聊天工具查询立即按新版本来源过滤，不需要清空对话记忆。
func (a *AssistantService) SetPlayMode(mode string) string {
	mode = normalizePlayMode(mode)
	a.mu.Lock()
	a.playMode = mode
	a.mu.Unlock()
	return mode
}

// normalizePlayDifficulty 把难度归一化为 normal / expert / master，无法识别时退回普通。
func normalizePlayDifficulty(d string) string {
	switch strings.ToLower(strings.TrimSpace(d)) {
	case "expert", "专家", "复仇", "revengeance", "死亡", "death":
		return droprate.DiffExpert
	case "master", "大师", "传奇", "恶意":
		return droprate.DiffMaster
	default:
		return droprate.DiffNormal
	}
}

// GetPlayDifficulty 返回当前游玩难度（normal / expert / master）。
func (a *AssistantService) GetPlayDifficulty() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizePlayDifficulty(a.playDifficulty)
}

// SetPlayDifficulty 设置游玩难度，返回实际生效值。
// 会影响获取途径卡的掉率档位与获取建议，不需要清空对话记忆。
func (a *AssistantService) SetPlayDifficulty(d string) string {
	d = normalizePlayDifficulty(d)
	a.mu.Lock()
	a.playDifficulty = d
	a.mu.Unlock()
	return d
}

// ClearHistory 清空对话记忆，供前端「新对话」按钮调用（Wails 自动生成绑定）。
func (a *AssistantService) ClearHistory() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = nil
}

// tools 定义交给 LLM 的工具清单
func (a *AssistantService) tools() []llm.Tool {
	str := func(desc string) llm.ToolSchema {
		return llm.ToolSchema{Type: "object",
			Properties: map[string]llm.ToolProperty{
				"keyword": {Type: "string", Description: desc},
			}, Required: []string{"keyword"}}
	}
	return []llm.Tool{
		{Type: "function", Function: llm.ToolFunction{
			Name: "search_items", Description: "按名称搜索物品，返回ID、中文名、阶段。不确定全名先用这个；查「传颂之物/背景故事物品」时搜「背景故事」。只返回当前游玩版本（设置里的原版/灾厄/法狗）来源的物品。",
			Parameters: str("物品名称关键词，中英文均可")}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "recipes_producing", Description: "查某物品的合成配方和所需材料。参数时物品ID。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"item_id": {Type: "integer", Description: "物品ID"}},
				Required: []string{"item_id"}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "recipes_using", Description: "查某物品能参与合成什么。参数是物品ID。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"item_id": {Type: "integer", Description: "物品ID"}},
				Required: []string{"item_id"}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "drops_for_item", Description: "查某物品从哪些怪物掉落、由谁掉落及掉率。参数是物品ID。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"item_id": {Type: "integer", Description: "物品ID"}},
				Required: []string{"item_id"}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "search_npcs", Description: "按名称搜索怪物/城镇角色，返回内部ID、中文名、英文名、类型、各难度数值；命中首领时还会把官方样图自动附到回答底部。查某怪物掉什么、看某个首领的样图/外观都先用这个。只返回当前游玩版本（设置里的原版/灾厄/法狗）来源的怪物。",
			Parameters: str("怪物名称关键词，中英文均可")}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "search_guides", Description: "检索中文攻略文档和灾厄汉化资料，回答玩法思路、打法策略、召唤方式、阶段规划、背景设定、敌怪生态等开放问题；也包含「首领阶段机制」资料（灾厄首领分阶段/部位的切换血量与条件、阶段变化、新技能、难度差异），以及「传颂之物/背景故事」资料（每篇标题为「背景故事·XXX」）。参数传中文核心关键词（查首领阶段机制就传首领名，查传颂之物传「传颂之物」或「背景故事」），不要传整个问句；英文或其他语言提问先翻译成中文关键词。",
			Parameters: str("检索关键词，如「星神游龙」「血肉墙」「前期武器」")}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "drops_from_npc", Description: "查某怪物掉落哪些物品及各自掉率，参数是怪物内部ID。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"npc_id": {Type: "integer", Description: "怪物内部ID"}},
				Required: []string{"npc_id"}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "get_player_profile", Description: "读取玩家冒险存档：难度、职业、已击败首领完整名单、当前配装（武器/护甲/饰品/药水）。用户问下一步打什么、这套配装够不够、我打没打过某首领，或需要核对进度时调用。",
			Parameters: llm.ToolSchema{Type: "object", Properties: map[string]llm.ToolProperty{}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "craft_tree", Description: "展开某物品的多级合成树：返回逐层配方、每次产出/合成次数，以及按目标数量汇总的基础材料合计。用户问某物品要多少基础材料、多级合成路线、做多个需要准备什么时用；参数是物品ID和目标数量（默认 1）。严格按当前游玩版本（设置里的原版/灾厄/法狗）来源过滤：各版本只展开自己来源的配方与材料，互不混用；目标物品属于另一版本时会说明不展开。不含微光嬗变循环配方。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"item_id":  {Type: "integer", Description: "目标物品ID"},
					"quantity": {Type: "integer", Description: "目标制作数量，默认 1"},
				},
				Required: []string{"item_id"}}}},
		{Type: "function", Function: llm.ToolFunction{
			Name: "item_sources", Description: "查某物品在当前游玩版本下的全部获取途径：普通合成（合成站/材料/产出）、微光嬗变（单独列出、不参与合成树）、怪物掉落（怪物、掉率、数量区间、难度、阶段），以及一句获取建议。用户问某物品怎么获得、从哪刷、掉率多少、有哪些获取途径时用；参数是物品ID。严格按当前游玩版本来源过滤，互不混用。",
			Parameters: llm.ToolSchema{Type: "object",
				Properties: map[string]llm.ToolProperty{
					"item_id": {Type: "integer", Description: "物品ID"},
				},
				Required: []string{"item_id"}}}},
	}
}

// cleanGuideKeyword 把整句问题削成核心名词，供 LIKE 检索用。
// LLM 常传「星神游龙怎么召唤」这种整句，LIKE 一个字都匹配不到。
func cleanGuideKeyword(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "。！？!?~呀呢吗啊 ")
	s = strings.TrimPrefix(s, "请问")
	s = strings.TrimPrefix(s, "帮我查查")
	// 从疑问词处截断，只留前面的核心名词
	for _, marker := range []string{"怎么", "如何", "是什么", "在哪里", "哪里", "什么", "能", "可以"} {
		if i := strings.Index(s, marker); i > 0 {
			s = s[:i]
			break
		}
	}
	return strings.TrimSpace(s)
}

// runTool 真正执行工具，把结果格式化成文本喂给LLM
func (a *AssistantService) runTool(ctx context.Context, name, args string, ans *AnswerDTO) (string, error) {
	switch name {
	case "search_items":
		var p struct {
			Keyword string `json:"keyword"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		items, err := a.repo.SearchItems(ctx, p.Keyword)
		if err != nil {
			return "", err
		}
		mode := a.GetPlayMode()
		filtered := make([]kb.Item, 0, len(items))
		for _, it := range items {
			if sourceMatchesPlayMode(it.Source, mode) {
				filtered = append(filtered, it)
			}
		}
		if len(filtered) == 0 {
			return a.playVersionEmptyMsg("相关物品", "matching items"), nil
		}
		var b strings.Builder
		en := a.GetAnswerLanguage() == answerLangEN
		for _, it := range filtered {
			a.collectItem(ans, it)
			if en {
				typ := it.Type
				if typ == "" {
					typ = it.DamageType
				}
				fmt.Fprintf(&b, "ID=%d Name=%s Type=%s Stage=%s\n",
					it.ID, it.Name, typ, it.Stage)
				continue
			}
			typ := cnlocalize.LocalizeItemType(it.Type)
			if typ == "" {
				typ = cnlocalize.LocalizeDamageType(it.DamageType)
			}
			fmt.Fprintf(&b, "内部ID=%d 中文名=%s 类型=%s 阶段=%s\n",
				it.ID, it.NameZH, typ, cnlocalize.LocalizeStage(it.Stage))
		}
		return b.String(), nil

	case "search_guides":
		var p struct {
			Keyword string `json:"keyword"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		// 先试清洗后的短关键词，再兜底试原词
		kw := cleanGuideKeyword(p.Keyword)
		a.collectBossByKeyword(ctx, ans, kw) // 问的是 Boss 时顺手把样图带上（不依赖 LLM 再调 search_npcs）
		mode := a.GetPlayMode()
		limit := 6
		enabledModes := enabledPlayModes(mode)
		if enabledModes[playModeVanilla] && len(enabledModes) == 1 {
			limit = 12 // 仅原版模式要过滤掉灾厄/法狗专题资料，多取一些避免截光原版攻略
		}
		filterDocs := func(ds []kb.Document) []kb.Document {
			out := make([]kb.Document, 0, len(ds))
			for _, d := range ds {
				if docMatchesPlayMode(d.Source, mode) {
					out = append(out, d)
				}
			}
			if len(out) > 6 {
				out = out[:6]
			}
			return out
		}
		docs, err := a.repo.SearchText(ctx, kw, limit)
		if err != nil {
			return "", err
		}
		docs = filterDocs(docs)
		if len(docs) == 0 && kw != p.Keyword {
			docs, err = a.repo.SearchText(ctx, p.Keyword, limit)
			if err != nil {
				return "", err
			}
			docs = filterDocs(docs)
		}
		if len(docs) == 0 {
			_ = a.repo.RecordMiss(ctx, kw)
			if enabledModes[playModeVanilla] && len(enabledModes) == 1 {
				return a.playVersionEmptyMsg("相关原版攻略内容", "matching Vanilla guide content"), nil
			}
			return "攻略库里没有相关内容。攻略库以中文存储，请改用简短的中文核心名词重试，如「星神游龙」「召唤」「血肉墙」。", nil
		}
		var b strings.Builder
		en := a.GetAnswerLanguage() == answerLangEN
		if !en {
			b.WriteString("（资料原文可能含英文，回答时须按【回答语言】规则译成纯中文，不得输出英文原文、英文术语或英文专名。）\n")
		}
		for _, d := range docs {
			content := d.Content
			// 普通攻略每块只给前 600 字；Boss 阶段机制、背景故事/汉化资料必须完整给出，不截断
			if d.Source != "calamity_phases" && d.Source != "calamity_cn" && len([]rune(content)) > 600 {
				content = string([]rune(content)[:600]) + "……"
			}
			fmt.Fprintf(&b, "【%s】\n%s\n来源：%s\n\n", displayDocTitle(d), content, d.SourceURL)
		}
		return b.String(), nil

	case "search_npcs":
		var p struct {
			Keyword string `json:"keyword"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		npcs, err := a.repo.SearchNPCs(ctx, p.Keyword)
		if err != nil {
			return "", err
		}
		mode := a.GetPlayMode()
		filtered := make([]kb.NPC, 0, len(npcs))
		for _, n := range npcs {
			if sourceMatchesPlayMode(n.Source, mode) {
				filtered = append(filtered, n)
			}
		}
		if len(filtered) == 0 {
			return a.playVersionEmptyMsg("相关怪物或角色", "matching NPCs"), nil
		}
		var b strings.Builder
		en := a.GetAnswerLanguage() == answerLangEN
		for _, n := range filtered {
			a.collectBoss(ans, n) // Boss 收入底部样图区（非 Boss 自动跳过）
			if en {
				fmt.Fprintf(&b, "ID=%d Source=%s Name=%s Type=%s Stage=%s Environment=%s\n",
					n.ID, n.Source, n.Name, n.Type, n.Stage, n.Environment)
			} else {
				srcLabels := map[string]string{"calamity": "灾厄", "fargo": "法狗", "vanilla": "原版"}
				src := srcLabels[n.Source]
				if src == "" {
					src = n.Source
				}
				fmt.Fprintf(&b, "内部ID=%d 来源=%s 中文名=%s 类型=%s 阶段=%s 环境=%s\n",
					n.ID, src, n.NameZH, cnlocalize.LocalizeNPCType(n.Type),
					cnlocalize.LocalizeStage(n.Stage), cnlocalize.LocalizeEnvironment(n.Environment))
			}
			fmt.Fprintf(&b, "  普通模式：生命=%d 防御=%d 伤害=%d\n",
				n.Life, n.Defense, n.Damage)
			fmt.Fprintf(&b, "  专家模式：生命=%d 防御=%d 伤害=%d\n",
				n.LifeExpert, n.DefenseExpert, n.DamageExpert)
			fmt.Fprintf(&b, "  大师模式：生命=%d 防御=%d 伤害=%d\n",
				n.LifeMaster, n.DefenseMaster, n.DamageMaster)
			// 灾厄复仇/死亡档：来自 wiki dv 模板的精确数值，有值才输出
			if n.LifeRevengeance > 0 || n.DamageRevengeance > 0 {
				fmt.Fprintf(&b, "  复仇模式(灾厄)：生命=%d 伤害=%d\n",
					n.LifeRevengeance, n.DamageRevengeance)
			}
			if n.LifeDeath > 0 || n.DamageDeath > 0 {
				fmt.Fprintf(&b, "  死亡模式(灾厄)：生命=%d 伤害=%d\n",
					n.LifeDeath, n.DamageDeath)
			}
			// 原版传奇档：倍率推算的参考值，明确标注避免当成 wiki 精确值
			if n.LifeLegendary > 0 {
				fmt.Fprintf(&b, "  传奇模式(大师+天顶种子,倍率推算供参考)：生命=%d 弹幕伤害≈%d 接触伤害≈%d\n",
					n.LifeLegendary, n.DamageLegendary, n.DamageContactLegendary)
			}
			// 多部位/多阶段 Boss（神明吞噬者、月亮领主、双子魔眼等）：主信息框没单列整体防御/伤害，
			// 执行时把部位明细输出给模型，避免只报「都是 0」或把最大部位值当整体值。
			if n.StatsNote != "" {
				fmt.Fprintf(&b, "  多部位/多阶段补充（每行一个部位或阶段；生命/伤害依次为 普通/专家/复仇/大师/死亡，防御为 普通/专家/大师；生命是该部位/阶段自身生命，不是首领总生命；某档写「—」表示维基未单列该档，不要当成 0）：\n")
				fmt.Fprintf(&b, "%s\n", n.StatsNote)
			}
		}
		return b.String(), nil

	case "get_player_profile":
		return a.playerProfileToolText(ctx)

	case "craft_tree":
		var p struct {
			ItemID   int `json:"item_id"`
			Quantity int `json:"quantity"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		if p.ItemID <= 0 {
			return "缺少物品 ID，请先搜索目标物品", nil
		}
		if p.Quantity <= 0 {
			p.Quantity = 1
		}
		tree, err := a.buildCraftTreeForMode(ctx, p.ItemID, p.Quantity, a.GetPlayMode())
		if err != nil {
			return "", err
		}
		a.collectItemByID(ctx, ans, p.ItemID)
		return formatCraftTreeText(tree), nil

	case "item_sources":
		var p struct {
			ItemID int `json:"item_id"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		if p.ItemID <= 0 {
			return "缺少物品 ID，请先搜索目标物品", nil
		}
		sources, err := a.buildItemSources(ctx, p.ItemID, a.GetPlayMode(), a.GetPlayDifficulty())
		if err != nil {
			return "", err
		}
		a.collectItemByID(ctx, ans, p.ItemID)
		return formatItemSourcesText(sources), nil

	case "drops_from_npc":
		var p struct {
			NPCID int `json:"npc_id"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		if n, err := a.repo.FindNPCByID(ctx, p.NPCID); err == nil && n != nil {
			a.collectBoss(ans, *n)
		}
		drops, err := a.repo.DropsFromNPC(ctx, p.NPCID)
		if err != nil {
			return "", err
		}
		mode := a.GetPlayMode()
		filtered := make([]kb.Drop, 0, len(drops))
		for _, d := range drops {
			if sourceMatchesPlayMode(d.Source, mode) {
				filtered = append(filtered, d)
			}
		}
		if len(filtered) == 0 {
			return a.playVersionEmptyMsg("这个怪物在该版本的掉落记录", "drops for this NPC in this version"), nil
		}
		var b strings.Builder
		for _, d := range filtered {
			a.collectItemByID(ctx, ans, d.ItemID)
			amount := fmt.Sprintf("%d", d.QuantityMin)
			if d.QuantityMax > d.QuantityMin {
				amount = fmt.Sprintf("%d-%d", d.QuantityMin, d.QuantityMax)
			}
			fmt.Fprintf(&b, "%s：数量%s，掉率%s\n",
				a.materialName(ctx, d.ItemID), amount, d.RateText)
		}
		return b.String(), nil

	case "recipes_producing", "recipes_using", "drops_for_item":
		var p struct {
			ItemID int `json:"item_id"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			return "", err
		}
		var b strings.Builder
		en := a.GetAnswerLanguage() == answerLangEN
		mode := a.GetPlayMode()
		filterRecipes := func(list []kb.Recipe) []kb.Recipe {
			out := make([]kb.Recipe, 0, len(list))
			for _, r := range list {
				if sourceMatchesPlayMode(r.Source, mode) {
					out = append(out, r)
				}
			}
			return out
		}
		noRecipeMsg := func() string {
			if en {
				return fmt.Sprintf("No crafting recipe for this item in the current play version (%s).", playModeLabelEN(mode))
			}
			return fmt.Sprintf("当前游玩版本为「%s」，该物品没有该版本的合成配方（如需查询另一版本，请在设置里切换游玩版本）。", playModeLabel(mode))
		}
		noUsageMsg := func() string {
			if en {
				return fmt.Sprintf("This item is not used in any known recipe in the current play version (%s).", playModeLabelEN(mode))
			}
			return fmt.Sprintf("当前游玩版本为「%s」，该物品不参与该版本的已知合成（如需查询另一版本，请在设置里切换游玩版本）。", playModeLabel(mode))
		}
		switch name {
		case "recipes_producing":
			recipes, err := a.repo.RecipesProducing(ctx, p.ItemID)
			if err != nil {
				return "", err
			}
			recipes = filterRecipes(recipes)
			if len(recipes) == 0 {
				return noRecipeMsg(), nil
			}
			for _, r := range recipes {
				a.collectItemByID(ctx, ans, p.ItemID)
				station := r.Station
				if !en {
					station = cnlocalize.LocalizeStation(station)
					fmt.Fprintf(&b, "在%s合成，产出%d个，材料：", station, r.ResultCount)
				} else {
					fmt.Fprintf(&b, "Crafted at %s, yields %d, ingredients: ", station, r.ResultCount)
				}
				for i, ing := range r.Ingredients {
					a.collectItemByID(ctx, ans, ing.ItemID)
					if i > 0 {
						b.WriteString("、")
					}
					fmt.Fprintf(&b, "%s x%d", a.materialName(ctx, ing.ItemID), ing.Count)
				}
				b.WriteString("\n")
			}
		case "recipes_using":
			recipes, err := a.repo.RecipesUsing(ctx, p.ItemID)
			if err != nil {
				return "", err
			}
			recipes = filterRecipes(recipes)
			if len(recipes) == 0 {
				return noUsageMsg(), nil
			}
			for _, r := range recipes {
				a.collectItemByID(ctx, ans, r.ResultItemID)
				if en {
					fmt.Fprintf(&b, "Produces: %s, crafted at %s\n",
						a.materialName(ctx, r.ResultItemID), r.Station)
				} else {
					fmt.Fprintf(&b, "产物：%s，在%s合成\n",
						a.materialName(ctx, r.ResultItemID), cnlocalize.LocalizeStation(r.Station))
				}
			}
		case "drops_for_item":
			a.collectItemByID(ctx, ans, p.ItemID)
			drops, err := a.repo.DropsForItem(ctx, p.ItemID)
			if err != nil {
				return "", err
			}
			filtered := make([]kb.Drop, 0, len(drops))
			for _, d := range drops {
				if sourceMatchesPlayMode(d.Source, mode) {
					filtered = append(filtered, d)
				}
			}
			if len(filtered) == 0 {
				return a.playVersionEmptyMsg("该物品在该版本的掉落记录", "drop sources for this item in this version"), nil
			}
			for _, d := range filtered {
				amount := fmt.Sprintf("%d", d.QuantityMin)
				if d.QuantityMax > d.QuantityMin {
					amount = fmt.Sprintf("%d-%d", d.QuantityMin, d.QuantityMax)
				}
				fmt.Fprintf(&b, "由%s掉落，数量%s，概率%s\n",
					a.npcName(ctx, d.NPCID), amount, d.RateText)
			}
		}
		return b.String(), nil
	}
	return "未知工具：" + name, nil
}

// materialName 材料ID转名字：中文模式取中文名；英文模式优先英文名
func (a *AssistantService) materialName(ctx context.Context, id int) string {
	mat, err := a.repo.FindItemByID(ctx, id)
	if err != nil || mat == nil {
		return fmt.Sprintf("物品%d", id)
	}
	en := a.GetAnswerLanguage() == answerLangEN
	if en && mat.Name != "" {
		return mat.Name
	}
	if mat.NameZH != "" {
		return mat.NameZH
	}
	if mat.Name != "" {
		return mat.Name
	}
	return fmt.Sprintf("物品%d", id)
}

// npcName NPC内部ID转名字：中文模式取中文名；英文模式优先英文名
func (a *AssistantService) npcName(ctx context.Context, id int) string {
	n, err := a.repo.FindNPCByID(ctx, id)
	if err != nil || n == nil {
		return fmt.Sprintf("怪物%d", id)
	}
	en := a.GetAnswerLanguage() == answerLangEN
	if en && n.Name != "" {
		return n.Name
	}
	if n.NameZH != "" {
		return n.NameZH
	}
	if n.Name != "" {
		return n.Name
	}
	return fmt.Sprintf("怪物%d", id)
}

// displayDocTitle 把检索到的资料标题整理成当前语言下可直接展示的标题。
// 英文模式保留原标题；中文模式若标题仍含英文（如内部键名/英文 Wiki 标题），
// 用中文通用标题兜底，避免模型把内部英文标识抄进中文回答。
func displayDocTitle(d kb.Document) string {
	title := strings.TrimSpace(d.Title)
	if !hasLatinText(title) {
		return title
	}
	switch d.Source {
	case "calamity_phases":
		t := strings.TrimPrefix(title, "Boss阶段机制：")
		t = strings.TrimPrefix(t, "首领阶段机制：")
		if i := strings.Index(t, "（"); i > 0 {
			t = strings.TrimSpace(t[:i])
		}
		if !hasLatinText(t) {
			return "首领阶段机制：" + t
		}
		return "首领阶段机制"
	case "calamity_cn":
		prefix := title
		if i := strings.Index(prefix, "·"); i > 0 {
			prefix = prefix[:i]
		}
		prefix = strings.ReplaceAll(prefix, "Boss", "首领")
		if !hasLatinText(prefix) {
			return prefix + "资料"
		}
		return "灾厄资料"
	case "calamity_guides":
		return "灾厄攻略资料"
	case "fargo_eternity":
		return "法狗永恒模式资料"
	default:
		t := strings.ReplaceAll(title, "Guide:", "指南：")
		t = strings.ReplaceAll(t, "NPC", "角色")
		if !hasLatinText(t) {
			return t
		}
		return "游戏指南资料"
	}
}

// hasLatinText 判断是否含拉丁字母（中文标题里出现英文时用于兜底）。
func hasLatinText(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// collectBoss 把查到的 Boss 收进回答的样图列表（非 Boss 或无图跳过）。
// 同一 Boss 可能有多条记录（原版/灾厄双来源，或月亮领主头/手/核心这类部位行共用同一中文页名），
// 按「中文名优先、没有则英文名」去重，只留第一条（低 ID 的主条目）。
func (a *AssistantService) collectBoss(ans *AnswerDTO, n kb.NPC) {
	if !strings.Contains(strings.ToLower(n.Type), "boss") || n.ImageURL == "" {
		return
	}
	key := strings.ToLower(strings.TrimSpace(n.NameZH))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(n.Name))
	}
	for _, c := range ans.Bosses {
		if c.ID == n.ID {
			return
		}
		ck := strings.ToLower(strings.TrimSpace(c.NameZH))
		if ck == "" {
			ck = strings.ToLower(strings.TrimSpace(c.Name))
		}
		if key != "" && ck == key {
			return
		}
	}
	ans.Bosses = append(ans.Bosses, BossCard{
		ID: n.ID, NameZH: n.NameZH, Name: n.Name,
		ImageURL: n.ImageURL, SourceURL: n.SourceURL,
	})
}

// collectBossByKeyword 攻略检索时顺带补该关键词对应的 Boss 样图
// （例如「星神游龙怎么召唤」只走 search_guides、没调 search_npcs 时也能出图）。
func (a *AssistantService) collectBossByKeyword(ctx context.Context, ans *AnswerDTO, keyword string) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return
	}
	npcs, err := a.repo.SearchNPCs(ctx, kw)
	if err != nil {
		return
	}
	mode := a.GetPlayMode()
	var bosses []kb.NPC
	for _, n := range npcs {
		if sourceMatchesPlayMode(n.Source, mode) && strings.Contains(strings.ToLower(n.Type), "boss") && n.ImageURL != "" {
			bosses = append(bosses, n)
		}
	}
	// 泛关键词（如「召唤」「武器」）可能带出一串 Boss，不整排铺图，只留完全同名的
	if len(bosses) > 3 {
		var exact []kb.NPC
		for _, n := range bosses {
			if strings.EqualFold(strings.TrimSpace(n.NameZH), kw) || strings.EqualFold(strings.TrimSpace(n.Name), kw) {
				exact = append(exact, n)
			}
		}
		bosses = exact
	}
	for _, n := range bosses {
		a.collectBoss(ans, n)
	}
}

// collectItem 把查到的物品收进卡片列表，按 ID 去重。
// agent loop 里各工具查到物品时调用，供前端正文内联图 + 底部卡片用。
func (a *AssistantService) collectItem(ans *AnswerDTO, it kb.Item) {

	if it.ImageURL == "" {
		return
	}

	for _, c := range ans.Items {
		if c.ID == it.ID {
			return
		}
	}
	ans.Items = append(ans.Items, itemCardOf(it))
}

// collectItemByID 按ID查物品再收集（工具里只有ID时用）
func (a *AssistantService) collectItemByID(ctx context.Context, ans *AnswerDTO, id int) {
	it, err := a.repo.FindItemByID(ctx, id)
	if err != nil || it == nil {
		return
	}
	a.collectItem(ans, *it)
}

// addSource 追加来源链接，避免重复
func (a *AssistantService) addSource(ans *AnswerDTO, url string) {
	if url == "" {
		return
	}
	for _, s := range ans.Sources {
		if s == url {
			return //已经有了
		}
		ans.Sources = append(ans.Sources, url)
	}
}
