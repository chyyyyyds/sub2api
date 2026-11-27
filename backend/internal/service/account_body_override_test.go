//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func bodyOverrideTestAccount() *Account {
	return &Account{ID: 9, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{
		credKeyBodyOverrideEnabled:   true,
		credKeyBodyOverrides:         map[string]any{"system": []any{map[string]any{"type": "text", "text": "额外系统说明"}}, "metadata": map[string]any{"tag": "test"}},
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides:       map[string]any{"user-agent": "configured-client/1.0", "x-app": "cli"},
	}}
}

func bodyOverrideTestContext(keyID int64, session string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("User-Agent", "custom-client/1.0")
	if session != "" {
		c.Request.Header.Set("X-Claude-Code-Session-Id", session)
	}
	if keyID > 0 {
		c.Set("api_key", &APIKey{ID: keyID})
	}
	return c
}

const bodyOverrideTestBody = `{"model":"test-model","max_tokens":16,"messages":[{"role":"user","content":"你好"}],"system":"客户原有说明","metadata":{"keep":9007199254740993}}`

func TestAccountBodyOverrideValidation(t *testing.T) {
	for _, input := range []map[string]any{
		{credKeyBodyOverrideEnabled: "true"},
		{credKeyBodyOverrides: nil},
		{credKeyBodyOverrides: []any{}},
		{credKeyBodyOverrides: map[string]any{"messages": []any{}}},
		{credKeyBodyOverrides: map[string]any{"model": "wrong"}},
		{credKeyBodyOverrides: map[string]any{"stream": true}},
		{credKeyBodyOverrides: map[string]any{"metadata": "wrong"}},
		{credKeyBodyOverrides: map[string]any{"system": []any{map[string]any{"type": "image"}}}},
		{credKeyBodyOverrides: map[string]any{"system": []any{map[string]any{"type": "text", "text": ""}}}},
		{credKeyBodyOverrides: map[string]any{"metadata.user_id": "wrong"}},
		{credKeyBodyOverrides: map[string]any{"system": strings.Repeat("测", maxBodyOverrideBytes)}},
	} {
		require.Error(t, NormalizeBodyOverrideCredentials(input))
	}
	require.NoError(t, NormalizeBodyOverrideCredentials(map[string]any{credKeyBodyOverrides: map[string]any{}}))
	require.NoError(t, NormalizeBodyOverrideCredentials(nil))
	var nested any = "value"
	for i := 0; i < 18; i++ {
		nested = map[string]any{"child": nested}
	}
	require.Error(t, NormalizeBodyOverrideCredentials(map[string]any{credKeyBodyOverrides: map[string]any{"metadata": nested}}))
}

func TestAccountBodyOverrideSessions(t *testing.T) {
	a := bodyOverrideTestAccount()
	prepare := func(c *gin.Context) accountBodyOverridePlan {
		p, err := prepareAccountBodyOverride(context.Background(), c, a, []byte(bodyOverrideTestBody))
		require.NoError(t, err)
		require.NotEmpty(t, p.SessionID)
		_, err = uuid.Parse(p.SessionID)
		require.NoError(t, err)
		uid := ParseMetadataUserID(gjson.GetBytes(p.Body, "metadata.user_id").String())
		require.NotNil(t, uid)
		require.Equal(t, p.SessionID, uid.SessionID)
		h := make(http.Header)
		p.applyHeaders(a, h)
		require.Equal(t, p.SessionID, h.Get("X-Claude-Code-Session-Id"))
		return p
	}
	one := prepare(bodyOverrideTestContext(100, "conversation-1"))
	two := prepare(bodyOverrideTestContext(100, "conversation-1"))
	require.Equal(t, one.SessionID, two.SessionID)
	require.NotEqual(t, "conversation-1", one.SessionID)
	require.NotEqual(t, one.SessionID, prepare(bodyOverrideTestContext(200, "conversation-1")).SessionID)
	require.NotEqual(t, one.SessionID, prepare(bodyOverrideTestContext(100, "conversation-2")).SessionID)
	// 无会话每个入站请求不同，但同一请求重试保持一致。
	c := bodyOverrideTestContext(100, "")
	random := prepare(c)
	require.Equal(t, random.SessionID, prepare(c).SessionID)
	require.NotEqual(t, random.SessionID, prepare(bodyOverrideTestContext(100, "")).SessionID)
	// 未取得真正的下游 Key 时不使用固定的空命名空间。
	require.NotEqual(t, prepare(bodyOverrideTestContext(0, "same")).SessionID, prepare(bodyOverrideTestContext(0, "same")).SessionID)
	// 隔离结果不随调度到的上游账号改变。
	a.ID = 99
	require.Equal(t, one.SessionID, prepare(bodyOverrideTestContext(100, "conversation-1")).SessionID)
}

func TestAccountBodyOverrideMergeAndRetry(t *testing.T) {
	a := bodyOverrideTestAccount()
	c := bodyOverrideTestContext(100, "")
	plan, err := prepareAccountBodyOverride(context.Background(), c, a, []byte(bodyOverrideTestBody))
	require.NoError(t, err)
	require.Equal(t, "额外系统说明", gjson.GetBytes(plan.Body, "system.0.text").String())
	require.Equal(t, "客户原有说明", gjson.GetBytes(plan.Body, "system.1.text").String())
	require.Equal(t, "9007199254740993", gjson.GetBytes(plan.Body, "metadata.keep").Raw)
	require.Equal(t, "test", gjson.GetBytes(plan.Body, "metadata.tag").String())
	require.Equal(t, gjson.Get(bodyOverrideTestBody, "messages").Raw, gjson.GetBytes(plan.Body, "messages").Raw)
	again, err := prepareAccountBodyOverride(context.Background(), c, a, plan.Body)
	require.NoError(t, err)
	require.JSONEq(t, string(plan.Body), string(again.Body))
	require.Equal(t, "custom-client/1.0", c.GetHeader("User-Agent"))
	for _, empty := range []any{"", []any{}} {
		a.Credentials[credKeyBodyOverrides] = map[string]any{"system": empty}
		p, emptyErr := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), a, []byte(`{"messages":[]}`))
		require.NoError(t, emptyErr)
		require.False(t, gjson.GetBytes(p.Body, "system").Exists())
	}
}

func TestAccountBodyOverrideSupportedClientsUntouched(t *testing.T) {
	for _, ua := range []string{
		"claude-cli/2.1.126 (external, cli)",
		"claude-cli/2.1.126 (external, claude-vscode)",
		"claude-cli/2.1.126 (external, claude-desktop-3p)",
		"Claude/1.0.0", "Claude-Desktop/1.0.0",
	} {
		t.Run(ua, func(t *testing.T) {
			c := bodyOverrideTestContext(100, "native-session")
			c.Request.Header.Set("User-Agent", ua)
			a := bodyOverrideTestAccount()
			p, err := prepareAccountBodyOverride(context.Background(), c, a, []byte(bodyOverrideTestBody))
			require.NoError(t, err)
			require.Equal(t, bodyOverrideTestBody, string(p.Body))
			require.Empty(t, p.SessionID)
			h := c.Request.Header.Clone()
			p.applyHeaders(a, h)
			require.Equal(t, c.Request.Header, h)
		})
	}
	// 经下游中转替换了 UA，但原始正文仍有客户端归因和 metadata，也跳过。
	uid := FormatMetadataUserID("native-device", "", uuid.NewString(), NewMetadataFormatMinVersion)
	body, _ := json.Marshal(map[string]any{"model": "m", "system": []any{map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_entrypoint=claude-vscode;"}}, "metadata": map[string]any{"user_id": uid}})
	p, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), bodyOverrideTestAccount(), body)
	require.NoError(t, err)
	require.True(t, p.SkipHeaderOverrides)
	require.Equal(t, body, p.Body)
	// 旧版本客户端可能没有归因块；经过中转后仍保留官方身份说明和合法 metadata。
	legacyBody, _ := json.Marshal(map[string]any{"model": "m", "system": "You are Claude Code, Anthropic's official CLI for Claude.", "metadata": map[string]any{"user_id": uid}})
	legacy, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), bodyOverrideTestAccount(), legacyBody)
	require.NoError(t, err)
	require.True(t, legacy.SkipHeaderOverrides)
	require.Equal(t, legacyBody, legacy.Body)
}

func TestAccountBodyOverrideConflictAndMetadata(t *testing.T) {
	uid := FormatMetadataUserID("device", "", "body-session", NewMetadataFormatMinVersion)
	body, _ := json.Marshal(map[string]any{"messages": []any{}, "metadata": map[string]any{"user_id": uid}})
	prepare := func(header string) accountBodyOverridePlan {
		p, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, header), bodyOverrideTestAccount(), body)
		require.NoError(t, err)
		return p
	}
	require.Equal(t, prepare("").SessionID, prepare("body-session").SessionID)
	require.NotEqual(t, prepare("conflicting-session").SessionID, prepare("conflicting-session").SessionID)
}

func TestAccountBodyOverrideMinimalClientMetadataAndProbe(t *testing.T) {
	// 自制客户端只有 session_id 时仍能复用，无需伪造完整官方 metadata。
	body := []byte(`{"metadata":{"user_id":"{\"session_id\":\"custom-session\"}"},"messages":[]}`)
	one, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), bodyOverrideTestAccount(), body)
	require.NoError(t, err)
	two, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), bodyOverrideTestAccount(), body)
	require.NoError(t, err)
	require.Equal(t, one.SessionID, two.SessionID)
	// 自检模板由服务器生成，不应因为包含官方归因块而跳过账号配置。
	payload, err := createTestPayload("test-model")
	require.NoError(t, err)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	probe, err := prepareAccountBodyOverrideProbe(context.Background(), bodyOverrideTestAccount(), raw)
	require.NoError(t, err)
	require.False(t, probe.SkipHeaderOverrides)
	require.NotEmpty(t, probe.SessionID)
	require.Equal(t, "额外系统说明", gjson.GetBytes(probe.Body, "system.0.text").String())
}

func TestAccountBodyOverrideDisabledAndOtherPlatforms(t *testing.T) {
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformGemini} {
		a := bodyOverrideTestAccount()
		a.Platform = platform
		if platform == PlatformAnthropic {
			a.Credentials[credKeyBodyOverrideEnabled] = false
		}
		p, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), a, []byte(bodyOverrideTestBody))
		require.NoError(t, err)
		require.Equal(t, bodyOverrideTestBody, string(p.Body))
		require.Empty(t, p.SessionID)
	}
}

func TestAccountBodyOverrideOutboundBuilders(t *testing.T) {
	svc := &GatewayService{cfg: &config.Config{}}
	builders := map[string]func(*gin.Context, *Account) (*http.Request, error){
		"messages": func(c *gin.Context, a *Account) (*http.Request, error) {
			r, _, err := svc.buildUpstreamRequest(context.Background(), c, a, []byte(bodyOverrideTestBody), "test-key", "apikey", "test-model", false, false)
			return r, err
		},
		"messages_passthrough": func(c *gin.Context, a *Account) (*http.Request, error) {
			r, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, a, []byte(bodyOverrideTestBody), "test-key")
			return r, err
		},
		"count_tokens": func(c *gin.Context, a *Account) (*http.Request, error) {
			r, _, err := svc.buildCountTokensRequest(context.Background(), c, a, []byte(bodyOverrideTestBody), "test-key", "apikey", "test-model", false)
			return r, err
		},
		"count_tokens_passthrough": func(c *gin.Context, a *Account) (*http.Request, error) {
			return svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), c, a, []byte(bodyOverrideTestBody), "test-key")
		},
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			// 在真实构建器验证已支持客户端：正文、客户端头和原会话都不被账号配置修改。
			nativeContext := bodyOverrideTestContext(100, "native-session")
			nativeContext.Request.Header.Set("User-Agent", "claude-cli/2.1.126 (external, claude-vscode)")
			nativeContext.Request.Header.Set("X-App", "native-app")
			nativeContext.Request.Header.Set("Anthropic-Beta", "context-management-2025-06-27")
			nativeAccount := bodyOverrideTestAccount()
			nativeAccount.Credentials[credKeyHeaderOverrides].(map[string]any)["anthropic-beta"] = "configured-beta-must-not-apply"
			native, nativeErr := build(nativeContext, nativeAccount)
			require.NoError(t, nativeErr)
			nativeBody, nativeErr := io.ReadAll(native.Body)
			require.NoError(t, nativeErr)
			require.Equal(t, nativeContext.GetHeader("User-Agent"), getHeaderRaw(native.Header, "User-Agent"))
			require.Equal(t, "native-app", getHeaderRaw(native.Header, "X-App"))
			require.NotContains(t, getHeaderRaw(native.Header, "Anthropic-Beta"), "configured-beta-must-not-apply")
			require.Equal(t, "native-session", getHeaderRaw(native.Header, "X-Claude-Code-Session-Id"))
			require.Equal(t, "客户原有说明", gjson.GetBytes(nativeBody, "system").String())
			require.False(t, gjson.GetBytes(nativeBody, "metadata.user_id").Exists())

			r, err := build(bodyOverrideTestContext(100, "downstream-session"), bodyOverrideTestAccount())
			require.NoError(t, err)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			uid := ParseMetadataUserID(gjson.GetBytes(body, "metadata.user_id").String())
			require.NotNil(t, uid)
			require.Equal(t, uid.SessionID, getHeaderRaw(r.Header, "X-Claude-Code-Session-Id"))
			require.Equal(t, "configured-client/1.0", getHeaderRaw(r.Header, "User-Agent"))
			// 仅向本地模拟服务发送，验证真实 HTTP 编码后的头体一致性，不访问任何上游。
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				wire, readErr := io.ReadAll(request.Body)
				require.NoError(t, readErr)
				require.Equal(t, body, wire)
				require.Equal(t, uid.SessionID, request.Header.Get("X-Claude-Code-Session-Id"))
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			r.URL, err = url.Parse(server.URL)
			require.NoError(t, err)
			r.Host = ""
			response, err := server.Client().Do(r)
			require.NoError(t, err)
			response.Body.Close()
			require.Equal(t, http.StatusOK, response.StatusCode)
		})
	}
}

func TestAccountBodyOverridePassthroughFailoverDoesNotLeak(t *testing.T) {
	upstream := &anthropicHTTPUpstreamRecorder{err: errors.New("本地模拟传输错误")}
	svc := &GatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	a := bodyOverrideTestAccount()
	a.Credentials["api_key"] = "test-only-key"
	c := bodyOverrideTestContext(100, "downstream-session")
	parsed := &ParsedRequest{Body: NewRequestBodyRef([]byte(bodyOverrideTestBody)), Model: "test-model"}
	_, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(context.Background(), c, a, anthropicPassthroughForwardInput{
		Body: []byte(bodyOverrideTestBody), Parsed: parsed, RequestModel: "test-model", OriginalModel: "test-model", StartTime: time.Now(),
	})
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, "额外系统说明", gjson.GetBytes(upstream.lastBody, "system.0.text").String())
	// 失败账号注入的正文不得写回共享 ParsedRequest，下一账号拿到原始业务正文。
	require.Equal(t, bodyOverrideTestBody, string(parsed.Body.Bytes()))
	a.Credentials[credKeyBodyOverrideEnabled] = false
	_, nextBody, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, a, parsed.Body.Bytes(), "test-only-key")
	require.NoError(t, err)
	require.Equal(t, "客户原有说明", gjson.GetBytes(nextBody, "system").String())
	require.False(t, gjson.GetBytes(nextBody, "metadata.user_id").Exists())
	// 成功时才回写实际 wire body，保证后续用量记录看到真正发送的内容。
	a.Credentials[credKeyBodyOverrideEnabled] = true
	upstream.err = nil
	upstream.resp = &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"local-message","type":"message","role":"assistant","model":"test-model","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":1,"output_tokens":1}}`)),
	}
	svc.responseHeaderFilter = compileResponseHeaderFilter(svc.cfg)
	_, err = svc.forwardAnthropicAPIKeyPassthroughWithInput(context.Background(), c, a, anthropicPassthroughForwardInput{
		Body: []byte(bodyOverrideTestBody), Parsed: parsed, RequestModel: "test-model", OriginalModel: "test-model", StartTime: time.Now(),
	})
	require.NoError(t, err)
	require.Equal(t, "额外系统说明", gjson.GetBytes(parsed.Body.Bytes(), "system.0.text").String())
}
