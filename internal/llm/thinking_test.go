package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 把请求转发到本地测试服务器，同时保留真实的厂商 BaseURL 供域名判断
type rewriteHostTransport struct{ target string }

func (rt rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := url.Parse(rt.target)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = u.Scheme
	clone.URL.Host = u.Host
	clone.URL.Path = strings.TrimSuffix(u.Path, "/") + req.URL.Path
	return http.DefaultTransport.RoundTrip(clone)
}

// 魔搭等严格 OpenAI 兼容平台不接受 thinking 字段；DeepSeek / 智谱才发送。
func TestThinkingParamOnlyForSupportedVendors(t *testing.T) {
	cases := []struct {
		name   string
		base   string
		wantIn bool
	}{
		{"魔搭不发", "https://api-inference.modelscope.cn/v1", false},
		{"百炼不发", "https://dashscope.aliyuncs.com/compatible-mode/v1", false},
		{"DeepSeek 发", "https://api.deepseek.com", true},
		{"智谱发", "https://open.bigmodel.cn/api/paas/v4", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(Config{BaseURL: tc.base, APIKey: "k", Model: "m"})
			if got := c.supportsThinkingParam(); got != tc.wantIn {
				t.Fatalf("supportsThinkingParam()=%v want=%v", got, tc.wantIn)
			}
			// 直接序列化请求体验证 omitempty 生效
			body := request{Model: c.model, Messages: []Message{{Role: "user", Content: "hi"}}}
			if c.supportsThinkingParam() {
				body.Thinking = &thinkingParam{Type: "disabled"}
			}
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			has := strings.Contains(string(data), `"thinking"`)
			if has != tc.wantIn {
				t.Fatalf("请求体 thinking=%v want=%v body=%s", has, tc.wantIn, data)
			}
		})
	}
}

// 端到端验证 ChatWithTools 与 VisionChat 实际发出的请求体
func TestOutgoingRequestsThinkingField(t *testing.T) {
	for _, tc := range []struct {
		name    string
		baseURL string
		wantIn  bool
	}{
		{"魔搭", "https://api-inference.modelscope.cn/v1", false},
		{"DeepSeek", "https://api.deepseek.com", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotBodies = append(gotBodies, string(raw))
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			}))
			defer srv.Close()

			c := New(Config{BaseURL: tc.baseURL, APIKey: "k", Model: "m"})
			c.http = &http.Client{Timeout: 10 * time.Second, Transport: rewriteHostTransport{srv.URL}}
			if _, err := c.ChatWithTools(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := c.VisionChat(context.Background(), "aGVsbG8=", "image/png", "描述"); err != nil {
				t.Fatal(err)
			}
			if len(gotBodies) != 2 {
				t.Fatalf("期望 2 次请求，实际 %d", len(gotBodies))
			}
			for i, b := range gotBodies {
				if strings.Contains(b, `"thinking"`) != tc.wantIn {
					t.Fatalf("第 %d 次请求 thinking 字段不符 want=%v body=%s", i, tc.wantIn, b)
				}
			}
		})
	}
}
