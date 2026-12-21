package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 模拟 OpenAI 兼容 SSE：文字分块 + 工具参数按 index 拼接，验证解析结果。
func TestChatWithToolsStream(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"我来"},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"查一下"},"finish_reason":null}]}`,
		``,
		// 两个工具调用交错到来，arguments 分片
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_items","arguments":"{\"keyword\":"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"search_npcs","arguments":"{\"keyword\":"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"铜短剑\"}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"史莱姆\"}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sse)
	}))
	defer srv.Close()

	client := New(Config{BaseURL: srv.URL, APIKey: "test", Model: "test-model"})
	var pushed []string
	result, err := client.ChatWithToolsStream(context.Background(),
		[]Message{{Role: "user", Content: "hi"}}, nil,
		func(s string) { pushed = append(pushed, s) })
	if err != nil {
		t.Fatalf("流式调用失败: %v", err)
	}
	if got := strings.Join(pushed, ""); got != "我来查一下" {
		t.Errorf("推送文字 = %q, 期望 %q", got, "我来查一下")
	}
	if result.Content != "我来查一下" {
		t.Errorf("Content = %q, 期望 %q", result.Content, "我来查一下")
	}
	if len(result.ToolCalls) != 2 {
		t.Fatalf("工具调用数 = %d, 期望 2", len(result.ToolCalls))
	}
	if result.ToolCalls[0].Function.Name != "search_items" ||
		result.ToolCalls[0].Function.Arguments != `{"keyword":"铜短剑"}` {
		t.Errorf("第 1 个工具 = %+v", result.ToolCalls[0])
	}
	if result.ToolCalls[1].Function.Name != "search_npcs" ||
		result.ToolCalls[1].Function.Arguments != `{"keyword":"史莱姆"}` {
		t.Errorf("第 2 个工具 = %+v", result.ToolCalls[1])
	}
}

// 纯文字轮：不应产生工具调用，文字完整回调。
func TestChatWithToolsStreamTextOnly(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"答案\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, sse)
	}))
	defer srv.Close()

	client := New(Config{BaseURL: srv.URL, APIKey: "test", Model: "test-model"})
	var pushed []string
	result, err := client.ChatWithToolsStream(context.Background(),
		[]Message{{Role: "user", Content: "hi"}}, nil,
		func(s string) { pushed = append(pushed, s) })
	if err != nil {
		t.Fatalf("流式调用失败: %v", err)
	}
	if strings.Join(pushed, "") != "答案" || result.Content != "答案" {
		t.Errorf("文字 = %q / Content = %q", strings.Join(pushed, ""), result.Content)
	}
	if len(result.ToolCalls) != 0 {
		t.Errorf("不该有工具调用，得到 %d 个", len(result.ToolCalls))
	}
}
