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

func TestClaudeMaxTokensValidation(t *testing.T) {
	for _, tc := range []struct {
		name, model, body, wantError string
	}{
		{"Opus 超限", "claude-opus-5-5", `{"max_tokens":130000}`, "max_tokens: 130000 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"},
		{"Fable 超限", "claude-fable-5-2", `{"max_tokens":130000}`, "max_tokens: 130000 > 128000, which is the maximum allowed number of output tokens for claude-fable-5-2"},
		{"128K 边界", "claude-opus-5-5", `{"max_tokens":128000}`, ""},
		{"128K 加一", "claude-opus-5-5", `{"max_tokens":128001}`, "max_tokens: 128001 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"},
		{"64K 边界", "claude-haiku-4-5-20251001", `{"max_tokens":64000}`, ""},
		{"64K 加一", "claude-haiku-4-5-20251001", `{"max_tokens":64001}`, "max_tokens: 64001 > 64000, which is the maximum allowed number of output tokens for claude-haiku-4-5-20251001"},
		{"科学计数法不能绕过", "claude-opus-5-5", `{"max_tokens":1.3e5}`, "max_tokens: 1.3e5 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"},
		{"大数不能溢出绕过", "claude-opus-5-5", `{"max_tokens":1e309}`, "max_tokens: 1e309 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"},
		{"缺省不新增参数", "claude-opus-5-5", `{}`, ""},
		{"缓存预热零输出", "claude-opus-5-5", `{"max_tokens":0}`, ""},
		{"未知型号不猜上限", "claude-opus-5-6", `{"max_tokens":200000}`, ""},
		{"第三方模型不受影响", "deepseek-v4-pro", `{"max_tokens":200000}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			err := ValidateClaudeMaxTokensRequest(body, tc.model)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantError)
			}
			require.Equal(t, tc.body, string(body), "校验不能裁剪或改写原始请求")
		})
	}
}

func TestClaudeMaxTokensValidationMappedAccountBeforeForward(t *testing.T) {
	for _, accountType := range []string{AccountTypeAPIKey, AccountTypeServiceAccount} {
		for _, passthrough := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/passthrough=%v", accountType, passthrough), func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				account := &Account{ID: 52, Platform: PlatformAnthropic, Type: accountType,
					Credentials: map[string]any{"model_mapping": map[string]any{"my-alias": "claude-fable-5-2"}},
					Extra:       map[string]any{"anthropic_passthrough": passthrough}}
				parsed := &ParsedRequest{Model: "my-alias", Body: NewRequestBodyRef([]byte(`{"model":"my-alias","max_tokens":130000,"stream":true}`))}
				// 不提供认证和传输依赖，证明别名不能绕过校验，也不会调用上游。
				_, err := (&GatewayService{}).Forward(context.Background(), c, account, parsed)
				require.EqualError(t, err, "max_tokens: 130000 > 128000, which is the maximum allowed number of output tokens for claude-fable-5-2")
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
				require.NotContains(t, rec.Body.String(), "event:")
			})
		}
	}
}

func TestClaudeMaxTokensValidationBoundaryForwardsUnchanged(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	body := []byte(`{"model":"claude-opus-5-5","max_tokens":128000,"messages":[{"role":"user","content":"hi"}]}`)
	upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)),
	}}
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	svc := &GatewayService{cfg: cfg, responseHeaderFilter: compileResponseHeaderFilter(cfg),
		httpUpstream: upstream, rateLimitService: &RateLimitService{}, deferredService: &DeferredService{}}
	parsed := &ParsedRequest{Model: "claude-opus-5-5", Body: NewRequestBodyRef(body)}
	_, err := svc.Forward(context.Background(), c, newAnthropicAPIKeyAccountForTest(), parsed)
	require.NoError(t, err)
	require.NotNil(t, upstream.lastReq)
	require.JSONEq(t, string(body), string(upstream.lastBody))
}
