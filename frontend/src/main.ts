import { AssistantService } from "../bindings/Terraria_helper";
import type {
    AnswerDTO, BossCard, CraftLeaf, CraftNode, CraftTreeView, GalleryFacet, GalleryItem, GalleryPage,
    ItemCard, ItemSourceDrop, ItemSourceRecipe, ItemSourcesView, PlayerProfile, PlayerProfileView,
    RecognitionCandidate, RecognitionDTO, UpdateInfoDTO
} from "../bindings/Terraria_helper";
import { Events } from "@wailsio/runtime";

// 流式回答：每个请求一个唯一 id，事件按 id 过滤，避免并发/重入串台
let streamReqSeq = 0;
interface StreamChunkData { id: string; text: string }

const messagesEl = document.getElementById('messages')! as HTMLDivElement;
const questionEl = document.getElementById('question')! as HTMLInputElement;
const sendBtn = document.getElementById('send')! as HTMLButtonElement;
const newChatBtn = document.getElementById('new-chat-btn')! as HTMLButtonElement;
const profileBtn = document.getElementById('profile-btn')! as HTMLButtonElement;
const craftBtn = document.getElementById('craft-btn')! as HTMLButtonElement;
const galleryBtn = document.getElementById('gallery-btn')! as HTMLButtonElement;
const settingsBtn = document.getElementById('settings-btn')! as HTMLButtonElement;
const sidebarListEl = document.getElementById('sidebar-list')! as HTMLDivElement;
const memoryChipEl = document.getElementById('memory-chip')! as HTMLDivElement;
const memoryLightEl = document.getElementById('memory-light')! as HTMLSpanElement;
const memoryTextEl = document.getElementById('memory-text')! as HTMLSpanElement;
const attachBtn = document.getElementById('attach-btn')! as HTMLButtonElement;
const imageFileEl = document.getElementById('image-file')! as HTMLInputElement;
const attachPreviewEl = document.getElementById('attach-preview')! as HTMLDivElement;
const attachThumbEl = document.getElementById('attach-thumb')! as HTMLImageElement;
const attachNameEl = document.getElementById('attach-name')! as HTMLSpanElement;
const attachRemoveEl = document.getElementById('attach-remove')! as HTMLButtonElement;
const attachCropEl = document.getElementById('attach-crop')! as HTMLButtonElement;
const cropOverlayEl = document.getElementById('crop-overlay')! as HTMLDivElement;
const cropCanvasEl = document.getElementById('crop-canvas')! as HTMLCanvasElement;
const cropConfirmEl = document.getElementById('crop-confirm')! as HTMLButtonElement;
const cropCancelEl = document.getElementById('crop-cancel')! as HTMLButtonElement;
const cropResetEl = document.getElementById('crop-reset')! as HTMLButtonElement;

// 待发送的图片：base64（不含 data: 前缀）+ MIME。发送后清空。
let pendingImage: { base64: string; mime: string } | null = null;

// 框选裁剪：保留原始完整图，供反复重选；选区坐标基于 canvas 显示尺寸
let cropSource: { base64: string; mime: string } | null = null;   // 上传时的完整原图
let cropImgEl: HTMLImageElement | null = null;                    // 已加载的原图
let cropRect: { x: number; y: number; w: number; h: number } | null = null; // 选区（canvas 像素坐标）
let cropDragStart: { x: number; y: number } | null = null;

const WELCOME_TEXT = '你好，我是 Terraria 小助手，有什么可以帮你？';

// ===== 字体分档：档位写到 <html data-font-scale>，CSS 里的 --scale 会联动字号/气泡/行距 =====
// 顺序：小 → 标准(当前基准) → 大 → 超大 → 巨大；点击按钮循环，localStorage 记住选择
const FONT_STEPS = [
    { key: 'small',    label: '小' },
    { key: 'standard', label: '标准' },
    { key: 'large',    label: '大' },
    { key: 'xlarge',   label: '超大' },
    { key: 'xxlarge',  label: '巨大' },
] as const;
const FONT_STORAGE_KEY = 'terraria-font-scale';
let fontStepIndex = 1;  // 默认"标准"

function applyFontScale(index: number) {
    fontStepIndex = (index + FONT_STEPS.length) % FONT_STEPS.length;  // 越界回绕
    const step = FONT_STEPS[fontStepIndex];
    document.documentElement.setAttribute('data-font-scale', step.key);
    localStorage.setItem(FONT_STORAGE_KEY, step.key);
}

// 启动时恢复上次选择（读不到就用标准档）
const savedScale = localStorage.getItem(FONT_STORAGE_KEY);
const savedIndex = FONT_STEPS.findIndex(s => s.key === savedScale);
applyFontScale(savedIndex >= 0 ? savedIndex : 1);


// ===== 对话记忆轮数：存 localStorage，启动时同步给后端；0=不记忆 =====
const HISTORY_STORAGE_KEY = 'terraria-history-rounds';
const HISTORY_OPTIONS = [
    { rounds: 0,  label: '不记忆' },
    { rounds: 5,  label: '5 轮' },
    { rounds: 10, label: '10 轮（默认）' },
    { rounds: 20, label: '20 轮' },
] as const;
let historyRounds = 10;

const savedRoundsRaw = localStorage.getItem(HISTORY_STORAGE_KEY);
if (savedRoundsRaw !== null) {
    const savedRounds = Number(savedRoundsRaw);
    if (HISTORY_OPTIONS.some(o => o.rounds === savedRounds)) {
        historyRounds = savedRounds;
    }
}
// 顶栏记忆提示开关：默认显示，设置里切换后存 localStorage
const SHOW_MEMORY_KEY = 'terraria-show-memory';
let showMemoryIndicator = localStorage.getItem(SHOW_MEMORY_KEY) !== '0';
function applyMemoryVisibility() {
    memoryChipEl.style.display = showMemoryIndicator ? '' : 'none';
}
applyMemoryVisibility();

// 后端默认也是 10；这里把本地选择同步过去（0 会关掉记忆）
AssistantService.SetMaxHistoryRounds(historyRounds)
    .then(() => refreshMemoryIndicator())
    .catch(e => console.error('同步记忆轮数失败:', e));


// ===== 回答语言：目前只支持简体中文（zh）与英文（en），存 localStorage 并同步给后端 =====
// 中文模式要求整段回答纯中文不夹英文；英文模式整段英文。
const LANGUAGE_STORAGE_KEY = 'terraria-answer-language';
const LANGUAGE_OPTIONS = [
    { value: 'zh', label: '简体中文' },
    { value: 'en', label: 'English' },
] as const;
type AnswerLanguage = typeof LANGUAGE_OPTIONS[number]['value'];
let answerLanguage: AnswerLanguage = localStorage.getItem(LANGUAGE_STORAGE_KEY) === 'en' ? 'en' : 'zh';

function applyAnswerLanguage(lang: AnswerLanguage) {
    answerLanguage = lang;
    localStorage.setItem(LANGUAGE_STORAGE_KEY, lang);
    AssistantService.SetAnswerLanguage(lang)
        .then(effective => {
            answerLanguage = effective === 'en' ? 'en' : 'zh';
            localStorage.setItem(LANGUAGE_STORAGE_KEY, answerLanguage);
        })
        .catch(e => console.error('设置回答语言失败:', e));
}
AssistantService.SetAnswerLanguage(answerLanguage)
    .then(effective => {
        answerLanguage = effective === 'en' ? 'en' : 'zh';
        localStorage.setItem(LANGUAGE_STORAGE_KEY, answerLanguage);
    })
    .catch(e => console.error('同步回答语言失败:', e));


// ===== 游玩版本：可多选共存（vanilla 原版 / calamity 灾厄 / fargo 法狗）=====
// 严格按来源过滤：合成树与聊天只查已勾选版本的数据，未勾选版本的配方/材料/条目不混入。
// 用逗号分隔串承载组合（如 'vanilla,calamity,fargo'），旧的单值（如 'calamity'）照常兼容。
// 默认按灾厄（本助手主力场景），玩家可在设置面板勾选任意组合。
const PLAY_MODE_STORAGE_KEY = 'terraria-play-mode';
const PLAY_MODE_OPTIONS = [
    { value: 'vanilla', label: '原版' },
    { value: 'calamity', label: '灾厄' },
    { value: 'fargo', label: '法狗' },
] as const;
type PlayMode = string; // 逗号分隔的组合串
const PLAY_MODE_LABELS: Record<string, string> = { vanilla: '原版', calamity: '灾厄', fargo: '法狗' };

function normalizePlayModeValue(raw: string): PlayMode {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const token of String(raw || '').split(',')) {
        const t = token.trim().toLowerCase();
        const key = t === '原版' ? 'vanilla' : t === '灾厄' ? 'calamity' : (t === '法狗' || t === 'fargos' || t === "fargo's") ? 'fargo' : t;
        if (PLAY_MODE_LABELS[key] && !seen.has(key)) {
            seen.add(key);
            out.push(key);
        }
    }
    return out.length ? out.join(',') : 'calamity';
}

function playModeSet(mode: PlayMode = playMode): Set<string> {
    return new Set(String(mode || '').split(',').filter(Boolean));
}

function playModeLabel(mode: PlayMode = playMode): string {
    const order = ['vanilla', 'calamity', 'fargo'];
    const set = playModeSet(mode);
    const labels = order.filter(v => set.has(v)).map(v => PLAY_MODE_LABELS[v]);
    return labels.length ? labels.join('+') : '灾厄';
}

let playMode: PlayMode = normalizePlayModeValue(localStorage.getItem(PLAY_MODE_STORAGE_KEY) || 'calamity');

function applyPlayMode(mode: PlayMode) {
    playMode = normalizePlayModeValue(mode);
    localStorage.setItem(PLAY_MODE_STORAGE_KEY, playMode);
    AssistantService.SetPlayMode(playMode)
        .then(effective => {
            playMode = normalizePlayModeValue(effective);
            localStorage.setItem(PLAY_MODE_STORAGE_KEY, playMode);
        })
        .catch(e => console.error('设置游玩版本失败:', e));
}
AssistantService.SetPlayMode(playMode)
    .then(effective => {
        playMode = normalizePlayModeValue(effective);
        localStorage.setItem(PLAY_MODE_STORAGE_KEY, playMode);
    })
    .catch(e => console.error('同步游玩版本失败:', e));

// 游玩难度：普通 / 专家 / 大师，影响获取途径卡的掉率档位与获取建议
const PLAY_DIFFICULTY_STORAGE_KEY = 'terraria-play-difficulty';
const PLAY_DIFFICULTY_OPTIONS = [
    { value: 'normal', label: '普通' },
    { value: 'expert', label: '专家' },
    { value: 'master', label: '大师' },
] as const;
const PLAY_DIFFICULTY_LABELS: Record<string, string> = {
    normal: '普通', expert: '专家', master: '大师',
};

function normalizePlayDifficultyValue(raw: string): string {
    const t = String(raw || '').trim().toLowerCase();
    return PLAY_DIFFICULTY_LABELS[t] ? t : 'normal';
}

function playDifficultyLabel(d: string = playDifficulty): string {
    return PLAY_DIFFICULTY_LABELS[normalizePlayDifficultyValue(d)] || '普通';
}

let playDifficulty: string = normalizePlayDifficultyValue(localStorage.getItem(PLAY_DIFFICULTY_STORAGE_KEY) || 'normal');

function applyPlayDifficulty(d: string): Promise<string> {
    playDifficulty = normalizePlayDifficultyValue(d);
    localStorage.setItem(PLAY_DIFFICULTY_STORAGE_KEY, playDifficulty);
    return AssistantService.SetPlayDifficulty(playDifficulty)
        .then(effective => {
            playDifficulty = normalizePlayDifficultyValue(effective);
            localStorage.setItem(PLAY_DIFFICULTY_STORAGE_KEY, playDifficulty);
            return playDifficulty;
        })
        .catch(e => {
            console.error('设置游玩难度失败:', e);
            return playDifficulty;
        });
}
AssistantService.SetPlayDifficulty(playDifficulty)
    .then(effective => {
        playDifficulty = normalizePlayDifficultyValue(effective);
        localStorage.setItem(PLAY_DIFFICULTY_STORAGE_KEY, playDifficulty);
    })
    .catch(e => console.error('同步游玩难度失败:', e));


// 加载文字轮换表：1秒换一个
const LOADING_TEXTS = ['思考ing', '翻翻书ing', '查资料ing', '灵光一闪ing'];

// 兜底tip：数据库还没加载好时用（内容不带前缀，前缀由 appendTip 统一加）
const FALLBACK_TIPS = [
    '铜短剑是很多人的第一把武器，别看它弱，前期打怪下矿全靠它。',
    '点物品卡片可以直接跳到 wiki 看完整资料。',
    '问「铜锭能合成什么」也能查到，反向搜索没问题。',
    '按住 ↓ 能直接穿过平台，boss 战跑位很好用。',
];

// 启动时从数据库拉一次全量tip存内存（异步，几毫秒就好）
let allTips: string[] = [];
AssistantService.Tips()
    .then(tips => { allTips = tips ?? []; })  // Go 的 nil slice 会变成 null，兜底成空数组
    .catch(e => console.error('加载tip库失败:', e));

// 最近抽过的tip，避免短期内重复
const recentTips: string[] = [];

// 伪随机取一条：排除最近10条
function randomTip(): string {
    const pool = allTips.length > 0 ? allTips : FALLBACK_TIPS;
    let candidates = pool.filter(t => !recentTips.includes(t));
    if (candidates.length === 0) candidates = pool;  // 库太小就退回全量
    const tip = candidates[Math.floor(Math.random() * candidates.length)];
    recentTips.push(tip);
    if (recentTips.length > 10) recentTips.shift();  // 只留最近10条
    return tip;
}

// 随机取一条加载文字，避免和上一次相同
let lastLoadingText = '';
function randomLoadingText(): string {
    let candidates = LOADING_TEXTS.filter(t => t !== lastLoadingText);
    if (candidates.length === 0) candidates = LOADING_TEXTS;
    const text = candidates[Math.floor(Math.random() * candidates.length)];
    lastLoadingText = text;
    return text;
}

// 往消息列表追加一条消息：who 决定是用户还是助手
function appendElement(el: HTMLElement) {
    messagesEl.appendChild(el);
    messagesEl.scrollTop = messagesEl.scrollHeight; // 自动滚到底部
}

// ===== 对话记录：当前对话 + 左侧归档历史（历史只读，不进入后端记忆/检索） =====
type ChatMsg =
    | { kind: 'user'; text: string; image?: string }  // image: data URL 缩略图（可选）
    | { kind: 'bot'; text: string; items?: ItemCard[]; bosses?: BossCard[]; recognized?: ItemCard[] }
    | { kind: 'tip'; text: string }
    | { kind: 'sources'; urls: string[] }
    // 识图候选确认卡：resolved 记录玩家是否已点选，避免历史对话里重复触发
    | { kind: 'candidates'; hint: string; candidates: RecognitionCandidate[]; question: string; imageDesc: string; resolved?: boolean };

// 确认卡片被点选后，回调到这里发起第二段回答请求
type ConfirmHandler = (itemID: number, question: string, imageDesc: string) => void;
let confirmHandler: ConfirmHandler | null = null;

interface Conversation {
    id: string;
    title: string;
    createdAt: number;
    messages: ChatMsg[];
}

const CONV_STORAGE_KEY = 'terraria-conversations-v1';   // 仅供首次迁移，之后不再写
const MAX_ARCHIVED_CONVS = 30;
const INITIAL_VISIBLE = 20;   // 懒加载：首次只渲染最近 20 条
let activeConv: Conversation;
let archivedConvs: Conversation[] = [];
let viewingHistoryId: string | null = null;   // 非空=正在只读查看某条历史对话
let sending = false;                          // 是否正在等待回答
let visibleCount = INITIAL_VISIBLE;           // 当前展开的消息条数

function newConversation(): Conversation {
    return {
        id: Date.now().toString(36) + Math.random().toString(36).slice(2, 7),
        title: '新对话',
        createdAt: Date.now(),
        messages: [{ kind: 'bot', text: WELCOME_TEXT }],
    };
}

function convHasUserMsg(c: Conversation): boolean {
    return c.messages.some(m => m.kind === 'user');
}

function summarizeTitle(text: string): string {
    const t = text.replace(/\s+/g, ' ').trim();
    return t.length > 12 ? t.slice(0, 12) + '…' : t;
}

// 从磁盘读历史（后端 LoadHistory）；上次未关闭的活跃对话也归档成只读历史，本次从头开始。
// 首次升级：磁盘无文件但 localStorage 有旧数据时，读旧数据并回写磁盘完成迁移。
async function loadConversations() {
    let raw = '';
    try {
        raw = await AssistantService.LoadHistory();
    } catch (e) {
        console.warn('从磁盘读取历史失败:', e);
    }
    // 磁盘没有记录 → 尝试从旧 localStorage 迁移一次
    if (!raw) {
        try {
            raw = localStorage.getItem(CONV_STORAGE_KEY) ?? '';
            if (raw) console.info('磁盘无历史，从 localStorage 迁移旧记录');
        } catch (e) {
            console.warn('读取旧 localStorage 失败:', e);
        }
    }
    if (!raw) return;
    try {
        const data = JSON.parse(raw);
        const list: Conversation[] = Array.isArray(data?.history) ? data.history : [];
        const savedActive: Conversation | undefined = data?.active;
        if (savedActive && convHasUserMsg(savedActive) && !list.some(c => c.id === savedActive.id)) {
            list.push(savedActive);
        }
        archivedConvs = list.filter(c =>
            c && typeof c.id === 'string' && Array.isArray(c.messages) && convHasUserMsg(c));
        if (archivedConvs.length > MAX_ARCHIVED_CONVS) {
            archivedConvs = archivedConvs.slice(-MAX_ARCHIVED_CONVS);
        }
    } catch (e) {
        console.warn('解析历史对话失败:', e);
    }
}

// 存盘到磁盘（后端 SaveHistory）。保持同步签名，内部 fire-and-forget，
// 这样 recordMsg / 新对话等所有调用点都不用改成 async。
function persistConversations() {
    const payload = JSON.stringify({
        active: activeConv,
        history: archivedConvs.slice(-MAX_ARCHIVED_CONVS),
    });
    void AssistantService.SaveHistory(payload).catch(e => console.warn('保存历史对话失败:', e));
}

// 记录一条消息进当前对话并渲染（只在查看当前对话时调用）
function recordMsg(msg: ChatMsg) {
    activeConv.messages.push(msg);
    appendElement(renderMsg(msg));
    if (msg.kind === 'user' && activeConv.title === '新对话') {
        activeConv.title = summarizeTitle(msg.text);
        refreshSidebar();
    }
    persistConversations();
}

// 输入区与发送按钮状态：查看历史时只读、等待回答时禁用
function syncComposerState() {
    const viewing = viewingHistoryId !== null;
    questionEl.disabled = viewing;
    questionEl.placeholder = viewing ? '历史对话（只读），点左侧当前对话返回' : '例如：铜短剑（可粘贴截图）';
    sendBtn.disabled = sending || viewing;
    newChatBtn.disabled = sending;
    attachBtn.disabled = sending || viewing;
}

// 渲染左侧对话记录：当前对话始终在顶部，历史对话按时间倒序
function refreshSidebar() {
    sidebarListEl.replaceChildren();
    const entries: { conv: Conversation; active: boolean; isCurrent: boolean }[] = [
        { conv: activeConv, active: viewingHistoryId === null, isCurrent: true },
        ...archivedConvs.slice().reverse().map(c => ({
            conv: c, active: viewingHistoryId === c.id, isCurrent: false,
        })),
    ];
    for (const { conv, active, isCurrent } of entries) {
        const btn = document.createElement('button');
        btn.className = 'sidebar-item' + (active ? ' active' : '');
        const title = document.createElement('span');
        title.className = 'sidebar-item-title';
        title.textContent = isCurrent
            ? (convHasUserMsg(conv) ? conv.title : '当前对话')
            : conv.title;
        btn.appendChild(title);
        if (isCurrent) {
            const tag = document.createElement('span');
            tag.className = 'sidebar-item-tag';
            tag.textContent = '当前';
            btn.appendChild(tag);
        }
        btn.title = title.textContent;
        btn.addEventListener('click', () => {
            if (sending) return;
            if (isCurrent) {
                if (viewingHistoryId === null) return;
                viewingHistoryId = null;
            } else {
                viewingHistoryId = conv.id;
            }
            renderVisibleConversation();
        });
        // 归档对话右键删除（当前对话不可删，避免误删正在进行的聊天）
        if (!isCurrent) {
            btn.addEventListener('contextmenu', (e) => {
                e.preventDefault();
                if (sending) return;
                showContextMenu(e.clientX, e.clientY, [{
                    label: '删除这条对话',
                    danger: true,
                    run: async () => {
                        const ok = await showConfirm(
                            `确定删除「${conv.title}」？删除后无法恢复。`,
                            '删除对话', '删除');
                        if (!ok) return;
                        archivedConvs = archivedConvs.filter(c => c.id !== conv.id);
                        // 正在查看被删对话 → 回到当前对话
                        if (viewingHistoryId === conv.id) viewingHistoryId = null;
                        persistConversations();
                        renderVisibleConversation();
                        showToast('对话已删除');
                    },
                }]);
            });
        }
        sidebarListEl.appendChild(btn);
    }
}

let renderedConvId: string | null = null;   // 当前正在渲染的对话 id；切换对话时重置懒加载计数

// 当前显示的对话（当前对话 or 只读历史）
function currentViewedConv(): Conversation {
    return (viewingHistoryId ? archivedConvs.find(c => c.id === viewingHistoryId) : null) ?? activeConv;
}

// 加载更早消息：往前展开一批，并补偿滚动位置，避免视口跳到底部看不到刚加载的内容
function loadEarlier() {
    const conv = currentViewedConv();
    if (visibleCount >= conv.messages.length) return;
    const oldHeight = messagesEl.scrollHeight;
    visibleCount += INITIAL_VISIBLE;
    renderVisibleConversation();
    messagesEl.scrollTop = messagesEl.scrollHeight - oldHeight;
}

// 把当前显示的对话（当前对话 or 只读历史）重绘到消息区（懒加载：只渲染最近 visibleCount 条）
function renderVisibleConversation() {
    closeAllPopups();
    const historyConv = viewingHistoryId
        ? archivedConvs.find(c => c.id === viewingHistoryId) ?? null
        : null;
    if (viewingHistoryId && !historyConv) viewingHistoryId = null;

    messagesEl.replaceChildren();
    if (historyConv) {
        const banner = document.createElement('div');
        banner.className = 'history-banner';
        banner.textContent = '历史对话（只读）· 不参与当前对话的记忆与检索';
        messagesEl.appendChild(banner);
    }
    const conv = historyConv ?? activeConv;
    // 切换对话时重置展开条数；同一对话内加载更早则保留
    if (renderedConvId !== conv.id) {
        visibleCount = INITIAL_VISIBLE;
        renderedConvId = conv.id;
    }
    const msgs = conv.messages;
    const start = Math.max(0, msgs.length - visibleCount);
    if (start > 0) {
        const bar = document.createElement('button');
        bar.className = 'load-earlier-bar';
        bar.textContent = `加载更早消息（还有 ${start} 条）`;
        bar.addEventListener('click', loadEarlier);
        messagesEl.appendChild(bar);
    }
    for (let i = start; i < msgs.length; i++) {
        messagesEl.appendChild(renderMsg(msgs[i]));
    }
    messagesEl.scrollTop = messagesEl.scrollHeight;
    refreshSidebar();
    syncComposerState();
}

// ===== 物品悬浮信息框（支持合成关系多层嵌套）=====
// 交互：hover 样图弹出详情框；鼠标在触发样图上移动时该框跟随；不自动消失，
// 单击任意框外空白才关闭所有框。框内材料/产物可继续 hover 展开下一层：
//   材料链 down：只显示 ▼合成，层层向下
//   产物链 up  ：只显示 ▲用于合成，层层向上
import type { ItemDetail, DetailIngredient } from "../bindings/Terraria_helper";

type Dir = 'root' | 'down' | 'up';

interface PopupLayer {
    el: HTMLDivElement;
    id: number;
    dir: Dir;
    depth: number;
    source: HTMLElement;   // 触发本层的样图（正文小图 or 上层框内材料图）
}

const detailCache = new Map<number, ItemDetail>();
const layers: PopupLayer[] = [];   // 当前打开的框栈，按 depth 升序

function formatSell(copper: number): string {
    if (!copper) return '';
    const gold = Math.floor(copper / 10000);
    const silver = Math.floor((copper % 10000) / 100);
    const c = copper % 100;
    const parts: string[] = [];
    if (gold) parts.push(`${gold}金`);
    if (silver) parts.push(`${silver}银`);
    if (c) parts.push(`${c}铜`);
    return parts.join(' ');
}

// 框内嵌套物品：小图 + 名称，挂 hover 展开下一层（childDir 决定方向）
function renderNestedItem(di: DetailIngredient, childDir: 'down' | 'up', depth: number): HTMLElement {
    const span = document.createElement('span');
    span.className = 'popup-nested-item';
    if (di.ImageURL) {
        const im = document.createElement('img');
        im.src = di.ImageURL;
        im.alt = '';
        im.className = 'popup-nested-img';
        span.appendChild(im);
    }
    const label = document.createElement('span');
    label.textContent = (di.NameZH || `物品${di.ID}`) + (di.Count > 1 ? ` ×${di.Count}` : '');
    span.appendChild(label);

    span.addEventListener('mouseenter', (e) =>
        openPopup(di.ID, span, childDir, depth + 1, e.clientX, e.clientY));
    span.addEventListener('mousemove', (e) => {
        const layer = layers.find(l => l.source === span);
        if (layer) positionLayer(layer, e.clientX, e.clientY);
    });
    return span;
}

// 按方向渲染详情：root 两节都显示；down 只显示合成; up 只显示用于合成。
function renderDetail(d: ItemDetail, dir: Dir, depth: number): DocumentFragment {
    const frag = document.createDocumentFragment();

    const title = document.createElement('div');
    title.className = 'popup-title';
    title.textContent = d.NameZH || d.Name;
    frag.appendChild(title);

    // 动作条：有配方打开合成树；有合成/微光/掉落任一途径打开获取途径卡（独立大面板，不叠加 hover 层）
    if ((d.MadeFrom && d.MadeFrom.length) || d.HasSources) {
        const actions = document.createElement('div');
        actions.className = 'popup-actions';
        if (d.MadeFrom && d.MadeFrom.length) {
            const treeBtn = document.createElement('button');
            treeBtn.type = 'button';
            treeBtn.className = 'popup-craft-btn';
            treeBtn.textContent = '展开合成树 →';
            treeBtn.title = '打开合成树 / 材料规划面板';
            treeBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                closeAllPopups();
                openCraftPanel(d.ID);
            });
            actions.appendChild(treeBtn);
        }
        if (d.HasSources) {
            const srcBtn = document.createElement('button');
            srcBtn.type = 'button';
            srcBtn.className = 'popup-craft-btn popup-source-btn';
            srcBtn.textContent = '获取途径 →';
            srcBtn.title = '查看该物品的合成、微光嬗变与掉落来源';
            srcBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                closeAllPopups();
                openSourcesPanel(d.ID);
            });
            actions.appendChild(srcBtn);
        }
        frag.appendChild(actions);
    }

    const meta: string[] = [];
    if (d.Type) meta.push(d.Type);
    if (d.Stage) meta.push(d.Stage);
    if (meta.length) {
        const m = document.createElement('div');
        m.className = 'popup-meta';
        m.textContent = meta.join(' · ');
        frag.appendChild(m);
    }

    const stats: string[] = [];
    if (d.Damage > 0) stats.push(`伤害 ${d.Damage}`);
    if (d.Defense > 0) stats.push(`防御 ${d.Defense}`);
    if (d.Crit > 0) stats.push(`暴击 ${d.Crit}%`);
    if (d.Knockback > 0) stats.push(`击退 ${d.Knockback}`);
    if (d.UseTime > 0) stats.push(`用速 ${d.UseTime}`);
    if (d.Rare > 0) stats.push(`稀有度 ${d.Rare}`);
    const sellText = formatSell(d.Sell);
    if (sellText) stats.push(`售价 ${sellText}`);
    if (stats.length) {
        const s = document.createElement('div');
        s.className = 'popup-stats';
        s.textContent = stats.join('　');
        frag.appendChild(s);
    }

    if (d.Description) {
        const desc = document.createElement('div');
        desc.className = 'popup-desc';
        desc.textContent = d.Description;
        frag.appendChild(desc);
    }

    // ▼ 合成：root / down 显示；材料继续向下展开
    if (dir !== 'up' && d.MadeFrom && d.MadeFrom.length) {
        const head = document.createElement('div');
        head.className = 'popup-section-head';
        head.textContent = '▼ 合成';
        frag.appendChild(head);
        for (const rc of d.MadeFrom) {
            const row = document.createElement('div');
            row.className = 'popup-craft-row';
            if (rc.Station) {
                const st = document.createElement('span');
                st.className = 'popup-station';
                st.textContent = rc.Station;
                row.appendChild(st);
            }
            if (rc.Ingredients && rc.Ingredients.length) {
                const list = document.createElement('div');
                list.className = 'popup-ingredients';
                rc.Ingredients.forEach((ing, i) => {
                    if (i > 0) list.appendChild(document.createTextNode(' + '));
                    list.appendChild(renderNestedItem(ing, 'down', depth));
                });
                row.appendChild(list);
            }
            frag.appendChild(row);
        }
    }

    // ▲ 用于合成：root / up 显示；产物继续向上展开
    if (dir !== 'down' && d.UsedIn && d.UsedIn.length) {
        const head = document.createElement('div');
        head.className = 'popup-section-head';
        head.textContent = '▲ 用于合成';
        frag.appendChild(head);
        const list = document.createElement('div');
        list.className = 'popup-ingredients';
        d.UsedIn.forEach((p, i) => {
            if (i > 0) list.appendChild(document.createTextNode('　'));
            list.appendChild(renderNestedItem(p, 'up', depth));
        });
        frag.appendChild(list);
    }

    if (!stats.length && !d.Description &&
        !(d.MadeFrom && d.MadeFrom.length) && !(d.UsedIn && d.UsedIn.length)) {
        const empty = document.createElement('div');
        empty.className = 'popup-desc';
        empty.textContent = dir === 'down' ? '没有更下的合成配方了'
            : dir === 'up' ? '没有更上的合成了' : '暂无更多资料';
        frag.appendChild(empty);
    }
    return frag;
}

// 定位某一层：默认鼠标右下，贴边翻到另一侧
function positionLayer(layer: PopupLayer, x: number, y: number) {
    const pad = 14, w = layer.el.offsetWidth, h = layer.el.offsetHeight;
    let left = x + pad, top = y + pad;
    if (left + w > window.innerWidth - 8) left = x - w - pad;
    if (left < 8) left = 8;
    if (top + h > window.innerHeight - 8) top = y - h - pad;
    if (top < 8) top = 8;
    layer.el.style.left = left + 'px';
    layer.el.style.top = top + 'px';
}

// 关掉 depth >= 指定值的所有层（打开新层时，同层及更深的旧框先收掉）
function closePopupsFrom(depth: number) {
    while (layers.length && layers[layers.length - 1].depth >= depth) {
        layers.pop()!.el.remove();
    }
}
function closeAllPopups() { closePopupsFrom(0); hideSpriteZoom(); }

function renderLayer(layer: PopupLayer, d: ItemDetail) {
    layer.el.replaceChildren(renderDetail(d, layer.dir, layer.depth));
}

// 打开一层：source 是触发它的样图，dir 决定内容方向，depth 决定层级
function openPopup(id: number, source: HTMLElement, dir: Dir, depth: number, x: number, y: number) {
    closePopupsFrom(depth);
    const el = document.createElement('div');
    el.className = 'item-popup';
    el.style.zIndex = String(1950 + depth);   // 越深越靠上；高于冒险存档弹窗(1900)、低于确认框(2000)
    el.textContent = '载入中…';
    document.body.appendChild(el);
    const layer: PopupLayer = { el, id, dir, depth, source };
    layers.push(layer);
    positionLayer(layer, x, y);

    const cached = detailCache.get(id);
    if (cached) { renderLayer(layer, cached); positionLayer(layer, x, y); return; }

    AssistantService.GetItemDetail(id)
        .then(d => {
            if (!layers.includes(layer)) return;   // 已被关闭或替换，丢弃这次结果
            detailCache.set(id, d);
            renderLayer(layer, d);
            positionLayer(layer, x, y);
        })
        .catch(e => {
            if (layers.includes(layer)) el.textContent = '资料加载失败';
            console.error('GetItemDetail 失败:', e);
        });
}

// 单击：点在某层框内 → 回到该层（关掉它之后更深的所有框）；点在框外 → 全部关闭
document.addEventListener('click', (e) => {
    if (!layers.length) return;
    const t = e.target as Node;
    // 各层 DOM 是 body 下的兄弟节点，互不嵌套，find 只会命中点击所在那一层
    const hit = layers.find(l => l.el.contains(t));
    if (hit) {
        closePopupsFrom(hit.depth + 1);   // 保留该层，收掉它后面所有嵌套框
        return;
    }
    closeAllPopups();
});

// 给正文内联小图挂悬浮事件（根框，dir=root）
function bindPopup(img: HTMLElement, id: number) {
    img.addEventListener('mouseenter', (e) =>
        openPopup(id, img, 'root', 0, e.clientX, e.clientY));
    img.addEventListener('mousemove', (e) => {
        const layer = layers.find(l => l.depth === 0 && l.source === img);
        if (layer) positionLayer(layer, e.clientX, e.clientY);
    });
    // 不再挂 mouseleave：只有单击框外才消失
}


// Boss 样图区：挂在回答气泡底部，自动换行按行排（多列），比 16px 的物品内联图大
function buildBossGallery(bosses: BossCard[]): HTMLDivElement | null {
    const gallery = document.createElement('div');
    gallery.className = 'boss-gallery';
    for (const b of bosses) {
        if (!b.ImageURL) continue;
        const tile = document.createElement('a');
        tile.className = 'boss-tile';
        tile.href = b.SourceURL || '#';
        tile.target = '_blank';
        tile.rel = 'noopener noreferrer';
        const im = document.createElement('img');
        im.className = 'boss-img';
        im.src = b.ImageURL;
        im.alt = b.NameZH || b.Name || 'Boss';
        im.loading = 'lazy';
        im.onerror = () => { tile.remove(); if (!gallery.childElementCount) gallery.remove(); };
        const cap = document.createElement('span');
        cap.className = 'boss-name';
        cap.textContent = b.NameZH || b.Name || '';
        tile.append(im, cap);
        gallery.appendChild(tile);
    }
    return gallery.childElementCount ? gallery : null;
}

// 识图识别到的物品：挂在回答气泡底部，图标比正文内联图大；
// 悬停看物品详情框（可看配方、展开合成树），点击直接打开合成树面板。
function buildRecognizedItems(items: ItemCard[]): HTMLDivElement | null {
    const valid = items.filter(it => !!it.ImageURL);
    if (!valid.length) return null;
    const wrap = document.createElement('div');
    wrap.className = 'recognized-items';
    const head = document.createElement('div');
    head.className = 'recognized-head';
    head.textContent = '识别到的物品 · 悬停看详情，点击展开合成树';
    const gallery = document.createElement('div');
    gallery.className = 'recognized-gallery';
    for (const it of valid) {
        const tile = document.createElement('button');
        tile.type = 'button';
        tile.className = 'recognized-tile';
        tile.title = `${it.NameZH || it.Name || '物品'}：悬停看详情，点击打开合成树`;
        const im = document.createElement('img');
        im.className = 'recognized-img';
        im.src = it.ImageURL;
        im.alt = it.NameZH || it.Name || '物品';
        im.loading = 'lazy';
        im.onerror = () => {
            tile.remove();
            if (!gallery.childElementCount) wrap.remove();
        };
        const cap = document.createElement('span');
        cap.className = 'recognized-name';
        cap.textContent = it.NameZH || it.Name || '';
        tile.append(im, cap);
        bindPopup(tile, it.ID);
        tile.addEventListener('click', (e) => {
            e.stopPropagation();
            closeAllPopups();
            openCraftPanel(it.ID);
        });
        gallery.appendChild(tile);
    }
    wrap.append(head, gallery);
    return gallery.childElementCount ? wrap : null;
}

// 渲染助手回答：正文里匹配到物品名的，首次出现处内联一个小图（点图跳wiki）
// 识图候选确认卡：三通道识别出的物品，每个带样图 + 命中理由，点选后走第二段回答
function buildCandidatesEl(m: Extract<ChatMsg, { kind: 'candidates' }>): HTMLDivElement {
    const div = document.createElement('div');
    div.className = 'msg msg-bot recognition-card';
    const head = document.createElement('div');
    head.className = 'recognition-head';
    head.textContent = m.resolved ? '已确认物品' : '这是图里的哪个物品？';
    div.appendChild(head);

    const hint = document.createElement('div');
    hint.className = 'recognition-hint';
    hint.textContent = m.hint;
    div.appendChild(hint);

    if (m.candidates.length) {
        const grid = document.createElement('div');
        grid.className = 'recognition-grid';
        for (const c of m.candidates) {
            const tile = document.createElement('button');
            tile.className = 'recognition-tile';
            tile.type = 'button';
            tile.disabled = !!m.resolved;
            const im = document.createElement('img');
            im.className = 'recognition-img';
            im.src = c.ImageURL;
            im.alt = c.NameZH || c.Name;
            im.loading = 'lazy';
            tile.appendChild(im);
            const name = document.createElement('span');
            name.className = 'recognition-name';
            name.textContent = c.NameZH || c.Name;
            tile.appendChild(name);
            const reason = document.createElement('span');
            reason.className = 'recognition-reason';
            reason.textContent = `${c.Method} · ${c.Reason}`;
            tile.appendChild(reason);
            tile.addEventListener('click', () => {
                if (m.resolved || !confirmHandler) return;
                m.resolved = true;
                grid.querySelectorAll('button').forEach(b => (b as HTMLButtonElement).disabled = true);
                head.textContent = '已确认：' + (c.NameZH || c.Name);
                persistConversations();
                confirmHandler(c.ID, m.question, m.imageDesc);
            });
            grid.appendChild(tile);
        }
        div.appendChild(grid);
    }

    if (!m.resolved) {
        const none = document.createElement('button');
        none.className = 'recognition-none';
        none.type = 'button';
        none.textContent = '都不是 / 直接按图片提问';
        none.addEventListener('click', () => {
            if (m.resolved || !confirmHandler) return;
            m.resolved = true;
            div.querySelectorAll('button').forEach(b => (b as HTMLButtonElement).disabled = true);
            head.textContent = '按图片内容直接回答';
            persistConversations();
            confirmHandler(0, m.question, m.imageDesc);
        });
        div.appendChild(none);
    }
    return div;
}

function buildAnswerEl(text: string, items: ItemCard[], bosses: BossCard[] = [], recognized: ItemCard[] = []): HTMLDivElement {
    const div = document.createElement('div');
    div.className = 'msg msg-bot';

    type Hit = { index: number; end: number; img: string; url: string; id: number; len: number };
    const hits: Hit[] = [];
    for (const it of items) {
        if (!it.ImageURL) continue;
        const names = [it.NameZH, it.Name].filter((n): n is string => !!n && n.length >= 2);
        for (const n of names) {
            let from = 0;
            while (true) {
                const idx = text.indexOf(n, from);
                if (idx < 0) break;
                hits.push({ index: idx, end: idx + n.length, img: it.ImageURL, url: it.SourceURL, id: it.ID, len: n.length });
                from = idx + n.length;
            }
        }
    }
    // 同一起点优先长名（「真断钢剑」胜过「断钢剑」），再按位置排序并跳过重叠区间
    hits.sort((a, b) => a.index - b.index || b.len - a.len || b.id - a.id);
    const picked: Hit[] = [];
    let lastEnd = 0;
    for (const h of hits) {
        if (h.index < lastEnd) continue;
        picked.push(h);
        lastEnd = h.end;
    }

    let cursor = 0;
    for (const h of picked) {
        div.appendChild(document.createTextNode(text.slice(cursor, h.end)));
        const link = document.createElement('a');
        link.href = h.url;
        link.target = '_blank';
        const im = document.createElement('img');
        im.className = 'inline-item-img';
        im.src = h.img;
        im.alt = '物品图标';
        bindPopup(im, h.id);   // hover 显示详情框（ID 来自后端 ItemCard）
        link.appendChild(im);
        div.appendChild(link);
        cursor = h.end;
    }
    div.appendChild(document.createTextNode(text.slice(cursor)));
    const recognizedEl = buildRecognizedItems(recognized);
    if (recognizedEl) div.appendChild(recognizedEl);
    const gallery = buildBossGallery(bosses);
    if (gallery) div.appendChild(gallery);
    return div;
}


// 显示小tip：小而圆滑的气泡，永久留在对话框
function buildTipEl(text: string): HTMLDivElement {
    const div = document.createElement('div');
    div.className = 'msg msg-tip';
    div.textContent = '小tip：' + text;
    return div;
}

// 显示溯源链接：告诉玩家这条回答的数据来自哪里
function buildSourcesEl(sources: string[]): HTMLDivElement {
    const box = document.createElement('div');
    box.className = 'sources';

    const label = document.createElement('span');
    label.textContent = '数据来源：';
    box.appendChild(label);

    sources.forEach((url, i) => {
        const link = document.createElement('a');
        link.href = url;
        link.target = '_blank';
        // 从 URL 里取最后一段当显示文字，比如 Copper_Shortsword
        link.textContent = decodeURIComponent(url.split('/').pop() || 'wiki');
        if (i < sources.length - 1) box.appendChild(document.createTextNode(' · '));
        box.appendChild(link);
    });
    return box;
}

// 按消息类型还原成 DOM（当前对话与历史回看共用）
// 给一条 bot 回答挂右键菜单：复制全文 / 删除这条。
// 用对象引用 m 定位，当前对话和历史对话都能删（历史对话删后写回磁盘）。
function attachAnswerContextMenu(el: HTMLElement, m: Extract<ChatMsg, { kind: 'bot' }>) {
    el.addEventListener('contextmenu', (e) => {
        e.preventDefault();
        showContextMenu(e.clientX, e.clientY, [
            {
                label: '复制全文',
                run: async () => {
                    const ok = await copyText(m.text);
                    showToast(ok ? '已复制到剪贴板' : '复制失败');
                },
            },
            {
                label: '删除这条回答',
                danger: true,
                run: async () => {
                    const ok = await showConfirm(
                        '确定删除这条回答？删除后无法恢复。',
                        '删除回答', '删除');
                    if (!ok) return;
                    const conv = currentViewedConv();
                    const idx = conv.messages.indexOf(m);
                    if (idx < 0) return;
                    conv.messages.splice(idx, 1);
                    persistConversations();
                    renderVisibleConversation();
                    showToast('回答已删除');
                },
            },
        ]);
    });
}

// 给用户消息挂右键菜单：复制文字 / 查看大图 / 复制图片（玩家自己的内容也能单独复制）
function attachUserContextMenu(el: HTMLElement, m: Extract<ChatMsg, { kind: 'user' }>) {
    el.addEventListener('contextmenu', (e) => {
        e.preventDefault();
        const actions: MenuAction[] = [];
        if (m.text) {
            actions.push({
                label: '复制文字',
                run: async () => {
                    const ok = await copyText(m.text);
                    showToast(ok ? '已复制到剪贴板' : '复制失败');
                },
            });
        }
        if (m.image) {
            const img = m.image;
            actions.push({ label: '查看大图', run: () => openImageViewer(img, '上传的图片') });
            actions.push({
                label: '复制图片',
                run: async () => {
                    const ok = await copyImage(img);
                    showToast(ok ? '图片已复制到剪贴板' : '复制图片失败，可先打开大图再试');
                },
            });
        }
        if (actions.length) showContextMenu(e.clientX, e.clientY, actions);
    });
}

function renderMsg(m: ChatMsg): HTMLElement {
    switch (m.kind) {
        case 'user': {
            const div = document.createElement('div');
            div.className = 'msg msg-user';
            if (m.image) {
                const imageSrc = m.image;
                const img = document.createElement('img');
                img.className = 'msg-user-image';
                img.src = imageSrc;
                img.alt = '用户上传的图片';
                img.title = '点击查看大图（右键可复制图片）';
                img.addEventListener('click', (e) => {
                    e.stopPropagation();
                    openImageViewer(imageSrc, '上传的图片');
                });
                div.appendChild(img);
            }
            if (m.text) {
                const span = document.createElement('span');
                span.textContent = m.text;
                div.appendChild(span);
            }
            attachUserContextMenu(div, m);
            return div;
        }
        case 'bot': {
            const hasExtra = (m.items && m.items.length) || (m.bosses && m.bosses.length) || (m.recognized && m.recognized.length);
            const el = hasExtra
                ? buildAnswerEl(m.text, m.items ?? [], m.bosses ?? [], m.recognized ?? [])
                : (() => {
                    const div = document.createElement('div');
                    div.className = 'msg msg-bot';
                    div.textContent = m.text;
                    return div;
                })();
            attachAnswerContextMenu(el, m);
            return el;
        }
        case 'tip':
            return buildTipEl(m.text);
        case 'sources':
            return buildSourcesEl(m.urls);
        case 'candidates':
            return buildCandidatesEl(m);
    }
}


// 加载气泡：文字1秒一变，省略号0.4秒循环；小tip只在第一次切换时蹦一条。
// setStatus：后端推送查库进度时，把文字换成该进度并停止随机轮播（转圈+省略号动画保留）。
function appendLoading(onTip: (text: string) => void): { div: HTMLDivElement; stop: () => void; setStatus: (text: string) => void } {
    const div = document.createElement('div');
    div.className = 'msg msg-bot msg-loading';

    const spinner = document.createElement('span');
    spinner.className = 'spinner';

    const textSpan = document.createElement('span');
    textSpan.textContent = randomLoadingText();

    const dots = document.createElement('span');
    dots.textContent = '.';

    div.append(spinner, textSpan, dots);
    messagesEl.appendChild(div);
    messagesEl.scrollTop = messagesEl.scrollHeight;

    // 省略号：0.4秒 . → .. → ... 循环
    let dotCount = 1;
    const dotsTimer = setInterval(() => {
        dotCount = dotCount % 3 + 1;
        dots.textContent = '.'.repeat(dotCount);
    }, 400);

    // 文字：1秒换一个（随机加载文案）
    let textTimer: ReturnType<typeof setInterval> | null = setInterval(() => {
        textSpan.textContent = randomLoadingText();
    }, 1000);

    // 小tip：加载满 1 秒蹦一条。独立计时——进度文字到达会停掉随机轮播，
    // 但不能连带把 tip 吞掉（之前共用 textTimer，setStatus 一清就再也不出 tip）。
    const tipTimer = setTimeout(() => {
        onTip(randomTip());
    }, 1000);

    return {
        div,
        // 收到真实进度：固定显示这一行，不再随机轮播
        setStatus: (text: string) => {
            if (textTimer !== null) {
                clearInterval(textTimer);
                textTimer = null;
            }
            textSpan.textContent = text;
        },
        stop: () => {
            clearInterval(dotsTimer);
            clearTimeout(tipTimer);
            if (textTimer !== null) {
                clearInterval(textTimer);
                textTimer = null;
            }
        },
    };
}




// ===== 图片上传：粘贴 Ctrl+V / 点按钮选文件 / 拖拽进窗口 三种方式 =====

const MAX_IMAGE_EDGE = 1600;   // 缩放到最长边，控制 base64 体积
const JPEG_QUALITY = 0.82;

// 把 File 读成压缩后的 base64 + mime。用 canvas 缩放，避免整张截图几百 KB~几 MB 撑爆请求。
function fileToCompressedBase64(file: File): Promise<{ base64: string; mime: string }> {
    return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onerror = () => reject(new Error('读取图片失败'));
        reader.onload = () => {
            const img = new Image();
            img.onerror = () => reject(new Error('图片解码失败'));
            img.onload = () => {
                const scale = Math.min(1, MAX_IMAGE_EDGE / Math.max(img.width, img.height));
                const w = Math.max(1, Math.round(img.width * scale));
                const h = Math.max(1, Math.round(img.height * scale));
                const canvas = document.createElement('canvas');
                canvas.width = w;
                canvas.height = h;
                const ctx = canvas.getContext('2d')!;
                // PNG 透明底才保留 PNG；否则统一转 JPEG，体积更小
                const usePng = file.type === 'image/png';
                ctx.fillStyle = usePng ? 'transparent' : '#ffffff';
                if (!usePng) ctx.fillRect(0, 0, w, h);
                ctx.drawImage(img, 0, 0, w, h);
                const mime = usePng ? 'image/png' : 'image/jpeg';
                const dataURL = canvas.toDataURL(mime, JPEG_QUALITY);
                resolve({ base64: dataURL.split(',')[1], mime });
            };
            img.src = reader.result as string;
        };
        reader.readAsDataURL(file);
    });
}

// 显示预览 + 记录待发送图片（isOriginal=true 表示这是刚上传的完整原图，存一份供裁剪）
function setPendingImage(pic: { base64: string; mime: string }, name: string, isOriginal = false) {
    pendingImage = pic;
    if (isOriginal) cropSource = pic;
    attachThumbEl.src = `data:${pic.mime};base64,${pic.base64}`;
    attachNameEl.textContent = name;
    attachPreviewEl.hidden = false;
    syncComposerState();
}

function clearPendingImage() {
    pendingImage = null;
    cropSource = null;
    cropImgEl = null;
    cropRect = null;
    attachPreviewEl.hidden = true;
    attachThumbEl.removeAttribute('src');
    imageFileEl.value = '';
    syncComposerState();
}

// 统一入口：接收一个 File，压缩并显示
async function acceptImageFile(file: File | undefined) {
    if (!file) return;
    if (!file.type.startsWith('image/')) {
        recordMsg({ kind: 'bot', text: '只支持图片文件（png/jpg/gif 等）。' });
        return;
    }
    try {
        const pic = await fileToCompressedBase64(file);
        setPendingImage(pic, file.name || '图片', true);
    } catch (e) {
        recordMsg({ kind: 'bot', text: '图片处理失败：' + e });
    }
}

attachBtn.addEventListener('click', () => imageFileEl.click());
imageFileEl.addEventListener('change', () => acceptImageFile(imageFileEl.files?.[0]));
attachRemoveEl.addEventListener('click', clearPendingImage);

// 待发送预览图：点击查看大图，右键可复制图片
attachThumbEl.addEventListener('click', () => {
    if (!pendingImage) return;
    const src = `data:${pendingImage.mime};base64,${pendingImage.base64}`;
    openImageViewer(src, attachNameEl.textContent || '待发送图片');
});
attachThumbEl.addEventListener('contextmenu', (e) => {
    if (!pendingImage) return;
    e.preventDefault();
    const src = `data:${pendingImage.mime};base64,${pendingImage.base64}`;
    showContextMenu(e.clientX, e.clientY, [
        { label: '查看大图', run: () => openImageViewer(src, attachNameEl.textContent || '待发送图片') },
        {
            label: '复制图片',
            run: async () => {
                const ok = await copyImage(src);
                showToast(ok ? '图片已复制到剪贴板' : '复制图片失败，请重试');
            },
        },
    ]);
});

// Wails 原生文件拖放（main.go 开启 EnableFileDrop 后读好图片再推过来）：
// 转成 File 复用压缩/预览/框选放大流程，避免浏览器直接读本地路径受限。
interface DroppedImagePayload { name?: string; mime?: string; base64?: string; error?: string }
Events.On('image:file-dropped', (ev: { data: DroppedImagePayload }) => {
    const d = ev.data;
    if (!d) return;
    if (d.error) {
        recordMsg({ kind: 'bot', text: d.error });
        return;
    }
    if (!d.base64 || !d.mime) return;
    if (sending) {
        showToast('小助手正在回答，请稍后再拖入图片');
        return;
    }
    if (viewingHistoryId !== null) {
        showToast('历史对话只读，请先点左侧当前对话');
        return;
    }
    const mime = d.mime;
    fetch(`data:${mime};base64,${d.base64}`)
        .then(r => r.blob())
        .then(blob => acceptImageFile(new File([blob], d.name || '图片', { type: mime })))
        .catch(e => {
            console.error('读取拖入图片失败:', e);
            recordMsg({ kind: 'bot', text: '读取拖入的图片失败，请换一张试试。' });
        });
});

// 粘贴：输入框里 Ctrl+V 贴截图
questionEl.addEventListener('paste', (e: ClipboardEvent) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    for (let i = 0; i < items.length; i++) {
        const item = items[i];
        if (item.type.startsWith('image/')) {
            e.preventDefault();
            const file = item.getAsFile();
            if (file) acceptImageFile(file);
            return;
        }
    }
});

// 拖拽：图片拖到窗口任意位置（浏览器预览时走这里；Wails 窗口已由原生拖放接管，避免重复上传）
window.addEventListener('dragover', (e) => {
    if (e.dataTransfer?.types?.includes('Files')) e.preventDefault();
});
window.addEventListener('drop', (e) => {
    const file = e.dataTransfer?.files?.[0];
    if (!file) return;
    e.preventDefault();
    const wailsFlags = (window as any)._wails?.flags;
    if (wailsFlags && wailsFlags.enableFileDrop === true) return;
    if (sending) {
        showToast('小助手正在回答，请稍后再拖入图片');
        return;
    }
    if (viewingHistoryId !== null) {
        showToast('历史对话只读，请先点左侧当前对话');
        return;
    }
    acceptImageFile(file);
});


// ===== 框选放大：在完整原图上拖拽框选小字区域，放大后替换待发送图 =====
const CROP_DISPLAY_MAX = 720;   // 模态框里图片最大显示边长
const CROP_OUTPUT_EDGE = 2048;  // 裁剪后放大到的最长边（给视觉模型更多像素读小字）

function redrawCropCanvas() {
    if (!cropImgEl) return;
    const canvas = cropCanvasEl;
    const ctx = canvas.getContext('2d')!;
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    // 原图按比例铺满 canvas（canvas.width/height 已在 openCropper 里按显示尺寸设好）
    ctx.drawImage(cropImgEl, 0, 0, canvas.width, canvas.height);
    if (cropRect && cropRect.w > 0 && cropRect.h > 0) {
        ctx.strokeStyle = '#e8c35a';
        ctx.lineWidth = 2;
        ctx.strokeRect(cropRect.x, cropRect.y, cropRect.w, cropRect.h);
        // 半透明遮罩盖住选区外，突出框选区域
        ctx.fillStyle = 'rgba(0,0,0,0.45)';
        ctx.fillRect(0, 0, canvas.width, cropRect.y);
        ctx.fillRect(0, cropRect.y + cropRect.h, canvas.width, canvas.height - cropRect.y - cropRect.h);
        ctx.fillRect(0, cropRect.y, cropRect.x, cropRect.h);
        ctx.fillRect(cropRect.x + cropRect.w, cropRect.y, canvas.width - cropRect.x - cropRect.w, cropRect.h);
    }
}

// canvas 上的鼠标坐标 → canvas 像素坐标（考虑 CSS 显示尺寸与 canvas 实际尺寸的差异）
function cropPointerPos(e: MouseEvent): { x: number; y: number } {
    const rect = cropCanvasEl.getBoundingClientRect();
    return {
        x: (e.clientX - rect.left) / rect.width * cropCanvasEl.width,
        y: (e.clientY - rect.top) / rect.height * cropCanvasEl.height,
    };
}

function openCropper() {
    if (!cropSource) return;
    const img = new Image();
    img.onload = () => {
        cropImgEl = img;
        cropRect = null;
        // 按显示上限缩放 canvas，保持原图比例
        const scale = Math.min(1, CROP_DISPLAY_MAX / Math.max(img.width, img.height));
        cropCanvasEl.width = Math.max(1, Math.round(img.width * scale));
        cropCanvasEl.height = Math.max(1, Math.round(img.height * scale));
        cropOverlayEl.hidden = false;
        redrawCropCanvas();
    };
    img.src = `data:${cropSource.mime};base64,${cropSource.base64}`;
}

function closeCropper() {
    cropOverlayEl.hidden = true;
    cropDragStart = null;
}

attachCropEl.addEventListener('click', openCropper);
cropCancelEl.addEventListener('click', closeCropper);
cropResetEl.addEventListener('click', () => { cropRect = null; redrawCropCanvas(); });

cropCanvasEl.addEventListener('mousedown', (e) => {
    const p = cropPointerPos(e);
    cropDragStart = p;
    cropRect = { x: p.x, y: p.y, w: 0, h: 0 };
});
window.addEventListener('mousemove', (e) => {
    if (!cropDragStart || cropOverlayEl.hidden) return;
    const p = cropPointerPos(e);
    const x = Math.min(cropDragStart.x, p.x);
    const y = Math.min(cropDragStart.y, p.y);
    cropRect = { x, y, w: Math.abs(p.x - cropDragStart.x), h: Math.abs(p.y - cropDragStart.y) };
    redrawCropCanvas();
});
window.addEventListener('mouseup', () => {
    if (cropDragStart) {
        cropDragStart = null;
        // 太小视为无效框，清掉
        if (cropRect && (cropRect.w < 8 || cropRect.h < 8)) cropRect = null;
        redrawCropCanvas();
    }
});

cropConfirmEl.addEventListener('click', () => {
    if (!cropImgEl || !cropSource) { closeCropper(); return; }
    if (!cropRect || cropRect.w < 8 || cropRect.h < 8) {
        recordMsg({ kind: 'bot', text: '请先拖拽框住一块区域，或点「取消」使用整张图。' });
        return;
    }
    // 选区从 canvas 显示坐标映射回原图坐标
    const sx = cropRect.x / cropCanvasEl.width * cropImgEl.width;
    const sy = cropRect.y / cropCanvasEl.height * cropImgEl.height;
    const sw = cropRect.w / cropCanvasEl.width * cropImgEl.width;
    const sh = cropRect.h / cropCanvasEl.height * cropImgEl.height;
    // 放大到 CROP_OUTPUT_EDGE（不缩小已够大的区域，只放大小的）
    const up = Math.max(1, CROP_OUTPUT_EDGE / Math.max(sw, sh));
    const outW = Math.round(sw * up);
    const outH = Math.round(sh * up);
    const out = document.createElement('canvas');
    out.width = outW;
    out.height = outH;
    const ctx = out.getContext('2d')!;
    ctx.imageSmoothingEnabled = true;
    ctx.imageSmoothingQuality = 'high';
    ctx.drawImage(cropImgEl, sx, sy, sw, sh, 0, 0, outW, outH);
    // 小字场景用 PNG 保真，避免 JPEG 二次压缩糊掉像素字
    const dataURL = out.toDataURL('image/png');
    setPendingImage({ base64: dataURL.split(',')[1], mime: 'image/png' }, '框选放大图');
    closeCropper();
});


// 执行一段回答请求：复用流式事件监听 + 加载气泡 + 结果重绘。
// invoke 由调用方决定走纯文本 / 确认后回答，请求 id 由本函数生成并透传。
async function runAnswer(question: string, memQ: string, invoke: (requestID: string) => Promise<AnswerDTO>): Promise<void> {
    const loading = appendLoading(tip => recordMsg({ kind: 'tip', text: tip }));
    const requestID = `q${Date.now()}-${++streamReqSeq}`;
    // 用对象持有引用：TS 控制流不知道事件回调会异步修改局部变量，直接 let 会被收窄成 never
    const streamBox: { div: HTMLDivElement | null } = { div: null };
    const offStatus = Events.On('answer:status', (ev: { data: StreamChunkData }) => {
        const d = ev.data;
        if (!d || d.id !== requestID || !d.text) return;
        if (streamBox.div) return;   // 回答已开始流式，不再回头改进度行
        loading.setStatus(d.text);
        messagesEl.scrollTop = messagesEl.scrollHeight;
    });
    const offChunk = Events.On('answer:chunk', (ev: { data: StreamChunkData }) => {
        const d = ev.data;
        if (!d || d.id !== requestID || !d.text) return;
        if (!streamBox.div) {
            loading.stop();
            loading.div.remove();
            streamBox.div = document.createElement('div');
            streamBox.div.className = 'msg msg-bot';
            messagesEl.appendChild(streamBox.div);
        }
        streamBox.div.appendChild(document.createTextNode(d.text));
        messagesEl.scrollTop = messagesEl.scrollHeight;
    });

    try {
        const ans = await invoke(requestID);
        loading.stop();
        loading.div.remove();
        if (streamBox.div) streamBox.div.remove();
        recordMsg({ kind: 'bot', text: ans.Text, items: ans.Items ?? [], bosses: ans.Bosses ?? [], recognized: ans.Recognized ?? [] });
        if (ans.Sources && ans.Sources.length > 0) recordMsg({ kind: 'sources', urls: ans.Sources });
    } catch (err) {
        loading.stop();
        loading.div.remove();
        if (streamBox.div) streamBox.div.remove();
        recordMsg({ kind: 'bot', text: '出错了：' + err });
        console.error(err);
    } finally {
        offStatus();
        offChunk();
        sending = false;
        syncComposerState();
        refreshMemoryIndicator();
    }
}

// 候选卡被点选后的回调：以确认的物品为准走第二段回答。
// sending 在此置位，runAnswer 的 finally 负责复位，中间不让用户重复发送。
confirmHandler = (itemID, question, imageDesc) => {
    if (sending || viewingHistoryId !== null) return;
    sending = true;
    syncComposerState();
    const memQ = question || '[图片提问] 已确认物品';
    void runAnswer(question, memQ, rid => AssistantService.AskWithConfirmedItem(itemID, question, imageDesc, rid));
};

async function send() {
    if (sending || viewingHistoryId !== null) return;
    const question = questionEl.value.trim();
    const hasImage = pendingImage !== null;
    if (!question && !hasImage) return;   // 文字和图片至少一个

    sending = true;
    questionEl.value = '';

    // 记录用户消息：带上图片缩略图（用于气泡展示），随后清空待发送图片
    const pic = pendingImage;
    const imageDataURL = pic ? `data:${pic.mime};base64,${pic.base64}` : undefined;
    recordMsg({ kind: 'user', text: question, image: imageDataURL });
    clearPendingImage();
    syncComposerState();

    // 无图：走原纯文本入口
    if (!pic) {
        await runAnswer(question, question, rid => AssistantService.Ask(question, rid));
        return;
    }

    // 有图：第一段只识别候选，不直接生成回答
    const loading = appendLoading(tip => recordMsg({ kind: 'tip', text: tip }));
    loading.setStatus('正在识别图片内容');
    try {
        const rec: RecognitionDTO = await AssistantService.RecognizeCandidates(question, pic.base64, pic.mime);
        loading.stop();
        loading.div.remove();
        if (rec.NeedConfirm && rec.Candidates && rec.Candidates.length > 0) {
            // 弹候选确认卡，等待玩家点选（sending 复位，由 confirmHandler 接管第二段）
            recordMsg({ kind: 'candidates', hint: rec.Hint, candidates: rec.Candidates, question, imageDesc: rec.Desc, resolved: false });
            sending = false;
            syncComposerState();
            return;
        }
        // 没认出物品：把提示作为小 tip 留下，直接用图片描述兜底回答（不重复调视觉模型）
        if (rec.Hint) recordMsg({ kind: 'tip', text: rec.Hint });
        sending = true;
        syncComposerState();
        await runAnswer(question, question || '[图片提问]', rid =>
            AssistantService.AskWithConfirmedItem(0, question, rec.Desc, rid));
    } catch (err) {
        loading.stop();
        loading.div.remove();
        recordMsg({ kind: 'bot', text: '识图失败：' + err });
        console.error(err);
        sending = false;
        syncComposerState();
    }
}


// 自定义确认框：和聊天窗同一套像素风，替代 window.confirm 的原生深色弹窗
// 返回用户是否点了「确定」；Esc 或点遮罩空白也视为取消。
function showConfirm(message: string, titleText = '新对话', okText = '确定'): Promise<boolean> {
    return new Promise(resolve => {
        const overlay = document.createElement('div');
        overlay.className = 'modal-overlay';

        const dialog = document.createElement('div');
        dialog.className = 'confirm-dialog';
        dialog.setAttribute('role', 'dialog');
        dialog.setAttribute('aria-modal', 'true');

        const title = document.createElement('div');
        title.className = 'confirm-title';
        title.textContent = titleText;

        const text = document.createElement('div');
        text.className = 'confirm-text';
        text.textContent = message;

        const actions = document.createElement('div');
        actions.className = 'confirm-actions';

        const cancelBtn = document.createElement('button');
        cancelBtn.className = 'dialog-btn';
        cancelBtn.textContent = '取消';

        const okBtn = document.createElement('button');
        okBtn.className = 'dialog-btn dialog-btn-primary';
        okBtn.textContent = okText;

        actions.append(cancelBtn, okBtn);
        dialog.append(title, text, actions);
        overlay.appendChild(dialog);
        document.body.appendChild(overlay);

        const close = (result: boolean) => {
            document.removeEventListener('keydown', onKey);
            overlay.remove();
            resolve(result);
        };
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                e.preventDefault();
                close(false);
            }
        };

        cancelBtn.addEventListener('click', () => close(false));
        okBtn.addEventListener('click', () => close(true));
        overlay.addEventListener('click', (e) => {
            if (e.target === overlay) close(false);   // 点遮罩空白取消
        });
        document.addEventListener('keydown', onKey);
        okBtn.focus();                                // 回车即确定
    });
}


// ===== 通用右键菜单 =====
interface MenuAction {
    label: string;
    danger?: boolean;          // 危险操作用红色文字
    run: () => void | Promise<void>;
}

let contextMenuEl: HTMLDivElement | null = null;

function closeContextMenu() {
    if (contextMenuEl) {
        contextMenuEl.remove();
        contextMenuEl = null;
    }
}

// 在鼠标位置弹出菜单；贴边翻转避免超出窗口
function showContextMenu(x: number, y: number, actions: MenuAction[]) {
    closeContextMenu();
    const menu = document.createElement('div');
    menu.className = 'context-menu';
    for (const action of actions) {
        const btn = document.createElement('button');
        btn.className = 'context-menu-item' + (action.danger ? ' danger' : '');
        btn.textContent = action.label;
        btn.addEventListener('click', () => {
            closeContextMenu();
            void action.run();
        });
        menu.appendChild(btn);
    }
    document.body.appendChild(menu);
    contextMenuEl = menu;
    // 先挂到 DOM 才能量到实际尺寸，再做贴边翻转
    const rect = menu.getBoundingClientRect();
    const left = x + rect.width > window.innerWidth ? Math.max(0, x - rect.width) : x;
    const top = y + rect.height > window.innerHeight ? Math.max(0, y - rect.height) : y;
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
}

// 点空白 / Esc / 滚动时关闭菜单
document.addEventListener('click', (e) => {
    if (contextMenuEl && !contextMenuEl.contains(e.target as Node)) closeContextMenu();
});
document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') closeContextMenu();
});
messagesEl.addEventListener('scroll', closeContextMenu);
sidebarListEl.addEventListener('scroll', closeContextMenu);

// 复制文本到剪贴板：优先用 navigator.clipboard，Wails WebView 里不可用时回退 execCommand
async function copyText(text: string): Promise<boolean> {
    try {
        if (navigator.clipboard?.writeText) {
            await navigator.clipboard.writeText(text);
            return true;
        }
    } catch (_) { /* 回退到 execCommand */ }
    try {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        const ok = document.execCommand('copy');
        ta.remove();
        return ok;
    } catch (_) {
        return false;
    }
}

// 轻量提示条（复制成功/失败等），2 秒后自动淡出
let toastEl: HTMLDivElement | null = null;
let toastTimer: number | undefined;
function showToast(text: string) {
    if (!toastEl) {
        toastEl = document.createElement('div');
        toastEl.className = 'toast';
        document.body.appendChild(toastEl);
    }
    toastEl.textContent = text;
    toastEl.classList.add('show');
    if (toastTimer !== undefined) clearTimeout(toastTimer);
    toastTimer = window.setTimeout(() => toastEl?.classList.remove('show'), 2000);
}

// 后台检查到新数据时轻提示，详细操作在「设置 → 数据与更新」里
Events.On('update:available', (ev: { data: UpdateInfoDTO }) => {
    const d = ev.data;
    if (d && d.HasDataUpdate) {
        showToast(`发现新数据版本 ${d.LatestDataVersion}，可在设置 → 数据与更新中下载`);
    }
});


// ===== 图片查看器与复制：上传预览图、已发送图片都能点击放大查看 / 单独复制 =====
let imageViewerEl: HTMLDivElement | null = null;
let imageViewerImgEl: HTMLImageElement | null = null;
let imageViewerNameEl: HTMLSpanElement | null = null;
let imageViewerSrc = '';

function closeImageViewer() {
    if (imageViewerEl) imageViewerEl.hidden = true;
    imageViewerSrc = '';
}

// 打开图片查看器：传入图片 data URL（或普通 URL）和显示名称，同一时间只保留一个大图窗
function openImageViewer(src: string, name = '图片') {
    if (!src) return;
    closeContextMenu();
    if (!imageViewerEl) {
        const overlay = document.createElement('div');
        overlay.className = 'image-viewer-overlay';
        overlay.hidden = true;
        overlay.setAttribute('role', 'dialog');
        overlay.setAttribute('aria-label', '查看图片');
        overlay.addEventListener('click', (e) => {
            if (e.target === overlay) closeImageViewer();
        });

        const dialog = document.createElement('div');
        dialog.className = 'image-viewer-dialog';

        const head = document.createElement('div');
        head.className = 'image-viewer-head';
        const title = document.createElement('span');
        title.className = 'image-viewer-title';
        const closeBtn = document.createElement('button');
        closeBtn.className = 'image-viewer-close';
        closeBtn.textContent = '×';
        closeBtn.title = '关闭（Esc）';
        closeBtn.setAttribute('aria-label', '关闭');
        closeBtn.addEventListener('click', closeImageViewer);
        head.append(title, closeBtn);

        const stage = document.createElement('div');
        stage.className = 'image-viewer-stage';
        const img = document.createElement('img');
        img.className = 'image-viewer-img';
        img.alt = '查看的图片';
        // 大图里右键也能直接复制图片
        img.addEventListener('contextmenu', (e) => {
            e.preventDefault();
            e.stopPropagation();
            showContextMenu(e.clientX, e.clientY, [{
                label: '复制图片',
                run: async () => {
                    const ok = await copyImage(imageViewerSrc);
                    showToast(ok ? '图片已复制到剪贴板' : '复制图片失败，请重试');
                },
            }]);
        });
        stage.appendChild(img);

        const foot = document.createElement('div');
        foot.className = 'image-viewer-foot';
        const hint = document.createElement('span');
        hint.className = 'image-viewer-hint';
        hint.textContent = '右键图片也可复制 · Esc 关闭';
        const copyBtn = document.createElement('button');
        copyBtn.className = 'image-viewer-copy';
        copyBtn.textContent = '复制图片';
        copyBtn.addEventListener('click', async () => {
            copyBtn.disabled = true;
            const ok = await copyImage(imageViewerSrc);
            copyBtn.disabled = false;
            showToast(ok ? '图片已复制到剪贴板' : '复制图片失败，请重试');
        });
        foot.append(hint, copyBtn);

        dialog.append(head, stage, foot);
        overlay.appendChild(dialog);
        document.body.appendChild(overlay);

        imageViewerEl = overlay;
        imageViewerImgEl = img;
        imageViewerNameEl = title;
    }
    imageViewerSrc = src;
    if (imageViewerImgEl) imageViewerImgEl.src = src;
    if (imageViewerNameEl) imageViewerNameEl.textContent = name;
    imageViewerEl!.hidden = false;
}

document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && imageViewerEl && !imageViewerEl.hidden) closeImageViewer();
});

// 把单张图片复制到系统剪贴板：canvas 统一转 PNG blob → Clipboard API；不支持时回退到选区复制
async function copyImage(src: string): Promise<boolean> {
    try {
        const img = await new Promise<HTMLImageElement>((resolve, reject) => {
            const el = new Image();
            el.onload = () => resolve(el);
            el.onerror = () => reject(new Error('图片加载失败'));
            el.src = src;
        });
        const canvas = document.createElement('canvas');
        canvas.width = img.naturalWidth || img.width;
        canvas.height = img.naturalHeight || img.height;
        const ctx = canvas.getContext('2d');
        if (!ctx || !canvas.width || !canvas.height) throw new Error('画布不可用');
        ctx.drawImage(img, 0, 0);
        const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/png'));
        if (!blob) throw new Error('转换 PNG 失败');
        if (navigator.clipboard?.write && typeof ClipboardItem !== 'undefined') {
            try {
                await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
                return true;
            } catch (err) {
                console.warn('Clipboard API 写入图片失败，尝试回退复制:', err);
            }
        }
    } catch (e) {
        console.warn('准备图片剪贴板数据失败:', e);
    }
    // 回退：把图片放进隐藏的可编辑区、选中后 execCommand('copy')
    try {
        const holder = document.createElement('div');
        holder.contentEditable = 'true';
        holder.style.cssText = 'position:fixed;left:-9999px;top:-9999px;opacity:0;';
        const img = document.createElement('img');
        img.src = src;
        holder.appendChild(img);
        document.body.appendChild(holder);
        await new Promise<void>(resolve => {
            if (img.complete) { resolve(); return; }
            img.onload = () => resolve();
            img.onerror = () => resolve();
        });
        const range = document.createRange();
        range.selectNode(img);
        const sel = window.getSelection();
        sel?.removeAllRanges();
        sel?.addRange(range);
        const ok = document.execCommand('copy');
        sel?.removeAllRanges();
        holder.remove();
        return ok;
    } catch (_) {
        return false;
    }
}


// ===== 面板导航：右上角「返回」键回到上一级面板 / 上一个目标 =====
// 面板之间互相跳转（图鉴→合成树→获取途径、冒险存档→合成树…）以及合成树内切换目标时，
// 把来处压入历史栈；点返回键弹出恢复。没有来处时，返回键直接回到主界面（关闭当前面板）。
// 点关闭 × / 完成√ / Esc / 遮罩表示退出整条链路，会清空历史栈。
type GalleryNavState = { keyword: string; kindValue: string; stageValue: string; loadedCount: number; scrollTop: number };
type PanelSnapshot =
    | { kind: 'craft'; itemID: number; quantity: number; selections: Record<string, number> }
    | { kind: 'sources'; itemID: number; scrollTop: number }
    | ({ kind: 'gallery' } & GalleryNavState)
    | { kind: 'profile'; scrollTop: number }
    | { kind: 'settings'; scrollTop: number };

let panelHistory: PanelSnapshot[] = [];
let navRestoring = false;   // 正在从历史恢复面板：此时不要再次压栈 / 清空历史
const PANEL_HISTORY_LIMIT = 40;

// 各面板在 openX 内注册的实时状态读取器 / 关闭器
let galleryNavState: (() => GalleryNavState) | null = null;

function pushPanelHistory(snap: PanelSnapshot): void {
    panelHistory.push(snap);
    if (panelHistory.length > PANEL_HISTORY_LIMIT) panelHistory.shift();
}

function clearPanelHistory(): void {
    panelHistory = [];
}

function scrollTopOf(overlay: HTMLElement | null, selector: string): number {
    const el = overlay?.querySelector(selector) as HTMLElement | null;
    return el ? el.scrollTop : 0;
}

function captureOpenPanelSnapshot(): PanelSnapshot | null {
    if (craftOverlay) {
        if (craftItemID <= 0) return null;
        return { kind: 'craft', itemID: craftItemID, quantity: craftQuantity, selections: { ...craftSelections } };
    }
    if (sourcesOverlay && sourcesItemID > 0) {
        return { kind: 'sources', itemID: sourcesItemID, scrollTop: scrollTopOf(sourcesOverlay, '.sources-body') };
    }
    if (galleryOverlay && galleryNavState) {
        return { kind: 'gallery', ...galleryNavState() };
    }
    if (profileOverlay) {
        return { kind: 'profile', scrollTop: scrollTopOf(profileOverlay, '[data-role="profile-body"]') };
    }
    if (settingsOverlay) {
        return { kind: 'settings', scrollTop: scrollTopOf(settingsOverlay, '.settings-body') };
    }
    return null;
}

// 在当前面板被别的面板替换前，记录它的状态
function rememberCurrentPanel(): void {
    if (navRestoring) return;
    const snap = captureOpenPanelSnapshot();
    if (snap) pushPanelHistory(snap);
}

function goBackOneLevel(): void {
    closeAllPopups();
    const snap = panelHistory.pop();
    if (!snap) {
        // 没有上一级：返回主界面（正常关闭当前面板）
        if (craftCloser) craftCloser();
        else if (sourcesCloser) sourcesCloser();
        else if (galleryCloser) galleryCloser();
        else if (profileCloser) profileCloser();
        else if (settingsCloser) settingsCloser();
        return;
    }
    // 先收起当前面板（保留剩余历史栈），再恢复上一级
    if (craftCloser) craftCloser(true);
    if (sourcesCloser) sourcesCloser(true);
    if (galleryCloser) galleryCloser(true);
    if (profileCloser) profileCloser(true);
    if (settingsCloser) settingsCloser(true);
    navRestoring = true;
    try {
        switch (snap.kind) {
            case 'craft':
                openCraftPanel(snap.itemID, { quantity: snap.quantity, selections: snap.selections });
                break;
            case 'sources':
                openSourcesPanel(snap.itemID, snap.scrollTop);
                break;
            case 'gallery':
                openGallery({
                    keyword: snap.keyword, kindValue: snap.kindValue, stageValue: snap.stageValue,
                    loadedCount: snap.loadedCount, scrollTop: snap.scrollTop,
                });
                break;
            case 'profile':
                openProfile(snap.scrollTop);
                break;
            case 'settings':
                openSettings(snap.scrollTop);
                break;
        }
    } finally {
        navRestoring = false;
    }
}

// 面板右上角「返回上一级」按钮（放在关闭 × 左侧）
const PANEL_BACK_BUTTON_HTML = `
                    <button type="button" class="settings-icon-btn settings-back" data-role="back" title="返回上一级" aria-label="返回上一级">
                        <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                             stroke-width="2" stroke-linecap="square" stroke-linejoin="miter">
                            <path d="M8.5 2.5L4 7l4.5 4.5"/>
                        </svg>
                    </button>`;


// ===== 冒险存档：难度/职业 + 首领推进进度 + 当前配装（不记材料数量/背包库存） =====
type ProfileSlotKey = 'weapons' | 'armor' | 'accessories' | 'potions';
type ProfileSlotField = 'Weapons' | 'Armor' | 'Accessories' | 'Potions';
interface ProfileSlotDef {
    key: ProfileSlotKey;
    field: ProfileSlotField;
    label: string;
    limit: number;
    placeholder: string;
}
const PROFILE_SLOTS: readonly ProfileSlotDef[] = [
    { key: 'weapons', field: 'Weapons', label: '武器', limit: 4, placeholder: '搜索武器名（如：星旋机枪）' },
    { key: 'armor', field: 'Armor', label: '护甲', limit: 4, placeholder: '搜索护甲名（如：星旋胸甲）' },
    { key: 'accessories', field: 'Accessories', label: '饰品', limit: 8, placeholder: '搜索饰品名（如：翅膀）' },
    { key: 'potions', field: 'Potions', label: '药水', limit: 6, placeholder: '搜索药水名（如：铁皮药水）' },
];
const PROFILE_DIFFICULTIES = [
    { value: 'normal', label: '普通' },
    { value: 'expert', label: '专家' },
    { value: 'revengeance', label: '复仇' },
    { value: 'master', label: '大师' },
    { value: 'death', label: '死亡' },
] as const;
const PROFILE_CLASSES = [
    { value: 'melee', label: '近战' },
    { value: 'ranged', label: '射手' },
    { value: 'magic', label: '法师' },
    { value: 'summon', label: '召唤' },
    { value: 'rogue', label: '盗贼' },
    { value: 'mixed', label: '混合' },
] as const;

let profileOverlay: HTMLDivElement | null = null;
let profileCloser: ((keepHistory?: boolean) => void) | null = null;
let profileView: PlayerProfileView | null = null;
let profileSaveSeq = 0;
let profilePickerSlot: ProfileSlotKey | null = null;
let profilePickerSeq = 0;
let profilePickerTimer: number | undefined;

function profileDiv(className: string, text = ''): HTMLDivElement {
    const d = document.createElement('div');
    d.className = className;
    if (text) d.textContent = text;
    return d;
}

function profileName(obj: { NameZH?: string; Name?: string }): string {
    return obj.NameZH || obj.Name || '未命名';
}

// ===== 样图悬浮放大展示框 =====
// 鼠标悬停在任意样图（掉落怪物、合成材料、Boss、图鉴、展示框等）上时，
// 在旁边弹出一个像素风展示框显示放大图；不自动消失逻辑复用：移动跟随、点框外关闭。
let spriteZoomEl: HTMLDivElement | null = null;
let spriteZoomTarget: HTMLElement | null = null;

function ensureSpriteZoom(): HTMLDivElement {
    if (spriteZoomEl) return spriteZoomEl;
    const box = document.createElement('div');
    box.className = 'sprite-zoom';
    box.hidden = true;
    const im = document.createElement('img');
    im.className = 'sprite-zoom-img';
    im.alt = '';
    const cap = document.createElement('div');
    cap.className = 'sprite-zoom-cap';
    box.append(im, cap);
    document.body.appendChild(box);
    spriteZoomEl = box;
    return box;
}

function positionSpriteZoom(x: number, y: number) {
    if (!spriteZoomEl) return;
    const pad = 14;
    const w = spriteZoomEl.offsetWidth || 148;
    const h = spriteZoomEl.offsetHeight || 168;
    let left = x + pad;
    let top = y + pad;
    if (left + w > window.innerWidth - 8) left = x - w - pad;
    if (top + h > window.innerHeight - 8) top = y - h - pad;
    spriteZoomEl.style.left = `${Math.max(8, left)}px`;
    spriteZoomEl.style.top = `${Math.max(8, top)}px`;
}

function showSpriteZoom(target: HTMLElement, url: string, name: string, x: number, y: number) {
    const box = ensureSpriteZoom();
    const im = box.querySelector('img') as HTMLImageElement;
    const cap = box.querySelector('.sprite-zoom-cap') as HTMLDivElement;
    im.src = url;
    cap.textContent = name || '';
    box.hidden = false;
    spriteZoomTarget = target;
    positionSpriteZoom(x, y);
}

function hideSpriteZoom(target?: HTMLElement) {
    if (target && spriteZoomTarget && target !== spriteZoomTarget) return;
    if (spriteZoomEl) spriteZoomEl.hidden = true;
    spriteZoomTarget = null;
}

// 给一个样图元素挂悬浮放大：sourceUrl 为放大图地址，name 为展示名
function bindSpriteZoom(el: HTMLElement, sourceUrl: string, name: string) {
    if (!sourceUrl) return;
    el.addEventListener('mouseenter', (e) => showSpriteZoom(el, sourceUrl, name, e.clientX, e.clientY));
    el.addEventListener('mousemove', (e) => {
        if (spriteZoomTarget === el) positionSpriteZoom(e.clientX, e.clientY);
    });
    el.addEventListener('mouseleave', () => hideSpriteZoom(el));
}

// 像素小图标：有图用图，没图/加载失败就显示名字首字（原版几个首领没有样图）
function makeProfileIcon(imageUrl: string, name: string, extraClass: string): HTMLSpanElement {
    const box = document.createElement('span');
    box.className = `profile-icon ${extraClass}`;
    const fallback = document.createElement('span');
    fallback.className = 'profile-icon-fallback';
    fallback.textContent = (name || '?').slice(0, 1);
    if (imageUrl) {
        const img = document.createElement('img');
        img.src = imageUrl;
        img.alt = '';
        img.loading = 'lazy';
        fallback.style.display = 'none';
        img.addEventListener('error', () => {
            img.style.display = 'none';
            fallback.style.display = 'flex';
        });
        box.append(img, fallback);
        // 悬浮放大：图片真正加载成功才绑定（加载失败时放大框无意义）
        img.addEventListener('load', () => {
            if (img.naturalWidth > 0) bindSpriteZoom(box, imageUrl, name);
        });
        // 图片可能来自缓存已完成加载，补一次绑定
        if (img.complete && img.naturalWidth > 0) bindSpriteZoom(box, imageUrl, name);
    } else {
        box.append(fallback);
    }
    return box;
}

function profileInputFromView(v: PlayerProfileView): PlayerProfile {
    const defeated: number[] = [];
    for (const phase of v.Phases || []) {
        for (const group of phase.Groups || []) {
            for (const b of group.Bosses || []) {
                if (b.Defeated) defeated.push(b.ID);
            }
        }
    }
    return {
        Difficulty: v.Difficulty || '',
        Class: v.Class || '',
        DefeatedBossIDs: defeated,
        Weapons: (v.Weapons || []).map(i => i.ID),
        Armor: (v.Armor || []).map(i => i.ID),
        Accessories: (v.Accessories || []).map(i => i.ID),
        Potions: (v.Potions || []).map(i => i.ID),
    };
}

// 本地先反馈，再保存；服务端返回规范化后的视图（如需裁剪/校验）再渲染一次
function commitProfileChange() {
    if (!profileOverlay || !profileView) return;
    renderProfileAll();
    const seq = ++profileSaveSeq;
    AssistantService.SavePlayerProfile(profileInputFromView(profileView))
        .then(saved => {
            if (seq !== profileSaveSeq || !profileOverlay) return;
            profileView = saved;
            renderProfileAll();
        })
        .catch(err => {
            console.error('保存冒险存档失败:', err);
            if (seq !== profileSaveSeq || !profileOverlay) return;
            showToast('存档保存失败，已重新读取');
            const reloadSeq = ++profileSaveSeq;
            AssistantService.GetPlayerProfile()
                .then(v => {
                    if (reloadSeq !== profileSaveSeq || !profileOverlay) return;
                    profileView = v;
                    renderProfileAll();
                })
                .catch(() => {});
        });
}

function buildChoiceGroup(
    options: readonly { value: string; label: string }[],
    current: string,
    onPick: (value: string) => void,
): HTMLDivElement {
    const box = profileDiv('seg-options');
    for (const opt of options) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'seg-btn' + (current === opt.value ? ' active' : '');
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            if (current === opt.value) return;
            onPick(opt.value);
        });
        box.appendChild(btn);
    }
    return box;
}

function buildSetupCard(): HTMLElement {
    const v = profileView!;
    const card = profileDiv('profile-card');
    const head = profileDiv('profile-card-head');
    const h = document.createElement('h3');
    h.textContent = '基础状态';
    const note = profileDiv('profile-card-note', '只用于调整推荐与配装建议，不改游戏设置');
    head.append(h, note);
    card.appendChild(head);

    const row = profileDiv('profile-setup-row');

    const diffBlock = profileDiv('profile-setup-block');
    const diffLabel = profileDiv('settings-label', '难度模式');
    diffBlock.append(diffLabel, buildChoiceGroup(PROFILE_DIFFICULTIES, v.Difficulty || '', value => {
        if (!profileView) return;
        profileView.Difficulty = value;
        commitProfileChange();
    }));

    const classBlock = profileDiv('profile-setup-block');
    const classLabel = profileDiv('settings-label', '当前职业');
    classBlock.append(classLabel, buildChoiceGroup(PROFILE_CLASSES, v.Class || '', value => {
        if (!profileView) return;
        profileView.Class = value;
        commitProfileChange();
    }));

    row.append(diffBlock, classBlock);
    card.appendChild(row);
    return card;
}

function buildProgressCard(): HTMLElement {
    const v = profileView!;
    const card = profileDiv('profile-card');

    const head = profileDiv('profile-card-head');
    const h = document.createElement('h3');
    h.textContent = '首领推进进度';
    const count = profileDiv('profile-count');
    count.textContent = `已击败 ${v.DefeatedCount} / ${v.TotalBosses}`;
    head.append(h, count);
    card.appendChild(head);

    const bar = profileDiv('profile-bar');
    const fill = profileDiv('profile-bar-fill');
    const pct = v.TotalBosses > 0 ? Math.round(v.DefeatedCount / v.TotalBosses * 100) : 0;
    fill.style.width = `${pct}%`;
    bar.appendChild(fill);
    card.appendChild(bar);

    const next = v.NextBosses || [];
    const sugg = profileDiv('profile-suggest');
    if (next.length) {
        sugg.textContent = `清单建议下一个：${next.map(b => profileName(b)).join(' 或 ')}（同阶段可自由调整，只是建议）`;
    } else if (v.TotalBosses > 0 && v.DefeatedCount >= v.TotalBosses) {
        sugg.textContent = `全部 ${v.TotalBosses} 个路线首领已击败！`;
    } else {
        sugg.textContent = '点击下方首领头像或名字，标记已击败';
    }
    card.appendChild(sugg);

    for (const phase of v.Phases || []) {
        let totalPh = 0;
        let donePh = 0;
        for (const group of phase.Groups || []) {
            for (const boss of group.Bosses || []) {
                totalPh++;
                if (boss.Defeated) donePh++;
            }
        }
        const box = profileDiv('profile-phase');
        const ph = profileDiv('profile-phase-head');
        const left = document.createElement('span');
        left.textContent = phase.Label;
        const right = document.createElement('span');
        right.className = 'profile-phase-count';
        right.textContent = `${donePh} / ${totalPh}`;
        ph.append(left, right);
        box.appendChild(ph);

        const steps = profileDiv('profile-steps');
        for (const group of phase.Groups || []) {
            const step = profileDiv('profile-step');
            const list = group.Bosses || [];
            list.forEach((boss, idx) => {
                if (idx > 0) {
                    const or = document.createElement('span');
                    or.className = 'profile-or';
                    or.textContent = '或';
                    step.appendChild(or);
                }
                const btn = document.createElement('button');
                btn.type = 'button';
                btn.className = 'profile-boss' + (boss.Defeated ? ' defeated' : '');
                btn.title = boss.Defeated ? '已击败（点击取消）' : '未击败（点击标记已击败）';
                btn.setAttribute('aria-pressed', String(boss.Defeated));
                btn.appendChild(makeProfileIcon(boss.ImageURL, profileName(boss), 'profile-boss-icon'));
                const nm = document.createElement('span');
                nm.className = 'profile-boss-name';
                nm.textContent = profileName(boss);
                const ck = document.createElement('span');
                ck.className = 'profile-boss-check';
                ck.textContent = '✓';
                btn.append(nm, ck);
                btn.addEventListener('click', () => {
                    if (!profileView) return;
                    boss.Defeated = !boss.Defeated;
                    commitProfileChange();
                });
                step.appendChild(btn);
            });
            steps.appendChild(step);
        }
        box.appendChild(steps);
        card.appendChild(box);
    }
    return card;
}

function buildPicker(slot: ProfileSlotDef): HTMLElement {
    const picker = profileDiv('loadout-picker');
    const input = document.createElement('input');
    input.type = 'text';
    input.className = 'picker-input';
    input.placeholder = slot.placeholder;
    input.autocomplete = 'off';
    input.dataset.role = 'picker-input';
    const results = profileDiv('picker-results', `输入物品中文名开始搜索（如：星旋机枪）`);
    picker.append(input, results);

    const showHint = (text: string) => results.replaceChildren(profileDiv('picker-empty', text));

    input.addEventListener('input', () => {
        const kw = input.value.trim();
        if (profilePickerTimer !== undefined) clearTimeout(profilePickerTimer);
        const seq = ++profilePickerSeq;
        if (!kw) {
            showHint('输入物品中文名开始搜索（如：星旋机枪）');
            return;
        }
        showHint('搜索中…');
        profilePickerTimer = window.setTimeout(() => {
            AssistantService.SearchProfileItems(kw).then(items => {
                if (seq !== profilePickerSeq || profilePickerSlot !== slot.key || !profileOverlay) return;
                const list = items || [];
                if (!list.length) {
                    showHint('没找到相关物品，换个更短的名字试试');
                    return;
                }
                results.replaceChildren();
                for (const item of list) {
                    const row = document.createElement('button');
                    row.type = 'button';
                    row.className = 'picker-item';
                    row.appendChild(makeProfileIcon(item.ImageURL, profileName(item), 'picker-icon'));
                    const text = document.createElement('span');
                    text.className = 'picker-text';
                    const nm = document.createElement('span');
                    nm.className = 'picker-name';
                    nm.textContent = profileName(item);
                    const meta = document.createElement('span');
                    meta.className = 'picker-meta';
                    meta.textContent = [item.Type, item.Stage].filter(Boolean).join(' · ');
                    text.append(nm, meta);
                    row.appendChild(text);
                    row.addEventListener('click', () => {
                        if (!profileView) return;
                        const arr = profileView[slot.field] || [];
                        if (arr.some(x => x.ID === item.ID)) {
                            showToast('这件已经在配装里了');
                            return;
                        }
                        if (arr.length >= slot.limit) {
                            showToast(`${slot.label}最多添加 ${slot.limit} 件`);
                            return;
                        }
                        profileView[slot.field] = [...arr, item];
                        profilePickerSlot = null;
                        profilePickerSeq++;
                        profilePickerTimer = undefined;
                        commitProfileChange();
                    });
                    results.appendChild(row);
                }
            }).catch(err => {
                if (seq !== profilePickerSeq) return;
                console.error('搜索配装物品失败:', err);
                showHint('搜索失败，请重试');
            });
        }, 220);
    });
    return picker;
}

function buildLoadoutCard(): HTMLElement {
    const v = profileView!;
    const card = profileDiv('profile-card');
    const head = profileDiv('profile-card-head');
    const h = document.createElement('h3');
    h.textContent = '当前配装';
    const note = profileDiv('profile-card-note', '只记一眼能看到的装备/药水，不统计材料与背包数量；点图标可看物品详情');
    head.append(h, note);
    card.appendChild(head);

    for (const slot of PROFILE_SLOTS) {
        const items = v[slot.field] || [];
        const row = profileDiv('loadout-row');
        const label = profileDiv('loadout-label');
        const labelText = document.createElement('span');
        labelText.textContent = slot.label;
        const count = document.createElement('span');
        count.className = 'loadout-count';
        count.textContent = `${items.length}/${slot.limit}`;
        label.append(labelText, count);

        const main = profileDiv('loadout-main');
        const chips = profileDiv('loadout-chips');
        items.forEach((item, index) => {
            const chip = profileDiv('loadout-chip');
            const icon = makeProfileIcon(item.ImageURL, profileName(item), 'loadout-icon');
            bindPopup(icon, item.ID);
            const nm = document.createElement('span');
            nm.className = 'loadout-name';
            nm.textContent = profileName(item);
            const rm = document.createElement('button');
            rm.type = 'button';
            rm.className = 'loadout-remove';
            rm.title = '移除';
            rm.setAttribute('aria-label', `移除 ${profileName(item)}`);
            rm.textContent = '×';
            rm.addEventListener('click', (e) => {
                e.stopPropagation();
                if (!profileView) return;
                const arr = profileView[slot.field] || [];
                profileView[slot.field] = arr.filter((_, i) => i !== index);
                commitProfileChange();
            });
            chip.append(icon, nm, rm);
            chips.appendChild(chip);
        });
        if (items.length < slot.limit) {
            const add = document.createElement('button');
            add.type = 'button';
            add.className = 'loadout-add';
            add.textContent = '+ 添加';
            add.addEventListener('click', () => {
                profilePickerSeq++;
                if (profilePickerTimer !== undefined) {
                    clearTimeout(profilePickerTimer);
                    profilePickerTimer = undefined;
                }
                profilePickerSlot = profilePickerSlot === slot.key ? null : slot.key;
                renderProfileAll();
            });
            chips.appendChild(add);
        }
        main.appendChild(chips);
        if (profilePickerSlot === slot.key) main.appendChild(buildPicker(slot));
        row.append(label, main);
        card.appendChild(row);
    }
    return card;
}

function buildSummaryCard(): HTMLElement {
    const v = profileView!;
    const card = profileDiv('profile-card profile-summary-card');
    const head = profileDiv('profile-card-head');
    const h = document.createElement('h3');
    h.textContent = '小助手看到的存档摘要';
    const note = profileDiv('profile-card-note', '每轮自动附加在上下文里的固定摘要，界面预览与模型看到的一致');
    head.append(h, note);
    card.appendChild(head);
    const text = profileDiv('profile-summary-text',
        v.Summary || '还没有填写任何内容；填好后这里会显示每轮附在小助手上下文里的存档摘要。');
    card.appendChild(text);
    return card;
}

function renderProfileAll() {
    if (!profileOverlay || !profileView) return;
    const body = profileOverlay.querySelector('[data-role="profile-body"]') as HTMLDivElement | null;
    if (!body) return;
    const scrollTop = body.scrollTop;
    body.replaceChildren(buildSetupCard(), buildProgressCard(), buildLoadoutCard(), buildSummaryCard());
    body.scrollTop = scrollTop;
    profileBtn.title = `冒险存档（已击败 ${profileView.DefeatedCount}/${profileView.TotalBosses}）`;
    if (profilePickerSlot) {
        const input = body.querySelector('[data-role="picker-input"]') as HTMLInputElement | null;
        if (input) input.focus();
    }
}

function openProfile(scrollTop = 0) {
    if (profileOverlay) return;
    rememberCurrentPanel();
    closeAllPopups();
    profileView = null;
    profilePickerSlot = null;
    profilePickerSeq++;

    const overlay = document.createElement('div');
    overlay.className = 'modal-overlay profile-overlay';
    overlay.innerHTML = `
        <div class="profile-wrap">
            <div class="profile-dialog" role="dialog" aria-modal="true" aria-label="冒险存档">
                <div class="settings-head">
                    <div>
                        <div class="settings-title">冒险存档</div>
                        <div class="profile-subtitle">只记难度/职业、首领进度与一眼能看到的配装；不统计材料数量和背包库存</div>
                    </div>
                    <div class="settings-head-actions">${PANEL_BACK_BUTTON_HTML}
                        <button type="button" class="settings-icon-btn settings-close" data-role="close" title="关闭" aria-label="关闭">
                            <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                                 stroke-width="2" stroke-linecap="square">
                                <path d="M3 3l8 8M11 3l-8 8"/>
                            </svg>
                        </button>
                    </div>
                </div>
                <div class="profile-body" data-role="profile-body">
                    <div class="picker-empty">正在读取存档…</div>
                </div>
                <div class="profile-foot">
                    <button type="button" class="profile-clear" data-role="clear">清空存档</button>
                    <div class="profile-foot-note">修改即保存，回答会自动参考这份存档</div>
                    <button type="button" class="settings-icon-btn settings-done" data-role="done" title="完成" aria-label="完成">
                        <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                             stroke-width="2.2" stroke-linecap="square" stroke-linejoin="miter">
                            <path d="M2.5 7.5l3 3 6-6.5"/>
                        </svg>
                    </button>
                </div>
            </div>
        </div>
    `;

    let onKey: (e: KeyboardEvent) => void;
    const close = (keepHistory = false) => {
        document.removeEventListener('keydown', onKey);
        overlay.remove();
        profileOverlay = null;
        if (profileCloser === close) profileCloser = null;
        profileView = null;
        profilePickerSlot = null;
        profileSaveSeq++;
        profilePickerSeq++;
        if (profilePickerTimer !== undefined) {
            clearTimeout(profilePickerTimer);
            profilePickerTimer = undefined;
        }
        if (!keepHistory) clearPanelHistory();
        closeAllPopups();
        profileBtn.focus();
    };
    onKey = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            close();
        }
    };

    (overlay.querySelector('[data-role="back"]') as HTMLButtonElement).addEventListener('click', goBackOneLevel);
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).addEventListener('click', () => close());
    (overlay.querySelector('[data-role="done"]') as HTMLButtonElement).addEventListener('click', () => close());
    overlay.addEventListener('click', (e) => {
        if (e.target === overlay) close();
    });
    document.addEventListener('keydown', onKey);

    const clearBtn = overlay.querySelector('[data-role="clear"]') as HTMLButtonElement;
    clearBtn.addEventListener('click', async () => {
        if (!profileView) return;
        const ok = await showConfirm('清空后难度、职业、首领进度和当前配装都会重置，确定清空吗？', '清空冒险存档', '清空');
        if (!ok || !profileOverlay) return;
        profilePickerSlot = null;
        const seq = ++profileSaveSeq;
        const empty: PlayerProfile = {
            Difficulty: '', Class: '', DefeatedBossIDs: [],
            Weapons: [], Armor: [], Accessories: [], Potions: [],
        };
        try {
            const saved = await AssistantService.SavePlayerProfile(empty);
            if (seq !== profileSaveSeq || !profileOverlay) return;
            profileView = saved;
            renderProfileAll();
            showToast('已清空冒险存档');
        } catch (err) {
            console.error('清空冒险存档失败:', err);
            showToast('清空失败，请重试');
        }
    });

    document.body.appendChild(overlay);
    profileOverlay = overlay;
    profileCloser = close;

    const seq = ++profileSaveSeq;
    AssistantService.GetPlayerProfile()
        .then(v => {
            if (profileOverlay !== overlay || seq !== profileSaveSeq) return;
            profileView = v;
            renderProfileAll();
            if (scrollTop > 0) {
                const body = overlay.querySelector('[data-role="profile-body"]') as HTMLDivElement | null;
                if (body) body.scrollTop = scrollTop;
            }
        })
        .catch(err => {
            if (profileOverlay !== overlay) return;
            console.error('读取冒险存档失败:', err);
            const body = overlay.querySelector('[data-role="profile-body"]') as HTMLDivElement;
            body.replaceChildren(profileDiv('picker-empty',
                '读取冒险存档失败：' + (err instanceof Error ? err.message : String(err))));
        });
}

profileBtn.addEventListener('click', () => openProfile());


// ===== 合成树 / 材料规划面板 =====
// 顶栏「合成树」按钮或物品悬浮框「展开合成树 →」打开：
// 逐层拆解配方到基础材料，按目标数量换算合成次数；多配方节点可下拉切换，基础材料合计同步重算。
// 只做规划，不记录玩家背包库存。
let craftOverlay: HTMLDivElement | null = null;
let craftCloser: ((keepHistory?: boolean) => void) | null = null;
let craftTree: CraftTreeView | null = null;
let craftItemID = 0;
let craftQuantity = 1;
let craftSeq = 0;
let craftSearchSeq = 0;
let craftSearchTimer: number | undefined;
let craftSelections: Record<string, number> = {};

const CRAFT_QTY_MAX = 9999;

function craftNodeName(obj: { NameZH?: string; Name?: string }): string {
    return obj.NameZH || obj.Name || '未命名';
}

// 中文名和英文原名不同时并列显示，英文相同（库里不少同名项）就只显示中文名
function craftNodeTitle(obj: { NameZH?: string; Name?: string }): string {
    const zh = (obj.NameZH || '').trim();
    const en = (obj.Name || '').trim();
    if (zh && en && zh !== en) return `${zh}（${en}）`;
    return zh || en || '未命名';
}

function craftTag(text: string, extra = ''): HTMLSpanElement {
    const t = document.createElement('span');
    t.className = extra ? `craft-tag ${extra}` : 'craft-tag';
    t.textContent = text;
    return t;
}

// 选择键 = 路径 + 节点 ID：换掉父配方后同一位置可能是另一个物品，加 ID 避免串选
function craftSelectKey(path: string, node: CraftNode): string {
    return `${path}#${node.ID}`;
}

function craftSelectedIndex(node: CraftNode, path: string): number {
    const recipes = node.Recipes || [];
    if (!recipes.length) return -1;
    const raw = craftSelections[craftSelectKey(path, node)] ?? 0;
    return Math.min(Math.max(raw, 0), recipes.length - 1);
}

// 按界面当前选择逐层汇总基础材料（与后端默认第 1 个配方的算法一致，同名物品按英文名合并）
function computeCraftLeaves(root: CraftNode): CraftLeaf[] {
    const acc = new Map<string, CraftLeaf>();
    const walk = (n: CraftNode, path: string) => {
        const recipes = n.Recipes || [];
        if (recipes.length) {
            const idx = craftSelectedIndex(n, path);
            const rc = recipes[idx];
            const kids = rc?.Ingredients || [];
            if (kids.length) {
                kids.forEach((ch, i) => walk(ch, `${path}/${n.ID}.${i}`));
                return;
            }
        }
        const key = (n.Name || '').trim().toLowerCase() || `#${n.ID}`;
        const exist = acc.get(key);
        if (!exist) {
            acc.set(key, {
                ID: n.ID, NameZH: n.NameZH, Name: n.Name, ImageURL: n.ImageURL,
                Type: n.Type, Stage: n.Stage, Source: n.Source,
                Need: n.Need, Hardmode: n.Hardmode,
            });
            return;
        }
        if (!exist.Stage && n.Stage) {
            exist.Stage = n.Stage;
            exist.Hardmode = n.Hardmode;
        }
        if (!exist.Type) exist.Type = n.Type;
        if (!exist.ImageURL) exist.ImageURL = n.ImageURL;
        exist.Need += n.Need;
    };
    walk(root, 'r');
    return Array.from(acc.values()).sort((a, b) => {
        if (b.Need !== a.Need) return b.Need - a.Need;
        return (a.Name || '').localeCompare(b.Name || '');
    });
}

function buildCraftCopyText(view: CraftTreeView, leaves: CraftLeaf[]): string {
    const root = view.Target;
    const lines: string[] = [];
    lines.push(`游玩版本：${view.ModeLabel || playModeLabel()}（严格按来源过滤）`);
    lines.push(`合成目标：${craftNodeTitle(root)} ×${view.Quantity}`);
    const route: string[] = [];
    const walk = (n: CraftNode, path: string, depth: number) => {
        const pad = '  '.repeat(depth);
        const name = craftNodeTitle(n);
        const recipes = n.Recipes || [];
        if (!recipes.length) {
            const tail = n.Cycle ? '（配方循环，按基础材料计）'
                : n.DepthLimited ? '（层级上限，未继续展开）' : '';
            route.push(`${pad}- ${name} ×${n.Need}${tail}`);
            return;
        }
        const rc = recipes[craftSelectedIndex(n, path)];
        if (!rc) return;
        const station = rc.Station || '徒手合成';
        route.push(`${pad}- ${name} ×${n.Need}：在${station}合成（每次产 ${rc.ResultCount} 个，需合成 ${rc.Times} 次）`);
        (rc.Ingredients || []).forEach((ch, i) => walk(ch, `${path}/${n.ID}.${i}`, depth + 1));
    };
    walk(root, 'r', 0);
    lines.push('合成路线：', ...route);
    lines.push('基础材料合计：');
    if (!leaves.length) {
        lines.push('- 无');
    } else {
        for (const lf of leaves) {
            const tags = [lf.Source, lf.Stage, lf.Hardmode ? '困难模式' : ''].filter(Boolean).join('·');
            lines.push(`- ${craftNodeTitle(lf)} ×${lf.Need}${tags ? `（${tags}）` : ''}`);
        }
    }
    if (view.Truncated) {
        lines.push('提示：合成树较大，部分分支因循环配方/层级上限/节点上限被截断。');
    }
    return lines.join('\n');
}

function craftBodyEl(): HTMLDivElement | null {
    return craftOverlay ? craftOverlay.querySelector('[data-role="craft-body"]') as HTMLDivElement : null;
}

function syncCraftQtyUI() {
    if (!craftOverlay) return;
    const wrap = craftOverlay.querySelector('[data-role="qty-wrap"]') as HTMLDivElement;
    const input = craftOverlay.querySelector('[data-role="qty-input"]') as HTMLInputElement;
    wrap.hidden = craftItemID <= 0;
    input.value = String(craftQuantity);
}

function setCraftCopyEnabled(enabled: boolean) {
    if (!craftOverlay) return;
    const btn = craftOverlay.querySelector('[data-role="copy"]') as HTMLButtonElement;
    btn.disabled = !enabled;
}

function selectCraftTarget(itemID: number) {
    if (!craftOverlay) return;
    // 在合成树里换目标物品：把当前目标记入历史，返回键可回到上一个目标
    if (craftItemID > 0 && craftItemID !== itemID) {
        pushPanelHistory({ kind: 'craft', itemID: craftItemID, quantity: craftQuantity, selections: { ...craftSelections } });
    }
    craftItemID = itemID;
    craftQuantity = 1;
    craftSelections = {};
    craftTree = null;
    syncCraftQtyUI();
    loadCraftTree();
}

function loadCraftTree() {
    if (!craftOverlay) return;
    const body = craftBodyEl();
    if (!body) return;
    const keepView = craftTree !== null;
    setCraftCopyEnabled(false);
    if (keepView) {
        body.classList.add('craft-loading');
    } else {
        body.replaceChildren(profileDiv('picker-empty', '正在展开合成树…'));
    }
    const seq = ++craftSeq;
    const id = craftItemID;
    const qty = craftQuantity;
    AssistantService.GetCraftTree(id, qty)
        .then(v => {
            if (seq !== craftSeq || !craftOverlay) return;
            craftTree = v;
            body.classList.remove('craft-loading');
            renderCraftBody();
        })
        .catch(err => {
            if (seq !== craftSeq || !craftOverlay) return;
            body.classList.remove('craft-loading');
            craftTree = null;
            setCraftCopyEnabled(false);
            console.error('展开合成树失败:', err);
            const msg = err instanceof Error ? err.message : String(err);
            const box = profileDiv('craft-error');
            box.appendChild(profileDiv('craft-error-text', `展开合成树失败：${msg}`));
            const retry = document.createElement('button');
            retry.type = 'button';
            retry.className = 'loadout-add';
            retry.textContent = '重试';
            retry.addEventListener('click', () => loadCraftTree());
            box.appendChild(retry);
            body.replaceChildren(box);
        });
}

// 渲染一个树节点：图标/名称/需求数量 + 标签 + 多配方下拉 + 当前配方信息 + 子材料
function buildCraftNodeEl(node: CraftNode, path: string, depth: number): HTMLDivElement {
    const wrap = profileDiv('craft-node');
    if (depth === 0) wrap.classList.add('craft-node-root');
    const recipes = node.Recipes || [];
    const selIdx = craftSelectedIndex(node, path);
    const key = craftSelectKey(path, node);

    const head = profileDiv('craft-node-head');
    const icon = makeProfileIcon(node.ImageURL, craftNodeName(node), depth === 0 ? 'craft-node-icon craft-node-icon-root' : 'craft-node-icon');
    bindPopup(icon, node.ID);
    const nameEl = document.createElement('span');
    nameEl.className = 'craft-node-name';
    nameEl.textContent = craftNodeTitle(node);
    const needEl = document.createElement('span');
    needEl.className = 'craft-node-need';
    needEl.textContent = `×${node.Need}`;
    head.append(icon, nameEl, needEl);

    if (node.TwinFallback) head.appendChild(craftTag('配方借自同名原版', 'info'));
    if (node.Hardmode) head.appendChild(craftTag('困难模式', 'danger'));
    if (node.Cycle) head.appendChild(craftTag('配方循环，按基础材料计', 'warn'));
    if (node.DepthLimited) head.appendChild(craftTag('层级上限，未展开', 'warn'));
    if (recipes.length > 0 && node.RecipeCount > recipes.length) {
        head.appendChild(craftTag(`另有 ${node.RecipeCount - recipes.length} 个配方未列出`, 'warn'));
    }
    if (recipes.length === 0) {
        const srcBtn = document.createElement('button');
        srcBtn.type = 'button';
        srcBtn.className = 'craft-source-btn';
        srcBtn.textContent = '获取途径';
        srcBtn.title = '查看该基础材料的合成、微光嬗变与掉落来源';
        srcBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            openSourcesPanel(node.ID);
        });
        head.appendChild(srcBtn);
    }

    if (recipes.length > 1) {
        const sel = document.createElement('select');
        sel.className = 'craft-recipe-select';
        sel.title = '切换该物品的合成配方，基础材料合计会同步重算';
        sel.dataset.craftPath = key;
        recipes.forEach((rc, i) => {
            const opt = document.createElement('option');
            opt.value = String(i);
            const parts = [`配方 ${i + 1}/${recipes.length}`];
            parts.push(rc.Station ? `在${rc.Station}` : '徒手合成');
            parts.push(`每次产 ${rc.ResultCount} 个`);
            if (rc.Source) parts.push(rc.Source);
            opt.textContent = parts.join(' · ');
            sel.appendChild(opt);
        });
        sel.value = String(selIdx);
        sel.addEventListener('change', () => {
            craftSelections[key] = Number(sel.value);
            renderCraftBody(key);
        });
        head.appendChild(sel);
    }
    wrap.appendChild(head);

    if (recipes.length > 0) {
        const rc = recipes[selIdx];
        if (rc) {
            const meta = profileDiv('craft-recipe-meta');
            if (rc.Station) {
                const st = document.createElement('span');
                st.className = 'popup-station';
                st.textContent = rc.Station;
                meta.appendChild(st);
            } else {
                meta.appendChild(craftTag('徒手合成', 'info'));
            }
            const calc = document.createElement('span');
            calc.className = 'craft-recipe-calc';
            calc.textContent = `每次产出 ${rc.ResultCount} 个 · 需合成 ${rc.Times} 次`;
            meta.appendChild(calc);
            if (rc.Source) meta.appendChild(craftTag(rc.Source));
            wrap.appendChild(meta);

            const kids = rc.Ingredients || [];
            if (kids.length) {
                const childWrap = profileDiv('craft-children');
                kids.forEach((ch, i) => {
                    childWrap.appendChild(buildCraftNodeEl(ch, `${path}/${node.ID}.${i}`, depth + 1));
                });
                wrap.appendChild(childWrap);
            } else {
                wrap.appendChild(profileDiv('craft-empty-note', '配方里没有列出材料'));
            }
        }
    }
    return wrap;
}

function renderCraftBody(focusSelectPath?: string) {
    if (!craftOverlay) return;
    const body = craftBodyEl();
    if (!body) return;
    const scrollTop = body.scrollTop;
    if (!craftTree) {
        setCraftCopyEnabled(false);
        body.replaceChildren(profileDiv('picker-empty', '正在展开合成树…'));
        return;
    }
    const v = craftTree;
    const root = v.Target;
    const leaves = computeCraftLeaves(root);
    setCraftCopyEnabled(true);

    // 目标摘要卡
    const targetCard = profileDiv('profile-card craft-target-card');
    const targetIcon = makeProfileIcon(root.ImageURL, craftNodeName(root), 'craft-target-icon');
    bindPopup(targetIcon, root.ID);
    const info = profileDiv('craft-target-info');
    const nameEl = document.createElement('h2');
    nameEl.className = 'craft-target-name';
    nameEl.textContent = craftNodeTitle(root);
    const tags = profileDiv('craft-target-tags');
    tags.appendChild(craftTag(`目标 ×${v.Quantity}`, 'primary'));
    if (root.Type) tags.appendChild(craftTag(root.Type));
    if (root.Stage) tags.appendChild(craftTag(root.Stage));
    if (root.Source) tags.appendChild(craftTag(root.Source));
    if (root.Hardmode) tags.appendChild(craftTag('困难模式', 'danger'));
    const note = profileDiv('craft-target-note', '按目标数量自动换算合成次数；只做材料规划，不记录你现有的材料数量');
    const stats = profileDiv('craft-stats');
    const statText = document.createElement('span');
    statText.textContent = `共展开 ${v.NodeCount} 个节点 · 基础材料 ${leaves.length} 种`;
    stats.appendChild(statText);
    if (v.RecipesOmitted > 0) stats.appendChild(craftTag(`另有 ${v.RecipesOmitted} 个配方未列出`, 'warn'));
    if (v.Truncated) stats.appendChild(craftTag('部分分支已截断', 'warn'));
    info.append(nameEl, tags, note, stats);
    targetCard.append(targetIcon, info);

    // 合成路线树
    const treeCard = profileDiv('profile-card craft-tree-card');
    const treeHead = profileDiv('profile-card-head');
    const treeTitle = document.createElement('h3');
    treeTitle.textContent = '合成路线';
    const treeNote = profileDiv('profile-card-note', '悬停图标看详情；多配方节点可下拉切换，基础材料合计同步变化');
    treeHead.append(treeTitle, treeNote);
    treeCard.appendChild(treeHead);
    const modeLabel = v.ModeLabel || playModeLabel();
    const modeBadge = craftOverlay.querySelector('[data-role="mode-badge"]');
    if (modeBadge) modeBadge.textContent = `当前游玩版本：${modeLabel}`;
    if (root.Recipes && root.Recipes.length) {
        const tree = profileDiv('craft-tree');
        tree.appendChild(buildCraftNodeEl(root, 'r', 0));
        treeCard.appendChild(tree);
    } else {
        const mismatch = !!root.Source && root.Source !== modeLabel;
        const reason = root.Cycle ? '该物品的配方存在循环，已按基础材料处理。'
            : root.DepthLimited ? '已到展开层级上限，未继续展开。'
            : mismatch ? `当前游玩版本为「${modeLabel}」，该物品属于「${root.Source}」；严格按来源分离，不展开另一版本的配方。可在设置 → 游玩版本里切换。`
            : `该物品在「${modeLabel}」版本没有可进一步展开的合成配方，本身就是基础材料。`;
        treeCard.appendChild(profileDiv('craft-empty-note', reason));
        const rootSourceBtn = document.createElement('button');
        rootSourceBtn.type = 'button';
        rootSourceBtn.className = 'craft-source-btn';
        rootSourceBtn.textContent = '查看该物品的获取途径 →';
        rootSourceBtn.title = '查看合成、微光嬗变与掉落来源';
        rootSourceBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            openSourcesPanel(root.ID);
        });
        treeCard.appendChild(rootSourceBtn);
    }
    if (v.Truncated) {
        const warnText = v.RecipesOmitted > 0
            ? `合成树较大：部分分支因循环配方/层级上限被截断，另有 ${v.RecipesOmitted} 个可选配方未列出；可切换上方配方或查看下面的基础材料合计。`
            : '合成树较大：部分分支因循环配方、层级上限或节点数达到上限被截断；基础材料合计按当前所选配方汇总。';
        treeCard.appendChild(profileDiv('craft-warn', warnText));
    }

    // 基础材料合计
    const leavesCard = profileDiv('profile-card craft-leaves-card');
    const leavesHead = profileDiv('profile-card-head');
    const leavesTitle = document.createElement('h3');
    leavesTitle.textContent = '基础材料合计';
    const leavesNote = profileDiv('profile-card-note', `共 ${leaves.length} 种 · 同名物品已合并 · 随配方选择实时重算`);
    leavesHead.append(leavesTitle, leavesNote);
    leavesCard.appendChild(leavesHead);
    if (!leaves.length) {
        leavesCard.appendChild(profileDiv('craft-empty-note', '没有需要的基础材料'));
    } else {
        const list = profileDiv('craft-leaves');
        for (const lf of leaves) {
            const row = profileDiv('craft-leaf-row');
            const icon = makeProfileIcon(lf.ImageURL, craftNodeName(lf), 'craft-leaf-icon');
            bindPopup(icon, lf.ID);
            const main = profileDiv('craft-leaf-main');
            const nm = document.createElement('span');
            nm.className = 'craft-leaf-name';
            nm.textContent = craftNodeTitle(lf);
            const lfTags = profileDiv('craft-leaf-tags');
            if (lf.Source) lfTags.appendChild(craftTag(lf.Source));
            if (lf.Stage) lfTags.appendChild(craftTag(lf.Stage));
            if (lf.Hardmode) lfTags.appendChild(craftTag('困难模式', 'danger'));
            main.append(nm, lfTags);
            const needEl = document.createElement('span');
            needEl.className = 'craft-leaf-need';
            needEl.textContent = `×${lf.Need}`;
            const srcBtn = document.createElement('button');
            srcBtn.type = 'button';
            srcBtn.className = 'craft-source-btn';
            srcBtn.textContent = '来源';
            srcBtn.title = '查看该材料的获取途径';
            srcBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                openSourcesPanel(lf.ID);
            });
            row.append(icon, main, needEl, srcBtn);
            list.appendChild(row);
        }
        leavesCard.appendChild(list);
    }

    body.replaceChildren(targetCard, treeCard, leavesCard);
    body.scrollTop = scrollTop;

    if (focusSelectPath) {
        const selects = body.querySelectorAll('select[data-craft-path]');
        for (const s of Array.from(selects)) {
            if ((s as HTMLSelectElement).dataset.craftPath === focusSelectPath) {
                (s as HTMLSelectElement).focus();
                break;
            }
        }
    }
}

// ===== 物品图鉴面板：按当前游玩版本浏览全部带图物品，悬停看详情框、点击展开合成树 =====
let galleryOverlay: HTMLDivElement | null = null;
let galleryCloser: ((keepHistory?: boolean) => void) | null = null;

function fillGalleryFacets(select: HTMLSelectElement, facets: GalleryFacet[], allLabel: string, current: string) {
    select.replaceChildren();
    const all = document.createElement('option');
    all.value = '';
    all.textContent = allLabel;
    select.appendChild(all);
    for (const f of facets) {
        const opt = document.createElement('option');
        opt.value = f.Value;
        opt.textContent = `${f.Value}（${f.Count}）`;
        select.appendChild(opt);
    }
    select.value = facets.some(f => f.Value === current) ? current : '';
}

function openGallery(restore?: GalleryNavState) {
    rememberCurrentPanel();
    if (galleryCloser) galleryCloser(true);
    if (profileCloser) profileCloser(true);
    if (craftCloser) craftCloser(true);
    if (sourcesCloser) sourcesCloser(true);
    closeAllPopups();

    const overlay = document.createElement('div');
    overlay.className = 'modal-overlay profile-overlay gallery-overlay';
    overlay.innerHTML = `
        <div class="profile-wrap">
            <div class="profile-dialog gallery-dialog" role="dialog" aria-modal="true" aria-label="物品图鉴">
                <div class="settings-head">
                    <div>
                        <div class="settings-title">物品图鉴</div>
                        <div class="profile-subtitle">浏览当前游玩版本的全部带图物品；悬停图标看详情框，点击图标展开合成树</div>
                    </div>
                    <div class="settings-head-actions">${PANEL_BACK_BUTTON_HTML}
                        <button type="button" class="settings-icon-btn settings-close" data-role="close" title="关闭" aria-label="关闭">
                            <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                                 stroke-width="2" stroke-linecap="square">
                                <path d="M3 3l8 8M11 3l-8 8"/>
                            </svg>
                        </button>
                    </div>
                </div>
                <div class="gallery-toolbar">
                    <div class="craft-mode-bar">
                        <span class="craft-tag primary" data-role="mode-badge">当前游玩版本：${playModeLabel()}</span>
                        <span class="craft-mode-hint" data-role="count">加载中…</span>
                    </div>
                    <div class="gallery-filters">
                        <input type="text" class="picker-input gallery-search" data-role="search"
                               placeholder="搜索物品中文名或英文名（如：泰拉刃、星旋机枪）" autocomplete="off">
                        <select class="gallery-select" data-role="kind" aria-label="按类型筛选">
                            <option value="">全部类型</option>
                        </select>
                        <select class="gallery-select" data-role="stage" aria-label="按阶段筛选">
                            <option value="">全部阶段</option>
                        </select>
                    </div>
                </div>
                <div class="profile-body gallery-body">
                    <div class="gallery-grid" data-role="grid"></div>
                    <div class="gallery-more" data-role="more"></div>
                </div>
                <div class="profile-foot">
                    <div class="profile-foot-note">严格按当前游玩版本来源过滤；切换请在右上角设置 → 游玩版本</div>
                    <button type="button" class="settings-icon-btn settings-done" data-role="done" title="完成" aria-label="完成">
                        <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                             stroke-width="2.2" stroke-linecap="square" stroke-linejoin="miter">
                            <path d="M2.5 7.5l3 3 6-6.5"/>
                        </svg>
                    </button>
                </div>
            </div>
        </div>
    `;

    const searchInput = overlay.querySelector('[data-role="search"]') as HTMLInputElement;
    const kindSelect = overlay.querySelector('[data-role="kind"]') as HTMLSelectElement;
    const stageSelect = overlay.querySelector('[data-role="stage"]') as HTMLSelectElement;
    const countEl = overlay.querySelector('[data-role="count"]') as HTMLSpanElement;
    const grid = overlay.querySelector('[data-role="grid"]') as HTMLDivElement;
    const more = overlay.querySelector('[data-role="more"]') as HTMLDivElement;
    const bodyEl = overlay.querySelector('.gallery-body') as HTMLDivElement;

    // 从返回键恢复时：带回搜索词、类型/阶段筛选、已加载页数与滚动位置
    let pendingKind = restore?.kindValue ?? '';
    let pendingStage = restore?.stageValue ?? '';
    if (restore?.keyword) searchInput.value = restore.keyword;

    const PAGE_SIZE = 60;
    let seq = 0;
    let loaded: GalleryItem[] = [];
    let total = 0;
    let loading = false;
    let closed = false;
    let searchTimer: number | undefined;

    const buildTile = (it: GalleryItem): HTMLButtonElement => {
        const tile = document.createElement('button');
        tile.type = 'button';
        tile.className = 'gallery-tile';
        const name = it.NameZH || it.Name || '物品';
        tile.title = `${name} · ${it.Type || '其他'} · ${it.Stage || '未标注'}（悬停看详情，点击展开合成树）`;
        const img = document.createElement('img');
        img.className = 'gallery-icon';
        img.src = it.ImageURL;
        img.alt = name;
        img.loading = 'lazy';
        img.decoding = 'async';
        img.onerror = () => { img.style.visibility = 'hidden'; };
        const label = document.createElement('span');
        label.className = 'gallery-name';
        label.textContent = name;
        const meta = document.createElement('span');
        meta.className = 'gallery-meta';
        meta.textContent = [it.Type, it.Stage].filter(Boolean).join(' · ');
        tile.append(img, label, meta);
        bindPopup(tile, it.ID);
        tile.addEventListener('click', (e) => {
            e.stopPropagation();
            closeAllPopups();
            openCraftPanel(it.ID);
        });
        return tile;
    };

    const emptyText = () => {
        const filtering = !!searchInput.value.trim() || !!kindSelect.value || !!stageSelect.value;
        const mode = playModeLabel();
        if (filtering) {
            return `没有符合条件的物品，换个关键词或筛选条件试试。当前游玩版本：${mode}（严格按来源过滤，设置里可勾选原版 / 灾厄 / 法狗）`;
        }
        return `当前游玩版本（${mode}）下还没有可展示的图鉴物品。`;
    };

    const renderMore = () => {
        more.replaceChildren();
        if (total <= 0) {
            more.appendChild(profileDiv('gallery-empty', emptyText()));
            return;
        }
        if (loaded.length >= total) {
            more.appendChild(profileDiv('gallery-end', `已显示全部 ${total} 件`));
            return;
        }
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'gallery-more-btn';
        btn.textContent = `加载更多（已显示 ${loaded.length} / 共 ${total} 件）`;
        btn.addEventListener('click', () => { void load(false); });
        more.appendChild(btn);
    };

    const load = async (reset: boolean) => {
        if (!reset && loading) return;
        if (reset) {
            seq++;
            loaded = [];
            total = 0;
            grid.replaceChildren();
            more.replaceChildren(profileDiv('gallery-end', '加载中…'));
        } else {
            more.replaceChildren(profileDiv('gallery-end', '加载中…'));
        }
        const mySeq = seq;
        loading = true;
        const offset = reset ? 0 : loaded.length;
        const wantKind = kindSelect.value || pendingKind;
        const wantStage = stageSelect.value || pendingStage;
        let page: GalleryPage;
        try {
            page = await AssistantService.GetItemGallery(
                searchInput.value.trim(), wantKind, wantStage, offset, PAGE_SIZE);
        } catch (err) {
            console.error('加载物品图鉴失败:', err);
            if (closed || mySeq !== seq) return;
            loading = false;
            more.replaceChildren(profileDiv('gallery-empty', '图鉴加载失败，请关闭后重试。'));
            return;
        }
        if (closed || mySeq !== seq) return;
        loading = false;
        total = page.Total;
        if (reset) {
            pendingKind = '';
            pendingStage = '';
            fillGalleryFacets(kindSelect, page.Kinds ?? [], '全部类型', wantKind);
            fillGalleryFacets(stageSelect, page.Stages ?? [], '全部阶段', wantStage);
        }
        const items = page.Items ?? [];
        if (reset) grid.replaceChildren();
        const frag = document.createDocumentFragment();
        for (const it of items) frag.appendChild(buildTile(it));
        grid.appendChild(frag);
        loaded.push(...items);
        countEl.textContent = total > 0
            ? `共 ${total} 件物品（已显示 ${loaded.length} 件）`
            : `当前游玩版本：${page.ModeLabel || playModeLabel()}，没有符合条件的物品`;
        renderMore();
    };

    let onKey: (e: KeyboardEvent) => void;
    const close = (keepHistory = false) => {
        if (closed) return;
        closed = true;
        document.removeEventListener('keydown', onKey);
        if (searchTimer !== undefined) {
            clearTimeout(searchTimer);
            searchTimer = undefined;
        }
        seq++;
        if (!keepHistory) clearPanelHistory();
        closeAllPopups();
        overlay.remove();
        if (galleryOverlay === overlay) {
            galleryOverlay = null;
            galleryNavState = null;
        }
        if (galleryCloser === close) galleryCloser = null;
        galleryBtn.focus();
    };
    onKey = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            close();
        }
    };

    (overlay.querySelector('[data-role="back"]') as HTMLButtonElement).addEventListener('click', goBackOneLevel);
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).addEventListener('click', () => close());
    (overlay.querySelector('[data-role="done"]') as HTMLButtonElement).addEventListener('click', () => close());
    searchInput.addEventListener('input', () => {
        if (searchTimer !== undefined) clearTimeout(searchTimer);
        searchTimer = window.setTimeout(() => {
            searchTimer = undefined;
            void load(true);
        }, 220);
    });
    kindSelect.addEventListener('change', () => { void load(true); });
    stageSelect.addEventListener('change', () => { void load(true); });
    overlay.addEventListener('click', (e) => {
        if (e.target === overlay) close();
    });
    document.addEventListener('keydown', onKey);
    document.body.appendChild(overlay);
    galleryOverlay = overlay;
    galleryCloser = close;
    galleryNavState = () => ({
        keyword: searchInput.value.trim(),
        kindValue: kindSelect.value || pendingKind,
        stageValue: stageSelect.value || pendingStage,
        loadedCount: loaded.length,
        scrollTop: bodyEl.scrollTop,
    });
    void (async () => {
        await load(true);
        if (closed || !restore) return;
        const baseSeq = seq;
        const target = restore.loadedCount;
        while (!closed && seq === baseSeq && loaded.length > 0 && loaded.length < target && loaded.length < total) {
            const before = loaded.length;
            await load(false);
            if (loaded.length === before) break;
        }
        if (!closed && seq === baseSeq && restore.scrollTop > 0) {
            bodyEl.scrollTop = restore.scrollTop;
            // 图片懒加载完成后高度可能微调，下一帧再校准一次滚动位置
            requestAnimationFrame(() => {
                if (!closed && seq === baseSeq) bodyEl.scrollTop = restore.scrollTop;
            });
        }
    })();
    searchInput.focus();
}

function openCraftPanel(itemID?: number, restore?: { quantity?: number; selections?: Record<string, number> }) {
    // 记录来处（图鉴 / 获取途径 / 冒险存档 / 上一个合成目标），供右上角返回键回到上一级
    rememberCurrentPanel();
    // 复用已有面板时先收掉旧的（同时移除旧键盘监听）；保留历史栈
    if (craftCloser) craftCloser(true);
    if (galleryCloser) galleryCloser(true);
    if (sourcesCloser) sourcesCloser(true);
    // 若冒险存档面板开着（从其中物品悬浮框展开合成树），先正常关闭它，避免两个面板叠加
    if (profileCloser) profileCloser(true);

    closeAllPopups();
    craftSeq++;
    craftSearchSeq++;
    if (craftSearchTimer !== undefined) {
        clearTimeout(craftSearchTimer);
        craftSearchTimer = undefined;
    }
    craftTree = null;
    craftItemID = itemID && itemID > 0 ? itemID : 0;
    const restoredQty = restore && restore.quantity && restore.quantity > 0
        ? Math.min(Math.round(restore.quantity), CRAFT_QTY_MAX) : 1;
    craftQuantity = restoredQty;
    craftSelections = restore && restore.selections ? { ...restore.selections } : {};

    const overlay = document.createElement('div');
    overlay.className = 'modal-overlay profile-overlay craft-overlay';
    overlay.innerHTML = `
        <div class="profile-wrap">
            <div class="profile-dialog craft-dialog" role="dialog" aria-modal="true" aria-label="合成树">
                <div class="settings-head">
                    <div>
                        <div class="settings-title">合成树 / 材料规划</div>
                        <div class="profile-subtitle">逐层拆解配方到基础材料，按目标数量换算合成次数；只做规划，不记录背包库存</div>
                    </div>
                    <div class="settings-head-actions">${PANEL_BACK_BUTTON_HTML}
                        <button type="button" class="settings-icon-btn settings-close" data-role="close" title="关闭" aria-label="关闭">
                            <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                                 stroke-width="2" stroke-linecap="square">
                                <path d="M3 3l8 8M11 3l-8 8"/>
                            </svg>
                        </button>
                    </div>
                </div>
                <div class="craft-toolbar">
                    <div class="craft-mode-bar">
                        <span class="craft-tag primary" data-role="mode-badge">当前游玩版本：${playModeLabel()}</span>
                        <span class="craft-mode-hint">严格按来源过滤：只展开当前版本的配方与材料；切换请在右上角设置 → 游玩版本</span>
                    </div>
                    <div class="craft-search">
                        <input type="text" class="picker-input" data-role="search"
                               placeholder="搜索目标物品中文名（如：泰拉刃、星旋机枪）" autocomplete="off">
                        <div class="craft-search-results" data-role="search-results" hidden></div>
                    </div>
                    <div class="craft-qty" data-role="qty-wrap" hidden>
                        <span class="craft-qty-label">目标数量</span>
                        <button type="button" class="craft-qty-btn" data-role="qty-minus" title="减少 1（按住 Shift 一次减 10）">−</button>
                        <input type="number" class="craft-qty-input" data-role="qty-input" min="1" max="9999" value="1" inputmode="numeric" aria-label="目标数量">
                        <button type="button" class="craft-qty-btn" data-role="qty-plus" title="增加 1（按住 Shift 一次加 10）">＋</button>
                    </div>
                </div>
                <div class="profile-body craft-body" data-role="craft-body"></div>
                <div class="profile-foot">
                    <button type="button" class="craft-copy" data-role="copy" disabled>复制材料清单</button>
                    <div class="profile-foot-note">多个配方可逐节点切换，数量变化会自动重算</div>
                    <button type="button" class="settings-icon-btn settings-done" data-role="done" title="完成" aria-label="完成">
                        <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                             stroke-width="2.2" stroke-linecap="square" stroke-linejoin="miter">
                            <path d="M2.5 7.5l3 3 6-6.5"/>
                        </svg>
                    </button>
                </div>
            </div>
        </div>
    `;

    const searchInput = overlay.querySelector('[data-role="search"]') as HTMLInputElement;
    const searchResults = overlay.querySelector('[data-role="search-results"]') as HTMLDivElement;
    const searchWrap = overlay.querySelector('.craft-search') as HTMLDivElement;
    const qtyInput = overlay.querySelector('[data-role="qty-input"]') as HTMLInputElement;
    const copyBtn = overlay.querySelector('[data-role="copy"]') as HTMLButtonElement;

    const hideSearchResults = () => {
        searchResults.hidden = true;
        searchResults.replaceChildren();
    };
    const showSearchHint = (text: string) => {
        searchResults.hidden = false;
        searchResults.replaceChildren(profileDiv('picker-empty', text));
    };

    const commitQty = (raw: string) => {
        let q = Math.round(Number(raw));
        if (!Number.isFinite(q) || q < 1) q = 1;
        if (q > CRAFT_QTY_MAX) q = CRAFT_QTY_MAX;
        qtyInput.value = String(q);
        if (q === craftQuantity) return;
        craftQuantity = q;
        loadCraftTree();
    };

    let onKey: (e: KeyboardEvent) => void;
    const close = (keepHistory = false) => {
        document.removeEventListener('keydown', onKey);
        if (craftSearchTimer !== undefined) {
            clearTimeout(craftSearchTimer);
            craftSearchTimer = undefined;
        }
        craftSearchSeq++;
        craftSeq++;
        overlay.remove();
        if (craftOverlay === overlay) craftOverlay = null;
        if (craftCloser === close) craftCloser = null;
        if (!keepHistory) clearPanelHistory();
        craftTree = null;
        closeAllPopups();
        craftBtn.focus();
    };
    onKey = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            if (!searchResults.hidden && searchResults.childElementCount) {
                hideSearchResults();
                return;
            }
            close();
        }
    };

    (overlay.querySelector('[data-role="back"]') as HTMLButtonElement).addEventListener('click', goBackOneLevel);
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).addEventListener('click', () => close());
    (overlay.querySelector('[data-role="done"]') as HTMLButtonElement).addEventListener('click', () => close());

    (overlay.querySelector('[data-role="qty-minus"]') as HTMLButtonElement).addEventListener('click', (e) => {
        if (craftItemID <= 0) return;
        commitQty(String(craftQuantity - (e.shiftKey ? 10 : 1)));
    });
    (overlay.querySelector('[data-role="qty-plus"]') as HTMLButtonElement).addEventListener('click', (e) => {
        if (craftItemID <= 0) return;
        commitQty(String(craftQuantity + (e.shiftKey ? 10 : 1)));
    });
    qtyInput.addEventListener('change', () => commitQty(qtyInput.value));
    qtyInput.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
            e.preventDefault();
            commitQty(qtyInput.value);
            qtyInput.blur();
        }
    });

    searchInput.addEventListener('input', () => {
        const kw = searchInput.value.trim();
        if (craftSearchTimer !== undefined) clearTimeout(craftSearchTimer);
        const seq = ++craftSearchSeq;
        if (!kw) {
            hideSearchResults();
            return;
        }
        showSearchHint('搜索中…');
        craftSearchTimer = window.setTimeout(() => {
            AssistantService.SearchProfileItems(kw).then(items => {
                if (seq !== craftSearchSeq || craftOverlay !== overlay) return;
                const list = items || [];
                if (!list.length) {
                    showSearchHint(`没找到相关物品，换个更短的名字试试（当前游玩版本：${playModeLabel()}，严格按来源过滤；可先在设置 → 游玩版本里勾选对应版本）`);
                    return;
                }
                searchResults.hidden = false;
                searchResults.replaceChildren();
                for (const item of list) {
                    const row = document.createElement('button');
                    row.type = 'button';
                    row.className = 'picker-item';
                    row.appendChild(makeProfileIcon(item.ImageURL, profileName(item), 'picker-icon'));
                    const text = document.createElement('span');
                    text.className = 'picker-text';
                    const nm = document.createElement('span');
                    nm.className = 'picker-name';
                    nm.textContent = profileName(item);
                    const meta = document.createElement('span');
                    meta.className = 'picker-meta';
                    meta.textContent = [item.Type, item.Stage].filter(Boolean).join(' · ') || '物品';
                    text.append(nm, meta);
                    row.appendChild(text);
                    row.addEventListener('click', () => {
                        hideSearchResults();
                        searchInput.value = '';
                        selectCraftTarget(item.ID);
                    });
                    searchResults.appendChild(row);
                }
            }).catch(err => {
                if (seq !== craftSearchSeq || craftOverlay !== overlay) return;
                console.error('搜索合成目标失败:', err);
                showSearchHint('搜索失败，请重试');
            });
        }, 220);
    });

    copyBtn.addEventListener('click', async () => {
        if (!craftTree) return;
        const leaves = computeCraftLeaves(craftTree.Target);
        const ok = await copyText(buildCraftCopyText(craftTree, leaves));
        showToast(ok ? '已复制材料清单' : '复制失败，请重试');
    });

    overlay.addEventListener('click', (e) => {
        if (e.target === overlay) {
            close();
            return;
        }
        if (!searchWrap.contains(e.target as Node)) hideSearchResults();
    });
    document.addEventListener('keydown', onKey);
    document.body.appendChild(overlay);
    craftOverlay = overlay;
    craftCloser = close;
    syncCraftQtyUI();

    if (craftItemID > 0) {
        loadCraftTree();
    } else {
        const body = craftBodyEl();
        body?.replaceChildren(profileDiv('craft-empty', `在上面的搜索框输入目标物品的中文名，开始拆解配方与规划材料；也可以在聊天里悬停物品，点「展开合成树 →」直接打开。当前游玩版本：${playModeLabel()}（严格按来源过滤，设置里可勾选原版 / 灾厄 / 法狗）。`));
        setCraftCopyEnabled(false);
        searchInput.focus();
    }
}

craftBtn.addEventListener('click', () => openCraftPanel());
galleryBtn.addEventListener('click', () => openGallery());


// ===== 获取途径卡面板：合成摘要 + 微光嬗变 + 怪物掉落（概率条）+ 获取建议 =====
// 与悬浮框分工：悬浮框只做物品本体速览；点击悬浮框/合成树里的按钮后，以独立大面板展示获取途径。
let sourcesOverlay: HTMLDivElement | null = null;
let sourcesCloser: ((keepHistory?: boolean) => void) | null = null;
let sourcesItemID = 0;

function sourceDropName(d: { NPCNameZH?: string; NPCName?: string; NPCID: number }): string {
    return (d.NPCNameZH || d.NPCName || `怪物 #${d.NPCID}`).trim();
}

function buildSourcesCopyText(v: ItemSourcesView): string {
    const lines: string[] = [];
    lines.push(`获取途径：${craftNodeTitle(v)}`);
    lines.push(`游玩版本：${v.ModeLabel || playModeLabel()}（严格按来源过滤）`);
    if (v.DifficultyLabel || v.Difficulty) {
        lines.push(`掉落难度：${v.DifficultyLabel || playDifficultyLabel(v.Difficulty)}`);
    }
    if (v.Type || v.Stage || v.Source) {
        lines.push(`标签：${[v.Type, v.Stage, v.Source].filter(Boolean).join(' · ')}`);
    }
    if (v.Advice) lines.push(`获取建议：${v.Advice}`);
    lines.push('【合成】');
    if (!v.Crafts || !v.Crafts.length) {
        lines.push('- 当前版本没有普通合成配方');
    } else {
        for (const rc of v.Crafts) {
            const station = rc.Station || '徒手合成';
            const ings = (rc.Ingredients || []).map(ing => `${craftNodeTitle(ing)}×${ing.Count}`).join(' + ');
            lines.push(`- 在${station}合成（每次产出 ${rc.ResultCount} 个）：${ings || '无材料记录'}`);
        }
    }
    if (v.Shimmers && v.Shimmers.length) {
        lines.push('【微光嬗变】（不参与普通合成树）');
        for (const rc of v.Shimmers) {
            const ings = (rc.Ingredients || []).map(ing => `${craftNodeTitle(ing)}×${ing.Count}`).join(' + ');
            lines.push(`- 微光嬗变（每次产出 ${rc.ResultCount} 个）：${ings || '无材料记录'}`);
        }
    }
    if (v.Drops && v.Drops.length) {
        lines.push('【掉落】');
        for (const d of v.Drops) {
            const qty = d.QuantityMax > d.QuantityMin ? `${d.QuantityMin}-${d.QuantityMax}` : `${d.QuantityMin}`;
            const diff = [d.Normal ? '普通' : '', d.Expert ? '专家' : '', d.Master ? '大师' : ''].filter(Boolean).join('/');
            const tags = [d.Kind || '怪物', d.NPCStage].filter(Boolean).join('·');
            const note = d.RateNote ? `（${d.RateNote}）` : '';
            lines.push(`- ${sourceDropName(d)}（${tags}）：数量 ${qty}，掉率 ${d.RateText || '未标注'}${diff ? `（适用难度 ${diff}）` : ''}${note}`);
        }
    } else {
        lines.push('【掉落】当前版本没有掉落记录');
    }
    return lines.join('\n');
}

function buildSourceIngredientEl(ing: DetailIngredient): HTMLSpanElement {
    const chip = document.createElement('span');
    chip.className = 'source-ing-chip';
    const icon = makeProfileIcon(ing.ImageURL, craftNodeName(ing), 'source-ing-icon');
    const nm = document.createElement('span');
    nm.className = 'source-ing-name';
    nm.textContent = craftNodeName(ing);
    const cnt = document.createElement('span');
    cnt.className = 'source-ing-count';
    cnt.textContent = `×${ing.Count}`;
    chip.append(icon, nm, cnt);
    bindPopup(chip, ing.ID);
    return chip;
}

function buildSourceRecipeRow(itemID: number, rc: ItemSourceRecipe): HTMLDivElement {
    const row = profileDiv('source-recipe-row');
    const head = profileDiv('source-recipe-head');
    head.appendChild(craftTag(rc.Shimmer ? '微光嬗变' : (rc.Station || '徒手合成'), rc.Shimmer ? 'info' : 'primary'));
    const calc = document.createElement('span');
    calc.className = 'source-recipe-calc';
    calc.textContent = `每次产出 ${rc.ResultCount} 个`;
    head.appendChild(calc);
    if (rc.Source && !rc.Shimmer) head.appendChild(craftTag(rc.Source));
    if (!rc.Shimmer) {
        const treeBtn = document.createElement('button');
        treeBtn.type = 'button';
        treeBtn.className = 'popup-craft-btn source-tree-btn';
        treeBtn.textContent = '展开合成树 →';
        treeBtn.title = '打开合成树 / 材料规划面板';
        treeBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            openCraftPanel(itemID);
        });
        head.appendChild(treeBtn);
    }
    row.appendChild(head);
    const ings = rc.Ingredients || [];
    if (ings.length) {
        const list = profileDiv('source-ingredients');
        ings.forEach((ing, i) => {
            if (i > 0) {
                const plus = document.createElement('span');
                plus.className = 'source-ing-plus';
                plus.textContent = '+';
                list.appendChild(plus);
            }
            list.appendChild(buildSourceIngredientEl(ing));
        });
        row.appendChild(list);
    } else {
        row.appendChild(profileDiv('craft-empty-note', '配方里没有列出材料'));
    }
    if (rc.Shimmer) {
        row.appendChild(profileDiv('craft-empty-note', '微光嬗变：在微光池中转化，不属于普通合成，不参与合成树'));
    }
    return row;
}

function buildSourceDropRow(d: ItemSourceDrop): HTMLDivElement {
    const row = profileDiv('source-drop-row');
    const icon = makeProfileIcon(d.NPCImageURL, sourceDropName(d), 'source-drop-icon');
    icon.title = sourceDropName(d);
    const main = profileDiv('source-drop-main');
    const top = profileDiv('source-drop-top');
    const nameText = sourceDropName(d);
    if (d.NPCSourceURL) {
        const link = document.createElement('a');
        link.className = 'source-drop-name source-drop-link';
        link.href = d.NPCSourceURL;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        link.textContent = `${nameText} ↗`;
        link.title = '在 Wiki 查看该怪物';
        top.appendChild(link);
    } else {
        const name = document.createElement('span');
        name.className = 'source-drop-name';
        name.textContent = nameText;
        top.appendChild(name);
    }
    top.appendChild(craftTag(d.IsBoss ? '首领' : (d.Kind || '怪物'), d.IsBoss ? 'danger' : 'info'));
    if (d.NPCStage) top.appendChild(craftTag(d.NPCStage));
    const diff = [d.Normal ? '普通' : '', d.Expert ? '专家' : '', d.Master ? '大师' : ''].filter(Boolean);
    if (diff.length) top.appendChild(craftTag(diff.join('/')));

    const meta = profileDiv('source-drop-meta');
    const qty = d.QuantityMax > d.QuantityMin ? `${d.QuantityMin}-${d.QuantityMax}` : `${d.QuantityMin}`;
    const qtyEl = document.createElement('span');
    qtyEl.className = 'source-drop-qty';
    qtyEl.textContent = `数量 ${qty}`;
    const rateWrap = profileDiv('source-rate');
    const rateText = document.createElement('span');
    rateText.className = 'source-rate-text';
    rateText.textContent = d.RateText || '掉率未标注';
    rateText.title = d.RateTextFull || d.RateText || '掉率未标注';
    const rateBar = profileDiv('source-rate-bar');
    const pct = d.RatePercent;
    if (typeof pct === 'number' && pct >= 0) {
        const fill = document.createElement('span');
        fill.className = 'source-rate-fill ' + (pct >= 50 ? 'high' : pct >= 10 ? 'mid' : 'low');
        fill.style.width = `${Math.max(3, Math.min(100, pct))}%`;
        rateBar.appendChild(fill);
        rateBar.title = `${playDifficultyLabel()}难度掉率约 ${pct}%`;
    } else {
        rateBar.classList.add('unknown');
        rateBar.title = '掉率文本未包含百分比';
    }
    rateWrap.append(rateText, rateBar);
    if (d.RateNote) {
        const noteEl = document.createElement('span');
        noteEl.className = 'source-rate-note';
        noteEl.textContent = d.RateNote;
        rateWrap.appendChild(noteEl);
    }
    meta.append(qtyEl, rateWrap);
    main.append(top, meta);
    row.append(icon, main);
    return row;
}

function renderSourcesBody(overlay: HTMLDivElement, view: ItemSourcesView) {
    const body = overlay.querySelector('[data-role="sources-body"]') as HTMLDivElement;
    const badge = overlay.querySelector('[data-role="mode-badge"]');
    if (badge) badge.textContent = `当前游玩版本：${view.ModeLabel || playModeLabel()} · 难度：${view.DifficultyLabel || playDifficultyLabel(view.Difficulty)}`;

    const targetCard = profileDiv('profile-card sources-target-card');
    const icon = makeProfileIcon(view.ImageURL, craftNodeName(view), 'craft-target-icon');
    bindPopup(icon, view.ID);
    const info = profileDiv('sources-target-info');
    const nameEl = document.createElement('h2');
    nameEl.className = 'craft-target-name';
    nameEl.textContent = craftNodeTitle(view);
    const tags = profileDiv('craft-target-tags');
    if (view.Type) tags.appendChild(craftTag(view.Type));
    if (view.Stage) tags.appendChild(craftTag(view.Stage));
    if (view.Source) tags.appendChild(craftTag(view.Source));
    if (view.SourceURL) {
        const link = document.createElement('a');
        link.className = 'source-wiki-link';
        link.href = view.SourceURL;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        link.textContent = '查看 Wiki ↗';
        tags.appendChild(link);
    }
    info.append(nameEl, tags);
    if (view.Advice) {
        const advice = profileDiv('sources-advice');
        const label = document.createElement('span');
        label.className = 'sources-advice-label';
        label.textContent = '获取建议';
        const text = document.createElement('span');
        text.className = 'sources-advice-text';
        text.textContent = view.Advice;
        advice.append(label, text);
        info.appendChild(advice);
    }
    const counts: string[] = [];
    if (view.Crafts && view.Crafts.length) counts.push(`合成 ${view.Crafts.length} 种`);
    if (view.Shimmers && view.Shimmers.length) counts.push(`微光嬗变 ${view.Shimmers.length} 种`);
    if (view.Drops && view.Drops.length) counts.push(`掉落 ${view.Drops.length} 条`);
    if (counts.length) info.appendChild(profileDiv('sources-counts', counts.join(' · ')));
    targetCard.append(icon, info);

    const cards: HTMLElement[] = [targetCard];
    const crafts = view.Crafts || [];
    if (crafts.length) {
        const card = profileDiv('profile-card source-section');
        const head = profileDiv('profile-card-head');
        const h3 = document.createElement('h3');
        h3.textContent = '合成';
        const note = profileDiv('profile-card-note', '按当前游玩版本过滤 · 这里只保留摘要，逐层拆解请点「展开合成树」');
        head.append(h3, note);
        card.appendChild(head);
        const list = profileDiv('source-recipe-list');
        for (const rc of crafts) list.appendChild(buildSourceRecipeRow(view.ID, rc));
        card.appendChild(list);
        cards.push(card);
    }
    const shimmers = view.Shimmers || [];
    if (shimmers.length) {
        const card = profileDiv('profile-card source-section');
        const head = profileDiv('profile-card-head');
        const h3 = document.createElement('h3');
        h3.textContent = '微光嬗变';
        const note = profileDiv('profile-card-note', '微光池中转化，不属于普通合成，不参与合成树');
        head.append(h3, note);
        card.appendChild(head);
        const list = profileDiv('source-recipe-list');
        for (const rc of shimmers) list.appendChild(buildSourceRecipeRow(view.ID, rc));
        card.appendChild(list);
        cards.push(card);
    }
    const drops = view.Drops || [];
    if (drops.length) {
        const card = profileDiv('profile-card source-section');
        const head = profileDiv('profile-card-head');
        const h3 = document.createElement('h3');
        h3.textContent = '怪物掉落';
        const diffLabel = view.DifficultyLabel || playDifficultyLabel(view.Difficulty);
        const note = profileDiv('profile-card-note', `共 ${drops.length} 条 · 按阶段与掉率排序 · 已按${diffLabel}难度取档位，旧平台限定已过滤`);
        head.append(h3, note);
        card.appendChild(head);
        const list = profileDiv('source-drop-list');
        for (const d of drops) list.appendChild(buildSourceDropRow(d));
        card.appendChild(list);
        cards.push(card);
    }
    if (cards.length === 1) {
        const empty = profileDiv('profile-card sources-empty-card');
        empty.appendChild(profileDiv('craft-empty-note',
            `当前游玩版本（${view.ModeLabel || playModeLabel()}）暂未收录该物品的合成、微光嬗变或掉落途径；可查看 Wiki 或切换游玩版本后再查。`));
        cards.push(empty);
    }
    body.replaceChildren(...cards);
}

function openSourcesPanel(itemID: number, restoreScrollTop = 0) {
    if (!itemID || itemID <= 0) return;
    rememberCurrentPanel();
    if (sourcesCloser) sourcesCloser(true);
    if (craftCloser) craftCloser(true);
    if (galleryCloser) galleryCloser(true);
    if (profileCloser) profileCloser(true);
    closeAllPopups();

    const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const overlay = document.createElement('div');
    overlay.className = 'modal-overlay profile-overlay sources-overlay';
    overlay.innerHTML = `
        <div class="profile-wrap">
            <div class="profile-dialog sources-dialog" role="dialog" aria-modal="true" aria-label="获取途径">
                <div class="settings-head">
                    <div>
                        <div class="settings-title">获取途径</div>
                        <div class="profile-subtitle">汇总当前游玩版本的合成、微光嬗变与怪物掉落；悬浮图标看物品详情</div>
                    </div>
                    <div class="settings-head-actions">${PANEL_BACK_BUTTON_HTML}
                        <button type="button" class="settings-icon-btn settings-close" data-role="close" title="关闭" aria-label="关闭">
                            <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                                 stroke-width="2" stroke-linecap="square">
                                <path d="M3 3l8 8M11 3l-8 8"/>
                            </svg>
                        </button>
                    </div>
                </div>
                <div class="sources-toolbar">
                    <div class="craft-mode-bar">
                        <span class="craft-tag primary" data-role="mode-badge">当前游玩版本：${playModeLabel()}</span>
                        <span class="craft-mode-hint">严格按来源过滤：只展示当前版本的配方与掉落；切换请在右上角设置 → 游玩版本</span>
                    </div>
                    <div class="source-difficulty-bar">
                        <span class="source-difficulty-label">掉落难度</span>
                        <div class="source-difficulty-options" data-role="difficulty"></div>
                        <span class="source-difficulty-hint">切换后掉率与获取建议按该难度取对应档位</span>
                    </div>
                </div>
                <div class="profile-body sources-body" data-role="sources-body"></div>
                <div class="profile-foot">
                    <button type="button" class="craft-copy" data-role="copy" disabled>复制获取途径</button>
                    <div class="profile-foot-note">悬浮框看物品本体，这里看怎么拿到</div>
                    <button type="button" class="settings-icon-btn settings-done" data-role="done" title="完成" aria-label="完成">
                        <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                             stroke-width="2.2" stroke-linecap="square" stroke-linejoin="miter">
                            <path d="M2.5 7.5l3 3 6-6.5"/>
                        </svg>
                    </button>
                </div>
            </div>
        </div>
    `;

    const body = overlay.querySelector('[data-role="sources-body"]') as HTMLDivElement;
    const copyBtn = overlay.querySelector('[data-role="copy"]') as HTMLButtonElement;
    let view: ItemSourcesView | null = null;
    let seq = 0;
    let closed = false;
    let onKey: (e: KeyboardEvent) => void;

    const close = (keepHistory = false) => {
        if (closed) return;
        closed = true;
        seq++;
        document.removeEventListener('keydown', onKey);
        if (!keepHistory) clearPanelHistory();
        closeAllPopups();
        overlay.remove();
        if (sourcesOverlay === overlay) {
            sourcesOverlay = null;
            sourcesItemID = 0;
        }
        if (sourcesCloser === close) sourcesCloser = null;
        if (prevFocus && document.contains(prevFocus)) prevFocus.focus();
    };
    onKey = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            close();
        }
    };

    let pendingScrollTop = restoreScrollTop;
    const load = () => {
        const mySeq = ++seq;
        view = null;
        copyBtn.disabled = true;
        body.replaceChildren(profileDiv('picker-empty', '正在整理获取途径…'));
        AssistantService.GetItemSourcesForDifficulty(itemID, playDifficulty)
            .then(v => {
                if (closed || mySeq !== seq) return;
                view = v;
                copyBtn.disabled = false;
                renderSourcesBody(overlay, v);
                if (pendingScrollTop > 0) {
                    body.scrollTop = pendingScrollTop;
                }
                pendingScrollTop = 0;
            })
            .catch(err => {
                if (closed || mySeq !== seq) return;
                console.error('加载获取途径失败:', err);
                const msg = err instanceof Error ? err.message : String(err);
                const box = profileDiv('craft-error');
                box.appendChild(profileDiv('craft-error-text', `加载获取途径失败：${msg}`));
                const retry = document.createElement('button');
                retry.type = 'button';
                retry.className = 'loadout-add';
                retry.textContent = '重试';
                retry.addEventListener('click', () => load());
                box.appendChild(retry);
                body.replaceChildren(box);
            });
    };

    // 难度切换：立即按所选难度重新拉取掉落与获取建议
    const diffBox = overlay.querySelector('[data-role="difficulty"]') as HTMLDivElement;
    const diffBtns: HTMLButtonElement[] = [];
    const refreshDiffBtns = () => {
        diffBtns.forEach((b, j) =>
            b.classList.toggle('active', PLAY_DIFFICULTY_OPTIONS[j].value === playDifficulty));
    };
    PLAY_DIFFICULTY_OPTIONS.forEach(opt => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'source-difficulty-btn';
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            if (playDifficulty === opt.value) return;
            pendingScrollTop = body.scrollTop;
            applyPlayDifficulty(opt.value).then(() => {
                refreshDiffBtns();
                load();
            });
        });
        diffBtns.push(btn);
        diffBox.appendChild(btn);
    });
    refreshDiffBtns();

    (overlay.querySelector('[data-role="back"]') as HTMLButtonElement).addEventListener('click', goBackOneLevel);
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).addEventListener('click', () => close());
    (overlay.querySelector('[data-role="done"]') as HTMLButtonElement).addEventListener('click', () => close());
    copyBtn.addEventListener('click', async () => {
        if (!view) return;
        const ok = await copyText(buildSourcesCopyText(view));
        showToast(ok ? '已复制获取途径' : '复制失败，请重试');
    });
    overlay.addEventListener('click', (e) => {
        if (e.target === overlay) close();
    });
    document.addEventListener('keydown', onKey);
    document.body.appendChild(overlay);
    sourcesOverlay = overlay;
    sourcesCloser = close;
    sourcesItemID = itemID;
    load();
}


// ===== 设置面板：字体档位 / 对话记忆轮数 / 关于（修改立即生效并本地保存） =====
let settingsOverlay: HTMLDivElement | null = null;
let settingsCloser: ((keepHistory?: boolean) => void) | null = null;

// 顶栏记忆提示：数字只显示「已用/上限」，从 0 往上涨；
// 颜色按剩余比例判断：剩余 <= 1/5 红色，<= 3/5 黄色，否则绿色；上限为 0 时固定绿色 0/0
function memoryDisplay(usedRounds: number, maxRounds: number): { text: string; color: 'green' | 'yellow' | 'red' } {
    if (maxRounds <= 0) return { text: '0/0', color: 'green' };
    const used = Math.min(Math.max(usedRounds, 0), maxRounds);
    const remaining = maxRounds - used;
    const ratio = remaining / maxRounds;
    const color = ratio <= 0.2 ? 'red' : ratio <= 0.6 ? 'yellow' : 'green';
    return { text: `${used}/${maxRounds}`, color };
}

function updateMemoryIndicator(usedRounds: number) {
    const status = memoryDisplay(usedRounds, historyRounds);
    memoryLightEl.className = `memory-light ${status.color}`;
    memoryTextEl.textContent = status.text;
}

function refreshMemoryIndicator() {
    AssistantService.GetHistoryRounds()
        .then(used => updateMemoryIndicator(used))
        .catch(err => console.error('读取记忆状态失败:', err));
}

function openSettings(restoreScrollTop = 0) {
    if (settingsOverlay) return;
    rememberCurrentPanel();

    const overlay = document.createElement('div');
    overlay.className = 'modal-overlay';
    overlay.innerHTML = `
        <div class="settings-wrap">
            <div class="settings-dialog" role="dialog" aria-modal="true">
                <div class="settings-head">
                    <div class="settings-title">设置</div>
                    <div class="settings-head-actions">${PANEL_BACK_BUTTON_HTML}
                        <button class="settings-icon-btn settings-close" data-role="close" title="关闭" aria-label="关闭">
                            <svg viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor"
                                 stroke-width="2" stroke-linecap="square">
                                <path d="M3 3l8 8M11 3l-8 8"/>
                            </svg>
                        </button>
                    </div>
                </div>
                <div class="settings-body">
                    <section class="settings-section">
                        <h3>界面显示</h3>
                        <div class="settings-label">字体大小<span class="settings-hint">点击立即生效</span></div>
                        <div class="seg-options" data-role="fonts"></div>
                        <div class="settings-preview">示例：铜短剑由 6 个铜锭在铁砧合成。</div>
                    </section>
                    <section class="settings-section">
                        <h3>回答语言</h3>
                        <div class="settings-label">小助手回答使用的语言<span class="settings-hint">切换后立即生效</span></div>
                        <div class="seg-options" data-role="language"></div>
                        <div class="settings-note">目前支持简体中文与 English 两种：中文模式整段回答只用中文、不夹带英文；英文模式整段用英文。</div>
                    </section>
                    <section class="settings-section">
                        <h3>游玩版本</h3>
                        <div class="settings-label">你装了哪些内容？可多选共存<span class="settings-hint">切换后立即生效</span></div>
                        <div class="seg-options" data-role="playmode"></div>
                        <div class="settings-note">默认只勾「灾厄」。可同时勾选多个（如原版+灾厄+法狗），合成树与聊天查询只展示已勾选版本的数据，未勾选版本的配方、材料与同名条目不会混入。至少保留一个；点最后一个已选项不会取消。改了之后重新打开合成树或提问即按新设置。</div>
                    </section>
                    <section class="settings-section">
                        <h3>游玩难度</h3>
                        <div class="settings-label">查看掉率时按哪个难度取档位<span class="settings-hint">切换后立即生效</span></div>
                        <div class="seg-options" data-role="playdifficulty"></div>
                        <div class="settings-note">选中难度后，获取途径卡与聊天里的掉率会取对应档位（如断裂英雄剑：普通 25%、专家/大师 43.75%）；纯旧平台（前代主机版/3DS版）限定掉落默认不混入。</div>
                    </section>
                    <section class="settings-section">
                        <h3>对话记忆</h3>
                        <div class="settings-label settings-label-row">
                            <span>记住最近几轮问答<span class="settings-hint">0 轮表示不带上下文</span></span>
                            <button class="switch-btn" data-role="memory-toggle" role="switch" aria-checked="true"
                                    title="显示 / 隐藏右上角剩余记忆提示" aria-label="显示剩余记忆提示">
                                <span class="switch-thumb"></span>
                            </button>
                        </div>
                        <div class="seg-options" data-role="history"></div>
                        <div class="settings-note">轮数越多追问越连贯，但每次发送给模型的 token 也越多；修改后立即生效，已有历史会按新轮数裁剪。</div>
                    </section>
                    <section class="settings-section">
                        <h3>识图诊断</h3>
                        <div class="settings-note">识图没反应时，点这里用一张小测试图真正调用一次视觉模型，看配置对不对。</div>
                        <button class="seg-btn vision-test-btn" data-role="vision-test">测试识图连接</button>
                        <div class="vision-test-result" data-role="vision-result" hidden></div>
                    </section>
                    <section class="settings-section">
                        <h3>模型配置</h3>
                        <div class="settings-label">自己填 API Key（发给朋友时让他们在这里填）<span class="settings-hint">保存后立即生效</span></div>
                        <div class="settings-note">留空的输入框表示保留原值。Key 明文保存在本机 %APPDATA%/Terraria_helper/config.json，别在公用电脑上填。</div>
                        <div class="api-config-grid">
                            <label class="api-field"><span>文本 API Key</span><input type="password" class="picker-input" data-role="cfg-text-key" placeholder="sk-..." autocomplete="off"></label>
                            <label class="api-field"><span>文本接口地址</span><input type="text" class="picker-input" data-role="cfg-text-base" placeholder="https://api.deepseek.com"></label>
                            <label class="api-field"><span>文本模型名</span><input type="text" class="picker-input" data-role="cfg-text-model" placeholder="deepseek-v4-flash"></label>
                            <label class="api-field"><span>视觉 API Key（识图用，可不填）</span><input type="password" class="picker-input" data-role="cfg-vision-key" placeholder="留空则不启用识图" autocomplete="off"></label>
                            <label class="api-field"><span>视觉接口地址</span><input type="text" class="picker-input" data-role="cfg-vision-base" placeholder="https://open.bigmodel.cn/api/paas/v4"></label>
                            <label class="api-field"><span>视觉模型名</span><input type="text" class="picker-input" data-role="cfg-vision-model" placeholder="glm-4.6v-flash"></label>
                        </div>
                        <div class="api-status" data-role="cfg-status"></div>
                        <button class="seg-btn api-save-btn" data-role="cfg-save">保存模型配置</button>
                    </section>
                    <section class="settings-section">
                        <h3>数据与更新</h3>
                        <div class="settings-note">当前数据版本 <span data-role="upd-cur">—</span> · 应用 v<span data-role="upd-app">0.2.0</span>。更新只替换知识库，玩家存档与 API Key 不受影响。</div>
                        <label class="api-field"><span>更新源地址（可选，填 update.json 的链接）</span><input type="text" class="picker-input" data-role="upd-url" placeholder="https://.../update.json"></label>
                        <div class="api-status" data-role="upd-status"></div>
                        <button class="seg-btn api-save-btn" data-role="upd-check">检查更新</button>
                        <button class="seg-btn api-save-btn" data-role="upd-save-source">保存更新源</button>
                        <button class="seg-btn api-save-btn" data-role="upd-apply" hidden>立即下载新数据</button>
                    </section>
                    <section class="settings-section">
                        <h3>关于</h3>
                        <div class="about-app">Terraria 小助手 <span class="about-ver">v0.2.0</span></div>
                        <div class="about-desc">本地运行的 Terraria、灾厄与 Fargo 模组资料问答助手。</div>
                        <div class="about-line">数据来源：Terraria Wiki、Calamity Mod Wiki、Calamity 汉化包、Fargo 模组 Wiki</div>
                        <div class="about-line">字体：缝合像素字体 Fusion Pixel Font（SIL OFL 1.1）</div>
                        <div class="about-line">声明：仅供个人学习与游戏参考，数据以官方 Wiki 与游戏内为准。</div>
                    </section>
                </div>
                <div class="settings-footer">
                    <span class="settings-exit-hint">按 Esc / 返回上一步 / 右上角 × 退出设置</span>
                </div>
            </div>
        </div>
    `;

    // 字体档位
    const fontBox = overlay.querySelector('[data-role="fonts"]') as HTMLDivElement;
    const fontBtns: HTMLButtonElement[] = [];
    FONT_STEPS.forEach((step, i) => {
        const btn = document.createElement('button');
        btn.className = 'seg-btn';
        btn.textContent = step.label;
        btn.addEventListener('click', () => {
            applyFontScale(i);
            fontBtns.forEach((b, j) => b.classList.toggle('active', j === fontStepIndex));
        });
        fontBtns.push(btn);
        fontBox.appendChild(btn);
    });
    fontBtns.forEach((b, j) => b.classList.toggle('active', j === fontStepIndex));

    // 回答语言：简体中文 / English
    const languageBox = overlay.querySelector('[data-role="language"]') as HTMLDivElement;
    const languageBtns: HTMLButtonElement[] = [];
    LANGUAGE_OPTIONS.forEach(opt => {
        const btn = document.createElement('button');
        btn.className = 'seg-btn';
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            applyAnswerLanguage(opt.value);
            languageBtns.forEach((b, j) =>
                b.classList.toggle('active', LANGUAGE_OPTIONS[j].value === answerLanguage));
        });
        languageBtns.push(btn);
        languageBox.appendChild(btn);
    });
    languageBtns.forEach((b, j) =>
        b.classList.toggle('active', LANGUAGE_OPTIONS[j].value === answerLanguage));

    // 游玩版本：多选共存（原版 / 灾厄 / 法狗），影响合成树与聊天工具的来源过滤
    const playModeBox = overlay.querySelector('[data-role="playmode"]') as HTMLDivElement;
    const playModeBtns: HTMLButtonElement[] = [];
    const refreshPlayModeBtns = () => {
        const set = playModeSet();
        playModeBtns.forEach((b, j) => b.classList.toggle('active', set.has(PLAY_MODE_OPTIONS[j].value)));
    };
    PLAY_MODE_OPTIONS.forEach(opt => {
        const btn = document.createElement('button');
        btn.className = 'seg-btn';
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            const set = playModeSet();
            if (set.has(opt.value)) {
                if (set.size <= 1) return; // 至少保留一个版本
                set.delete(opt.value);
            } else {
                set.add(opt.value);
            }
            // 固定顺序拼接，保证 'vanilla,calamity,fargo' 稳定
            applyPlayMode(PLAY_MODE_OPTIONS.filter(o => set.has(o.value)).map(o => o.value).join(','));
            refreshPlayModeBtns();
        });
        playModeBtns.push(btn);
        playModeBox.appendChild(btn);
    });
    refreshPlayModeBtns();

    // 游玩难度：普通 / 专家 / 大师，影响掉率档位与获取建议
    const playDifficultyBox = overlay.querySelector('[data-role="playdifficulty"]') as HTMLDivElement;
    const playDifficultyBtns: HTMLButtonElement[] = [];
    const refreshPlayDifficultyBtns = () => {
        playDifficultyBtns.forEach((b, j) =>
            b.classList.toggle('active', PLAY_DIFFICULTY_OPTIONS[j].value === playDifficulty));
    };
    PLAY_DIFFICULTY_OPTIONS.forEach(opt => {
        const btn = document.createElement('button');
        btn.className = 'seg-btn';
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            applyPlayDifficulty(opt.value).then(refreshPlayDifficultyBtns);
        });
        playDifficultyBtns.push(btn);
        playDifficultyBox.appendChild(btn);
    });
    refreshPlayDifficultyBtns();

    // 对话记忆轮数
    const historyBox = overlay.querySelector('[data-role="history"]') as HTMLDivElement;
    const historyBtns: HTMLButtonElement[] = [];
    HISTORY_OPTIONS.forEach(opt => {
        const btn = document.createElement('button');
        btn.className = 'seg-btn';
        btn.textContent = opt.label;
        btn.addEventListener('click', () => {
            AssistantService.SetMaxHistoryRounds(opt.rounds)
                .then(effective => {
                    historyRounds = effective;
                    localStorage.setItem(HISTORY_STORAGE_KEY, String(historyRounds));
                    historyBtns.forEach((b, j) =>
                        b.classList.toggle('active', HISTORY_OPTIONS[j].rounds === historyRounds));
                    refreshMemoryIndicator();   // 改记忆轮数后立刻重算顶栏提示
                })
                .catch(err => console.error('设置记忆轮数失败:', err));
        });
        historyBtns.push(btn);
        historyBox.appendChild(btn);
    });
    historyBtns.forEach((b, j) =>
        b.classList.toggle('active', HISTORY_OPTIONS[j].rounds === historyRounds));

    // 剩余记忆提示开关（顶栏记忆小木牌显示/隐藏）
    const memoryToggle = overlay.querySelector('[data-role="memory-toggle"]') as HTMLButtonElement;
    const syncMemoryToggle = () => {
        memoryToggle.classList.toggle('on', showMemoryIndicator);
        memoryToggle.setAttribute('aria-checked', String(showMemoryIndicator));
    };
    syncMemoryToggle();
    memoryToggle.addEventListener('click', () => {
        showMemoryIndicator = !showMemoryIndicator;
        localStorage.setItem(SHOW_MEMORY_KEY, showMemoryIndicator ? '1' : '0');
        syncMemoryToggle();
        applyMemoryVisibility();
        if (showMemoryIndicator) refreshMemoryIndicator();   // 重新显示时刷新一次数字
    });

    // 识图诊断：调用后端 TestVision，把原始结果/错误直接显示出来
    const visionTestBtn = overlay.querySelector('[data-role="vision-test"]') as HTMLButtonElement;
    const visionResultEl = overlay.querySelector('[data-role="vision-result"]') as HTMLDivElement;
    visionTestBtn.addEventListener('click', async () => {
        visionTestBtn.disabled = true;
        visionTestBtn.textContent = '测试中…';
        visionResultEl.hidden = false;
        visionResultEl.classList.remove('ok');
        visionResultEl.textContent = '正在连接视觉模型…';
        try {
            const result = await AssistantService.TestVision();
            visionResultEl.textContent = result;
            if (result.startsWith('视觉模型连接正常')) visionResultEl.classList.add('ok');
        } catch (err) {
            visionResultEl.textContent = '调用失败：' + (err instanceof Error ? err.message : String(err));
        } finally {
            visionTestBtn.disabled = false;
            visionTestBtn.textContent = '测试识图连接';
        }
    });

    // 模型配置：加载状态 + 保存（key 输入框留空表示保留原值）
    const cfgStatus = overlay.querySelector('[data-role="cfg-status"]') as HTMLDivElement;
    const cfgSaveBtn = overlay.querySelector('[data-role="cfg-save"]') as HTMLButtonElement;
    const cfgFields = {
        textKey: overlay.querySelector('[data-role="cfg-text-key"]') as HTMLInputElement,
        textBase: overlay.querySelector('[data-role="cfg-text-base"]') as HTMLInputElement,
        textModel: overlay.querySelector('[data-role="cfg-text-model"]') as HTMLInputElement,
        visionKey: overlay.querySelector('[data-role="cfg-vision-key"]') as HTMLInputElement,
        visionBase: overlay.querySelector('[data-role="cfg-vision-base"]') as HTMLInputElement,
        visionModel: overlay.querySelector('[data-role="cfg-vision-model"]') as HTMLInputElement,
    };
    AssistantService.GetAPISettings().then(s => {
        cfgStatus.textContent = `文本模型：${s.TextConfigured ? '已配置' : '未配置'}（${s.TextModel || '—'}） · 视觉模型：${s.VisionConfigured ? '已配置' : '未配置'}`;
        cfgFields.textBase.value = s.TextBaseURL || '';
        cfgFields.textModel.value = s.TextModel || '';
        cfgFields.visionBase.value = s.VisionBaseURL || '';
        cfgFields.visionModel.value = s.VisionModel || '';
    }).catch(e => { cfgStatus.textContent = '读取配置失败：' + (e instanceof Error ? e.message : String(e)); });
    cfgSaveBtn.addEventListener('click', async () => {
        cfgSaveBtn.disabled = true;
        cfgStatus.textContent = '保存中…';
        try {
            const msg = await AssistantService.SetAPISettings({
                text_api_key: cfgFields.textKey.value.trim(),
                text_base_url: cfgFields.textBase.value.trim(),
                text_model: cfgFields.textModel.value.trim(),
                vision_api_key: cfgFields.visionKey.value.trim(),
                vision_base_url: cfgFields.visionBase.value.trim(),
                vision_model: cfgFields.visionModel.value.trim(),
                update_url: '',
            });
            cfgStatus.textContent = msg;
            cfgFields.textKey.value = '';
            cfgFields.visionKey.value = '';
        } catch (err) {
            cfgStatus.textContent = '保存失败：' + (err instanceof Error ? err.message : String(err));
        } finally {
            cfgSaveBtn.disabled = false;
        }
    });

    // 数据与更新：展示当前版本、检查更新、配置更新源、下载新数据
    const updCur = overlay.querySelector('[data-role="upd-cur"]') as HTMLSpanElement;
    const updApp = overlay.querySelector('[data-role="upd-app"]') as HTMLSpanElement;
    const updURL = overlay.querySelector('[data-role="upd-url"]') as HTMLInputElement;
    const updStatus = overlay.querySelector('[data-role="upd-status"]') as HTMLDivElement;
    const updCheckBtn = overlay.querySelector('[data-role="upd-check"]') as HTMLButtonElement;
    const updSaveBtn = overlay.querySelector('[data-role="upd-save-source"]') as HTMLButtonElement;
    const updApplyBtn = overlay.querySelector('[data-role="upd-apply"]') as HTMLButtonElement;
    const renderUpdateInfo = (info: UpdateInfoDTO) => {
        updCur.textContent = info.CurrentDataVersion || '未标注';
        updApp.textContent = info.AppVersion || '0.2.0';
        if (document.activeElement !== updURL) updURL.value = info.ManifestURL || '';
        const parts: string[] = [];
        if (info.Status) parts.push(info.Status);
        if (info.Notes) parts.push(info.Notes);
        if (info.HasAppUpdate) parts.push(`应用有新版本 v${info.LatestAppVersion}${info.InstallerURL ? '：' + info.InstallerURL : ''}`);
        updStatus.textContent = parts.join(' · ');
        updApplyBtn.hidden = !info.HasDataUpdate;
    };
    AssistantService.GetUpdateInfo().then(renderUpdateInfo).catch(e => {
        updStatus.textContent = '读取版本信息失败：' + (e instanceof Error ? e.message : String(e));
    });
    updCheckBtn.addEventListener('click', async () => {
        updCheckBtn.disabled = true;
        updStatus.textContent = '检查中…';
        try {
            renderUpdateInfo(await AssistantService.CheckForUpdates());
        } catch (e) {
            updStatus.textContent = '检查失败：' + (e instanceof Error ? e.message : String(e));
        } finally {
            updCheckBtn.disabled = false;
        }
    });
    updSaveBtn.addEventListener('click', async () => {
        updSaveBtn.disabled = true;
        try {
            const msg = await AssistantService.SetUpdateSource(updURL.value.trim());
            showToast(msg);
            renderUpdateInfo(await AssistantService.CheckForUpdates());
        } catch (e) {
            updStatus.textContent = '保存更新源失败：' + (e instanceof Error ? e.message : String(e));
        } finally {
            updSaveBtn.disabled = false;
        }
    });
    updApplyBtn.addEventListener('click', async () => {
        updApplyBtn.disabled = true;
        updStatus.textContent = '正在下载并校验新数据…';
        try {
            const msg = await AssistantService.ApplyDataUpdate();
            updStatus.textContent = msg;
            renderUpdateInfo(await AssistantService.GetUpdateInfo());
        } catch (e) {
            updStatus.textContent = '更新失败：' + (e instanceof Error ? e.message : String(e));
        } finally {
            updApplyBtn.disabled = false;
        }
    });

    const close = (keepHistory = false) => {
        document.removeEventListener('keydown', onKey);
        overlay.remove();
        settingsOverlay = null;
        if (settingsCloser === close) settingsCloser = null;
        if (!keepHistory) clearPanelHistory();
        settingsBtn.focus();
    };
    const onKey = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            close();
        }
    };

    // 设置面板只允许 Esc / 返回上一步 / 右上角 × 退出；
    // 移除遮罩点击关闭与底部「完成」按钮，避免误点空白导致设置突然关闭。
    (overlay.querySelector('[data-role="back"]') as HTMLButtonElement).addEventListener('click', goBackOneLevel);
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).addEventListener('click', () => close());
    document.addEventListener('keydown', onKey);

    document.body.appendChild(overlay);
    settingsOverlay = overlay;
    settingsCloser = close;
    if (restoreScrollTop > 0) {
        const scrollBody = overlay.querySelector('.settings-body') as HTMLElement | null;
        if (scrollBody) scrollBody.scrollTop = restoreScrollTop;
    }
    (overlay.querySelector('[data-role="close"]') as HTMLButtonElement).focus();
}

settingsBtn.addEventListener('click', () => openSettings());


// 新对话：清空后端记忆后新建一个真实对话，旧对话归档进左侧历史（只读、不参与检索）
newChatBtn.addEventListener('click', async () => {
    if (sending) return;

    newChatBtn.disabled = true;
    const confirmed = await showConfirm('开始新对话？当前对话会收进左侧的历史记录。');
    if (!confirmed) {
        syncComposerState();
        return;
    }

    try {
        await AssistantService.ClearHistory();
        refreshMemoryIndicator();   // 新对话后记忆归零
    } catch (err) {
        console.error('ClearHistory 失败:', err);
        if (viewingHistoryId !== null) {
            viewingHistoryId = null;
            renderVisibleConversation();
        }
        recordMsg({ kind: 'bot', text: '新建对话失败：' + err });
        syncComposerState();
        return;
    }

    if (convHasUserMsg(activeConv)) {
        archivedConvs.push(activeConv);
        if (archivedConvs.length > MAX_ARCHIVED_CONVS) archivedConvs.shift();
    }

    activeConv = newConversation();
    viewingHistoryId = null;
    questionEl.value = '';
    clearPendingImage();
    persistConversations();
    renderVisibleConversation();
    questionEl.focus();
});


sendBtn.addEventListener('click', send);
questionEl.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') send(); // 回车也能发送
});

// 上滑到顶自动加载更早消息
messagesEl.addEventListener('scroll', () => {
    if (messagesEl.scrollTop < 40 && visibleCount < currentViewedConv().messages.length) {
        loadEarlier();
    }
});


// 初始化：等磁盘历史读完再渲染（loadConversations 现在是 async）
(async function bootstrap() {
    await loadConversations();
    activeConv = newConversation();
    renderVisibleConversation();
})();
