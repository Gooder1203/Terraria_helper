package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client OpenAI 兼容协议的LLM客户端
type Client struct {
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
}

type Config struct {
	BaseURL string
	APIKey  string
	Model   string
}

// ModelName 返回当前模型名，供诊断信息展示（不暴露 key）
func (c *Client) ModelName() string { return c.model }

// Endpoint 返回当前接口地址，供诊断信息展示
func (c *Client) Endpoint() string { return c.baseURL }

func New(cfg Config) *Client {
	return &Client{cfg.BaseURL, cfg.APIKey, cfg.Model,
		&http.Client{Timeout: 60 * time.Second}}
}

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`                // 必须始终带 content：DeepSeek 要求 assistant 工具调用消息也有 content（可为 ""），omitempty 会漏掉导致 422
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`   //assistant 发出
	ToolCallID string     `json:"tool_call_id,omitempty"` //tool 回复时带上，用于关联
}

// Tool LLM 可用的工具定义 （OpenAI 兼容模式）
type Tool struct {
	Type     string       `json:"type"` //固定“function”
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Parameters  ToolSchema `json:"parameters"`
}

type ToolSchema struct {
	Type       string                  `json:"type"` //"object"
	Properties map[string]ToolProperty `json:"properties"`
	Required   []string                `json:"required"`
}

// MarshalJSON 保证 required 永远是数组而不是 null。
// 无必填参数的工具（如 get_player_profile）Required 为 nil，直接序列化会变成
// "required": null，部分 OpenAI 兼容厂商（含 DeepSeek）会校验失败返回 400
// "Invalid schema ... at '/required': null is not of type array"。
func (s ToolSchema) MarshalJSON() ([]byte, error) {
	type alias ToolSchema
	required := s.Required
	if required == nil {
		required = []string{}
	}
	return json.Marshal(struct {
		alias
		Required []string `json:"required"`
	}{alias: alias(s), Required: required})
}

type ToolProperty struct {
	Type        string `json:"type"` //"string" / "integer"
	Description string `json:"description"`
}

// ToolCall LLM 返回的调用请求
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` //JSON 字符串，要再Unmarshal
	} `json:"function"`
}

// thinkingParam 是 DeepSeek / 智谱支持的关闭思考链参数；
// 其他严格 OpenAI 兼容平台（如魔搭）不接受未知字段，因此只在对应厂商才发送。
type thinkingParam struct {
	Type string `json:"type"`
}

// supportsThinkingParam 判断当前接口地址是否为认 thinking 字段的厂商。
func (c *Client) supportsThinkingParam() bool {
	base := strings.ToLower(c.baseURL)
	return strings.Contains(base, "deepseek.com") ||
		strings.Contains(base, "bigmodel.cn") || strings.Contains(base, "z.ai")
}

type request struct {
	Model    string         `json:"model"`
	Messages []Message      `json:"messages"`
	Tools    []Tool         `json:"tools,omitempty"`
	Thinking *thinkingParam `json:"thinking,omitempty"`
	Stream   bool           `json:"stream"`
}

type response struct {
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"` //"tool_call" 或 "stop"
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat 纯文本对话（保留原有调用方式）
func (c *Client) Chat(ctx context.Context, messages []Message) (string, error) {
	r, err := c.ChatWithTools(ctx, messages, nil)
	return r.Content, err
}

// ChatResult 一次结果：要么是文字，要么时调用的工具
type ChatResult struct {
	Content   string
	ToolCalls []ToolCall
}

// ChatWithTools 带工具清单的话，LLM自己决定调不调
func (c *Client) ChatWithTools(ctx context.Context, messages []Message, tools []Tool) (ChatResult, error) {
	body := request{Model: c.model, Messages: messages, Tools: tools}
	if c.supportsThinkingParam() {
		body.Thinking = &thinkingParam{Type: "disabled"} //关思考，省时省钱；仅对支持的厂商发送
	}
	body.Stream = false //流式下一小步再做
	data, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return ChatResult{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return ChatResult{}, fmt.Errorf("HTTP %d:%s", resp.StatusCode, raw)
	}
	var out response
	if err := json.Unmarshal(raw, &out); err != nil {
		return ChatResult{}, err
	}
	if out.Error != nil {
		return ChatResult{}, fmt.Errorf("API错误：%s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return ChatResult{}, fmt.Errorf("返回空 choices")
	}
	msg := out.Choices[0].Message
	return ChatResult{Content: msg.Content, ToolCalls: msg.ToolCalls}, nil
}

// ===== 流式输出（SSE）：逐块推送文字，工具调用按 index 拼接碎片 =====

// streamChunk 是 SSE 里一条 data: 的解包结果。delta 里都是增量碎片：
// content 是这一小段文字；tool_calls 的 arguments 是一段段来的，要按 index 拼。
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// ChatWithToolsStream 是 ChatWithTools 的流式版：
//   - onDelta 每收到一小段文字就回调，调用方据此推给前端逐字上屏；
//   - 工具轮（有 tool_calls）不回调文字，只把碎片参数按 index 拼好，行为和 ChatWithTools 一致，
//     所以调用方可以用同一套 agent loop 逻辑，只是把「等完整结果」换成「边收边推」。
//
// 返回 ChatResult 含完整 Content 与 ToolCalls，与 ChatWithTools 完全同构。
func (c *Client) ChatWithToolsStream(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
	body := request{Model: c.model, Messages: messages, Tools: tools}
	if c.supportsThinkingParam() {
		body.Thinking = &thinkingParam{Type: "disabled"}
	}
	body.Stream = true
	data, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		return ChatResult{}, fmt.Errorf("HTTP %d:%s", resp.StatusCode, raw)
	}

	// 按 index 累积每个工具调用的参数碎片。用 map 而非 slice，是因为碎片的 index
	// 顺序保证，但每个碎片的 arguments 可能分很多次才拼完。
	type toolAcc struct {
		ID   string
		Type string
		Name string
		Args strings.Builder
	}
	accs := map[int]*toolAcc{}
	var order []int // 记录 index 出现顺序，保证返回顺序稳定
	var content strings.Builder
	hasToolCall := false

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // 单行可能较长，放宽上限
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue // 偶尔的心跳/非 JSON 行，跳过
		}
		if chunk.Error != nil {
			return ChatResult{}, fmt.Errorf("API错误：%s", chunk.Error.Message)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		if d.Content != "" {
			content.WriteString(d.Content)
			if !hasToolCall && onDelta != nil {
				onDelta(d.Content) // 工具轮已出现就不推文字，避免把内部过程露给用户
			}
		}
		for _, tc := range d.ToolCalls {
			hasToolCall = true
			acc := accs[tc.Index]
			if acc == nil {
				acc = &toolAcc{}
				accs[tc.Index] = acc
				order = append(order, tc.Index)
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Type != "" {
				acc.Type = tc.Type
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			acc.Args.WriteString(tc.Function.Arguments)
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatResult{}, err
	}

	result := ChatResult{Content: content.String()}
	for _, idx := range order {
		acc := accs[idx]
		if acc.Type == "" {
			acc.Type = "function" // 有些厂商首片不带 type，补默认值
		}
		call := ToolCall{ID: acc.ID, Type: acc.Type}
		call.Function.Name = acc.Name
		call.Function.Arguments = acc.Args.String()
		result.ToolCalls = append(result.ToolCalls, call)
	}
	return result, nil
}

// ===== 视觉模型（识图）：OpenAI 兼容的多模态 content =====
// 独立的消息结构与请求体，不碰现有纯文本的 Message，避免影响已跑通的对话链路。

type VisionContent struct {
	Type     string          `json:"type"` // "text" / "image_url"
	Text     string          `json:"text,omitempty"`
	ImageURL *VisionImageURL `json:"image_url,omitempty"`
}

type VisionImageURL struct {
	URL string `json:"url"` // data:image/png;base64,... 或 http(s) 图片地址
}

type visionMessage struct {
	Role    string          `json:"role"`
	Content []VisionContent `json:"content"`
}

type visionRequest struct {
	Model    string         `json:"model"`
	Messages []visionMessage `json:"messages"`
	Thinking *thinkingParam `json:"thinking,omitempty"`
	Stream   bool           `json:"stream"`
}

const (
	visionMaxRetries = 2                  // 首次失败后最多重试 2 次，避免免费档过载时干等太久
	visionRetryBase  = 1200 * time.Millisecond // 退避基数：第 n 次重试等 n*base（1.2s/2.4s）
)

// visionRetriable 判断是否是可重试的临时错误：HTTP 429 / 5xx，或错误体里
// 带智谱过载码 1302(并发超限)/1305(访问量过大)、常见的 "overload"/"rate limit"。
func visionRetriable(status int, raw []byte) bool {
	if status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	s := string(raw)
	for _, code := range []string{`"code":1302`, `"code":1305`, "overload", "rate limit", "too many requests"} {
		if strings.Contains(strings.ToLower(s), strings.ToLower(code)) {
			return true
		}
	}
	return false
}

// VisionChat 把一张图片（base64，不含 data: 前缀）连同 prompt 发给视觉模型，返回文字描述。
// mimeType 形如 "image/png" / "image/jpeg"。客户端用独立的视觉模型配置（baseURL/key/model）。
// 免费视觉模型高峰期会返回 429/1305（平台过载），这里做退避重试，避免用户手动重试。
func (c *Client) VisionChat(ctx context.Context, imageBase64, mimeType, prompt string) (string, error) {
	// 图片 URL 格式按厂商适配：
	// 智谱 GLM-4V 系列（bigmodel.cn / z.ai）要求 image_url.url 填【纯 base64】，
	// 带 data:image/... 前缀会报 1210「图片输入格式/解析错误」；
	// 其余 OpenAI 兼容厂商（硅基流动/阿里百炼/OpenAI 等）用标准 data URL。
	imageRef := "data:" + mimeType + ";base64," + imageBase64
	lowerBase := strings.ToLower(c.baseURL)
	if strings.Contains(lowerBase, "bigmodel.cn") || strings.Contains(lowerBase, "z.ai") {
		imageRef = imageBase64
	}
	body := visionRequest{
		Model: c.model,
		Messages: []visionMessage{{
			Role: "user",
			Content: []VisionContent{
				{Type: "image_url", ImageURL: &VisionImageURL{URL: imageRef}},
				{Type: "text", Text: prompt},
			},
		}},
	}
	if c.supportsThinkingParam() {
		body.Thinking = &thinkingParam{Type: "disabled"} // 识图不需要思考链，快且省
	}
	body.Stream = false

	data, err := json.Marshal(body)
	if err != nil {
		return "", err
	}

	var lastErr error
	for attempt := 0; attempt <= visionMaxRetries; attempt++ {
		// 每次重试都新建 request：body 是 bytes.Reader，Do 一次后已耗尽
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			c.baseURL+"/chat/completions", bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.apiKey)

		resp, err := c.http.Do(req)
		if err != nil {
			// 网络层错误（超时/连接失败）也当临时错误重试
			lastErr = err
			if attempt < visionMaxRetries {
				time.Sleep(time.Duration(attempt+1) * visionRetryBase)
				continue
			}
			return "", err
		}

		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return "", err
		}

		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d:%s", resp.StatusCode, raw)
			if visionRetriable(resp.StatusCode, raw) && attempt < visionMaxRetries {
				time.Sleep(time.Duration(attempt+1) * visionRetryBase)
				continue
			}
			return "", lastErr
		}

		var out response
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", err
		}
		if out.Error != nil {
			lastErr = fmt.Errorf("API错误：%s", out.Error.Message)
			if visionRetriable(0, raw) && attempt < visionMaxRetries {
				time.Sleep(time.Duration(attempt+1) * visionRetryBase)
				continue
			}
			return "", lastErr
		}
		if len(out.Choices) == 0 {
			return "", fmt.Errorf("返回空 choices")
		}
		return out.Choices[0].Message.Content, nil
	}
	return "", lastErr
}
