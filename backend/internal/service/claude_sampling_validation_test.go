//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClaudeSamplingValidation(t *testing.T) {
	cases := []struct {
		name, model, version, fields, wantError string
	}{
		{name: "缺省字段不补值", model: "claude-opus-5-5"},
		{name: "temperature 越界", model: "claude-fable-5-2", fields: `"temperature":5`, wantError: "temperature: 5 is not in the allowed range [0, 1]"},
		{name: "top_p 越界", model: "claude-opus-5-5", fields: `"top_p":3`, wantError: "top_p: 3 is not in the allowed range [0, 1]"},
		{name: "top_k 负数", model: "claude-opus-5-5", fields: `"top_k":-1`, wantError: "top_k must be a non-negative integer"},
		{name: "top_k 小数", model: "claude-haiku-4-5", fields: `"top_k":1.5`, wantError: "top_k must be a non-negative integer"},
		{name: "不接收数字字符串", model: "claude-opus-5-5", fields: `"temperature":"1"`, wantError: "temperature must be a number"},
		{name: "不接收对象", model: "claude-fable-5-2", fields: `"top_p":{"invalid":true}`, wantError: "top_p must be a number"},
		{name: "不接收布尔值", model: "claude-opus-5-5", fields: `"top_k":true`, wantError: "top_k must be a number"},
		{name: "不接收 null", model: "claude-opus-5-5", fields: `"temperature":null`, wantError: "temperature must be a number"},
		{name: "拒绝数值溢出", model: "claude-opus-5-5", fields: `"temperature":1e309`, wantError: "temperature must be a finite number"},
		{name: "旧模型下边界", model: "claude-haiku-4-5", fields: `"temperature":0,"top_p":0,"top_k":0`},
		{name: "旧模型上边界", model: "claude-sonnet-4-6", fields: `"temperature":1,"top_p":1,"top_k":40`},
		{name: "旧客户端默认 temperature", model: "claude-opus-5-5", version: "2023-06-01", fields: `"temperature":1`},
		{name: "旧客户端默认 top_p", model: "claude-fable-5-2", version: "2023-06-01", fields: `"top_p":0.99`},
		{name: "新模型非默认 temperature", model: "claude-opus-5-5", fields: `"temperature":0.5`, wantError: "does not support non-default temperature"},
		{name: "新模型非默认 top_p", model: "claude-sonnet-5-5", fields: `"top_p":1`, wantError: "does not support non-default top_p"},
		{name: "新模型不支持 top_k", model: "claude-opus-5-5", fields: `"top_k":0`, wantError: "does not support top_k"},
		{name: "默认值组合仍然非法", model: "claude-fable-5-2", fields: `"temperature":1,"top_p":0.99`, wantError: "does not allow temperature and top_p together"},
		{name: "新 API 不允许默认值", model: "claude-haiku-4-5", version: "2026-10-21", fields: `"temperature":1`, wantError: "temperature is not supported in Anthropic API version 2026-10-21"},
		{name: "新 API 无参数允许", model: "claude-opus-5-5", version: "2026-10-21"},
		{name: "前一版本默认值兼容", model: "claude-opus-5-5", version: "2026-10-20", fields: `"temperature":1`},
		{name: "第三方兼容模型不套 Claude 规则", model: "deepseek-v4-pro", version: "2026-10-21", fields: `"temperature":2,"top_p":1`},
		{name: "OpenAI 模型不套 Claude 规则", model: "gpt-6-astra", fields: `"temperature":2`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte("{" + tc.fields + "}")
			before := string(body)
			err := ValidateClaudeSamplingRequest(body, tc.model, tc.version)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			require.Equal(t, before, string(body), "校验不得改写请求正文")
		})
	}
}

func TestClaudeSamplingValidationModelSpellings(t *testing.T) {
	for _, model := range []string{
		"anthropic/claude-opus-5.5", "models/claude-fable-5-2", "anthropic/claude-fable-5.2",
		"global.anthropic.claude-opus-5-5-v1:0", "claude-opus-4-7-20260417", "claude-mythos-preview-thinking",
		"claude-sonnet-5", "claude-haiku-5-5", "claude-mythos-5-2", "claude-opus-4-8", "claude-opus-5",
		"anthropic/claude-opus-4.7", "claude-opus-4.8",
	} {
		t.Run(model, func(t *testing.T) {
			require.ErrorContains(t, ValidateClaudeSamplingRequest([]byte(`{"temperature":0.5}`), model, ""), "non-default temperature")
		})
	}
}

func TestClaudeSamplingValidationMappedAccountBeforeForward(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			account := &Account{ID: 52, Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"model_mapping": map[string]any{"my-alias": "claude-opus-5-5"}},
				Extra:       map[string]any{"anthropic_passthrough": passthrough}}
			parsed := &ParsedRequest{Model: "my-alias", Body: NewRequestBodyRef([]byte(`{"model":"my-alias","temperature":0.5,"stream":true}`))}
			// 不提供认证、传输器或其他依赖，证明在真正出站之前已拒绝请求。
			_, err := (&GatewayService{}).Forward(context.Background(), c, account, parsed)
			require.ErrorContains(t, err, "non-default temperature")
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
		})
	}
}

func TestClaudeSamplingValidationOAuthDefaults(t *testing.T) {
	for _, model := range []string{"claude-fable-5-2", "claude-opus-5-5", "claude-haiku-4-5"} {
		body := []byte(`{"model":"` + model + `","messages":[]}`)
		out, _ := normalizeClaudeOAuthRequestBody(body, model, claudeOAuthNormalizeOptions{skipSamplingDefaults: true})
		require.False(t, gjson.GetBytes(out, "temperature").Exists())
		require.NoError(t, ValidateClaudeSamplingRequest(out, model, "2026-10-21"))
	}
	for _, model := range []string{"claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5"} {
		body := []byte(`{"model":"` + model + `","top_p":0.99,"messages":[]}`)
		out, _ := normalizeClaudeOAuthRequestBody(body, model, claudeOAuthNormalizeOptions{})
		require.False(t, gjson.GetBytes(out, "temperature").Exists())
		require.NoError(t, ValidateClaudeSamplingRequest(out, model, "2023-06-01"))
	}
}

// 通过真实转发入口和内存传输器确认正常默认参数可到达出站请求，不访问外网。
func TestClaudeSamplingValidationCompatibleRequestsForward(t *testing.T) {
	for _, tc := range []struct{ name, fields, version string }{
		{"旧客户端省略参数", "", "2023-06-01"},
		{"旧客户端默认温度", `,"temperature":1`, "2023-06-01"},
		{"旧客户端默认核采样", `,"top_p":0.99`, "2023-06-01"},
		{"新客户端省略参数", "", "2026-10-21"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header.Set("anthropic-version", tc.version)
			body := []byte(`{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]` + tc.fields + `}`)
			upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)),
			}}
			cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			svc := &GatewayService{cfg: cfg, responseHeaderFilter: compileResponseHeaderFilter(cfg),
				httpUpstream: upstream, rateLimitService: &RateLimitService{}, deferredService: &DeferredService{}}
			parsed := &ParsedRequest{Model: "claude-opus-5-5", Body: NewRequestBodyRef(body)}
			_, err := svc.Forward(context.Background(), c, newAnthropicAPIKeyAccountForTest(), parsed)
			require.NoError(t, err)
			require.NotNil(t, upstream.lastReq)
			require.JSONEq(t, string(body), string(upstream.lastBody))
			require.Equal(t, tc.version, getHeaderRaw(upstream.lastReq.Header, "anthropic-version"))
		})
	}
}
