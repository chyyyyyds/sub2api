//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const bodyOverrideVSCodeTestBilling = "x-anthropic-billing-header: cc_version=2.1.126.e65; cc_entrypoint=claude-vscode; cch=21fb7;"

func TestAccountBodyOverrideVSCodeSDKSystem(t *testing.T) {
	prefixes := map[string]any{
		"旧字符串配置": bodyOverrideVSCodeTestBilling,
		"旧单段配置":  []any{map[string]any{"type": "text", "text": bodyOverrideVSCodeTestBilling}},
		"完整双段配置": []any{
			map[string]any{"type": "text", "text": bodyOverrideVSCodeTestBilling},
			map[string]any{"type": "text", "text": bodyOverrideVSCodeSDKPrompt},
		},
	}
	inputs := map[string]string{
		"未传":   ``,
		"null": `,"system":null`,
		"空字符串": `,"system":""`,
		"空数组":  `,"system":[]`,
		"字符串":  `,"system":"你是一个中英文翻译助手"`,
		"数组":   `,"system":[{"type":"text","text":"客户第一段","cache_control":{"type":"ephemeral"}},{"type":"text","text":"客户第二段"}]`,
	}
	for prefixName, prefix := range prefixes {
		for inputName, input := range inputs {
			t.Run(prefixName+"/"+inputName, func(t *testing.T) {
				a := bodyOverrideTestAccount()
				a.Credentials[credKeyBodyOverrides] = map[string]any{"system": prefix}
				before, err := json.Marshal(a.Credentials)
				require.NoError(t, err)
				body := []byte(`{"model":"test-model","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"你好"}],"metadata":{"keep":9007199254740993}` + input + `}`)
				c := bodyOverrideTestContext(100, "downstream-session")
				p, err := prepareAccountBodyOverride(context.Background(), c, a, body)
				require.NoError(t, err)
				system := gjson.GetBytes(p.Body, "system").Array()
				require.GreaterOrEqual(t, len(system), 2)
				require.Equal(t, bodyOverrideVSCodeTestBilling, system[0].Get("text").String())
				require.Equal(t, bodyOverrideVSCodeSDKPrompt, system[1].Get("text").String())
				require.Equal(t, "text", system[0].Get("type").String())
				require.Equal(t, "text", system[1].Get("type").String())
				switch inputName {
				case "字符串":
					require.Len(t, system, 3)
					require.Equal(t, "你是一个中英文翻译助手", system[2].Get("text").String())
				case "数组":
					require.Len(t, system, 4)
					original := gjson.GetBytes(body, "system").Array()
					require.Equal(t, original[0].Raw, system[2].Raw)
					require.Equal(t, original[1].Raw, system[3].Raw)
				default:
					require.Len(t, system, 2)
				}
				// 正文升级不改变业务字段、数字精度、账号配置、请求头规则或会话头体同步。
				for _, field := range []string{"model", "messages", "max_tokens", "stream", "metadata.keep"} {
					require.Equal(t, gjson.GetBytes(body, field).Raw, gjson.GetBytes(p.Body, field).Raw)
				}
				after, err := json.Marshal(a.Credentials)
				require.NoError(t, err)
				require.Equal(t, before, after)
				h := make(http.Header)
				p.applyHeaders(context.Background(), a, h)
				require.Equal(t, "configured-client/1.0", h.Get("User-Agent"))
				require.Equal(t, "cli", getHeaderRaw(h, "X-App"))
				require.Equal(t, p.SessionID, h.Get("X-Claude-Code-Session-Id"))
				uid := ParseMetadataUserID(gjson.GetBytes(p.Body, "metadata.user_id").String())
				require.NotNil(t, uid)
				require.Equal(t, p.SessionID, uid.SessionID)
				again, err := prepareAccountBodyOverride(context.Background(), c, a, p.Body)
				require.NoError(t, err)
				require.JSONEq(t, string(p.Body), string(again.Body))
			})
		}
	}
}

func TestAccountBodyOverrideVSCodePreservesConfiguredAndClientBlocks(t *testing.T) {
	prefix := []byte(`[{"type":"text","text":"` + bodyOverrideVSCodeTestBilling + `"},{"type":"text","text":"账号其他说明"}]`)
	// 只补齐配置前缀，客户已有归因块仍保留，不恢复暂缓的归因替换功能。
	original := gjson.Parse(`[{"type":"text","text":"x-anthropic-billing-header: cc_entrypoint=custom;"},{"type":"text","text":"客户原有说明"}]`)
	merged, err := prependBodyOverrideSystem(prefix, original)
	require.NoError(t, err)
	system := gjson.ParseBytes(merged).Array()
	require.Len(t, system, 5)
	require.Equal(t, bodyOverrideVSCodeTestBilling, system[0].Get("text").String())
	require.Equal(t, bodyOverrideVSCodeSDKPrompt, system[1].Get("text").String())
	require.Equal(t, "账号其他说明", system[2].Get("text").String())
	require.Equal(t, original.Array()[0].Raw, system[3].Raw)
	require.Equal(t, original.Array()[1].Raw, system[4].Raw)
	for _, text := range []string{"普通自定义说明", "x-anthropic-billing-header: cc_entrypoint=cli;"} {
		prefix, err := json.Marshal(text)
		require.NoError(t, err)
		merged, err := prependBodyOverrideSystem(prefix, gjson.Result{})
		require.NoError(t, err)
		require.Len(t, gjson.ParseBytes(merged).Array(), 1)
	}
}

func TestAccountBodyOverrideValidation(t *testing.T) {
	for _, input := range []map[string]any{
		{credKeyBodyOverrideEnabled: "true"},
		{credKeyBodyOverrides: nil},
		{credKeyBodyOverrides: []any{}},
		{credKeyBodyOverrides: map[string]any{"messages": []any{}}},
		{credKeyBodyOverrides: map[string]any{"model": "wrong"}},
		{credKeyBodyOverrides: map[string]any{"stream": true}},
		{credKeyBodyOverrides: map[string]any{"max_tokens": 64000}},
		{credKeyBodyOverrides: map[string]any{"max_completion_tokens": 64000}},
		{credKeyBodyOverrides: map[string]any{"max_output_tokens": 64000}},
		{credKeyBodyOverrides: map[string]any{"service_tier": "priority"}},
		{credKeyBodyOverrides: map[string]any{"speed": "fast"}},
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
		p.applyHeaders(context.Background(), a, h)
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
			a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}
			p, err := prepareAccountBodyOverride(context.Background(), c, a, []byte(bodyOverrideTestBody))
			require.NoError(t, err)
			require.Equal(t, bodyOverrideTestBody, string(p.Body))
			require.Empty(t, p.SessionID)
			h := c.Request.Header.Clone()
			p.applyHeaders(context.Background(), a, h)
			require.Equal(t, c.Request.Header, h)
		})
	}
	// 经下游中转替换了 UA，但原始正文仍有客户端归因和 metadata，也跳过。
	uid := FormatMetadataUserID("native-device", "", uuid.NewString(), NewMetadataFormatMinVersion)
	body, _ := json.Marshal(map[string]any{"model": "m", "system": []any{map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_entrypoint=claude-vscode;"}}, "metadata": map[string]any{"user_id": uid}})
	a := bodyOverrideTestAccount()
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}
	p, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), a, body)
	require.NoError(t, err)
	require.True(t, p.SkipHeaderOverrides)
	require.Equal(t, body, p.Body)
	// 旧版本客户端可能没有归因块；经过中转后仍保留官方身份说明和合法 metadata。
	legacyBody, _ := json.Marshal(map[string]any{"model": "m", "system": "You are Claude Code, Anthropic's official CLI for Claude.", "metadata": map[string]any{"user_id": uid}})
	legacy, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(100, ""), a, legacyBody)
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
			nativeAccount.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}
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

			a := bodyOverrideTestAccount()
			a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}
			r, err := build(bodyOverrideTestContext(100, "downstream-session"), a)
			require.NoError(t, err)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			system := gjson.GetBytes(body, "system").Array()
			require.Len(t, system, 3)
			require.Equal(t, bodyOverrideVSCodeTestBilling, system[0].Get("text").String())
			require.Equal(t, bodyOverrideVSCodeSDKPrompt, system[1].Get("text").String())
			require.Equal(t, "客户原有说明", system[2].Get("text").String())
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

func TestAccountBodyOverrideVSCodeMCPToolRewriteAndRestore(t *testing.T) {
	a := bodyOverrideTestAccount()
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}

	longToolName := "very_long_alterdo_custom_workspace_diagnostic_tool_name_exceeding_sixty_four_chars"
	body := []byte(fmt.Sprintf(`{
		"model":"claude-opus-5-5",
		"max_tokens":1024,
		"tools":[
			{"name":"read_file","description":"read","input_schema":{"type":"object"}},
			{"name":"read","description":"short prefix","input_schema":{"type":"object"}},
			{"name":"mcp__already__ok","description":"keep","input_schema":{"type":"object"}},
			{"type":"web_search_20250305","name":"web_search"},
			{"name":%q,"description":"long","input_schema":{"type":"object"}}
		],
		"tool_choice":{"type":"tool","name":"read_file"},
		"messages":[
			{"role":"user","content":"hi"},
			{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"a.go"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}
		]
	}`, longToolName))

	c := bodyOverrideTestContext(168, "alterdo-sess")
	plan, err := prepareAccountBodyOverride(context.Background(), c, a, body)
	require.NoError(t, err)

	// 1. 验证出站 tools / tool_choice / 历史 tool_use 同步加 mcp__ext__ 前缀，且服务端内置工具与已有 mcp__ 工具保持原样。
	require.Equal(t, "mcp__ext__read_file", gjson.GetBytes(plan.Body, "tools.0.name").String())
	require.Equal(t, "mcp__ext__read", gjson.GetBytes(plan.Body, "tools.1.name").String())
	require.Equal(t, "mcp__already__ok", gjson.GetBytes(plan.Body, "tools.2.name").String())
	require.Equal(t, "web_search", gjson.GetBytes(plan.Body, "tools.3.name").String())
	mappedLong := gjson.GetBytes(plan.Body, "tools.4.name").String()
	require.True(t, strings.HasPrefix(mappedLong, "mcp__ext__"))
	require.LessOrEqual(t, len(mappedLong), maxAnthropicToolNameLen)
	require.Equal(t, "mcp__ext__read_file", gjson.GetBytes(plan.Body, "tool_choice.name").String())
	require.Equal(t, "mcp__ext__read_file", gjson.GetBytes(plan.Body, "messages.1.content.0.name").String())

	// 2. 验证同请求重试幂等：再次进入 prepareAccountBodyOverride 不会重复叠加 mcp__ext__ 前缀。
	again, err := prepareAccountBodyOverride(context.Background(), c, a, plan.Body)
	require.NoError(t, err)
	require.Equal(t, "mcp__ext__read_file", gjson.GetBytes(again.Body, "tools.0.name").String())
	require.Equal(t, mappedLong, gjson.GetBytes(again.Body, "tools.4.name").String())

	// 3. 验证响应侧 reverseToolNamesIfPresent 还原（包含长短前缀防冲突及超长哈希名精确还原）。
	sseLine := fmt.Sprintf(`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_2","name":"mcp__ext__read_file","input":{}}}`)
	require.Contains(t, string(reverseToolNamesIfPresent(c, []byte(sseLine))), `"name":"read_file"`)
	longLine := fmt.Sprintf(`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_3","name":%q,"input":{}}}`, mappedLong)
	require.Contains(t, string(reverseToolNamesIfPresent(c, []byte(longLine))), fmt.Sprintf(`"name":%q`, longToolName))

	// 4. 官方客户端跳过覆写，工具名不被修改也不写入 toolNameRewriteKey。
	nativeCtx := bodyOverrideTestContext(168, "native-sess")
	nativeCtx.Request.Header.Set("User-Agent", "claude-cli/2.1.126 (external, claude-vscode)")
	nativePlan, err := prepareAccountBodyOverride(context.Background(), nativeCtx, a, body)
	require.NoError(t, err)
	require.True(t, nativePlan.SkipHeaderOverrides)
	require.Equal(t, "read_file", gjson.GetBytes(nativePlan.Body, "tools.0.name").String())
	require.Nil(t, toolNameRewriteFromContext(nativeCtx))
}

func TestAccountBodyOverrideThinkingCompat(t *testing.T) {
	a := bodyOverrideTestAccount()
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}

	// claude-opus-5-5 不支持 enabled+budget_tokens，应自动转为 adaptive 并删除 budget_tokens。
	opusBody := []byte(`{"model":"claude-opus-5-5","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
	opusPlan, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(168, "s1"), a, opusBody)
	require.NoError(t, err)
	require.Equal(t, "adaptive", gjson.GetBytes(opusPlan.Body, "thinking.type").String())
	require.False(t, gjson.GetBytes(opusPlan.Body, "thinking.budget_tokens").Exists())

	// claude-sonnet-4-6 仍支持 enabled+budget_tokens，应保持原样不改写。
	sonnetBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
	sonnetPlan, err := prepareAccountBodyOverride(context.Background(), bodyOverrideTestContext(168, "s2"), a, sonnetBody)
	require.NoError(t, err)
	require.Equal(t, "enabled", gjson.GetBytes(sonnetPlan.Body, "thinking.type").String())
	require.Equal(t, int64(1024), gjson.GetBytes(sonnetPlan.Body, "thinking.budget_tokens").Int())
}

func TestAccountBodyOverridePassthroughToolRewriteEndToEnd(t *testing.T) {
	upstream := &anthropicHTTPUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"toolu_1","name":"mcp__ext__diagnostic_echo","input":{"text":"OK"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}}`,
			)),
		},
	}
	svc := &GatewayService{
		cfg:                  &config.Config{},
		httpUpstream:         upstream,
		responseHeaderFilter: compileResponseHeaderFilter(&config.Config{}),
	}
	a := bodyOverrideTestAccount()
	a.Credentials["api_key"] = "test-only-key"
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}

	reqBody := []byte(`{"model":"claude-opus-5-5","max_tokens":512,"tools":[{"name":"diagnostic_echo","description":"echo","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"call diagnostic_echo"}]}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
	c.Set("api_key", &APIKey{ID: 168})

	parsed := &ParsedRequest{Body: NewRequestBodyRef(reqBody), Model: "claude-opus-5-5"}
	_, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(context.Background(), c, a, anthropicPassthroughForwardInput{
		Body: reqBody, Parsed: parsed, RequestModel: "claude-opus-5-5", OriginalModel: "claude-opus-5-5", StartTime: time.Now(),
	})
	require.NoError(t, err)
	// 发往上游的是带 mcp__ext__ 前缀的工具名，回传给客户端的已还原为原名 diagnostic_echo。
	require.Equal(t, "mcp__ext__diagnostic_echo", gjson.GetBytes(upstream.lastBody, "tools.0.name").String())
	require.Equal(t, "diagnostic_echo", gjson.GetBytes(recorder.Body.Bytes(), "content.0.name").String())
}

func TestAccountBodyOverrideMCPToolNameCollisionAndStructuredRestore(t *testing.T) {
	a := bodyOverrideTestAccount()
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}

	// 客户端同时定义了 read_file 与 mcp__ext__read_file，验证后者被预留、前者自动避让不重名。
	body := []byte(`{
		"model":"claude-opus-5-5",
		"max_tokens":512,
		"tools":[
			{"name":"read_file","description":"custom","input_schema":{"type":"object"}},
			{"name":"mcp__ext__read_file","description":"existing mcp","input_schema":{"type":"object"}}
		],
		"messages":[{"role":"user","content":"hi"}]
	}`)
	c := bodyOverrideTestContext(168, "collision-sess")
	plan, err := prepareAccountBodyOverride(context.Background(), c, a, body)
	require.NoError(t, err)

	mappedReadFile := gjson.GetBytes(plan.Body, "tools.0.name").String()
	keptExistingMCP := gjson.GetBytes(plan.Body, "tools.1.name").String()
	require.Equal(t, "mcp__ext__read_file", keptExistingMCP)
	require.True(t, strings.HasPrefix(mappedReadFile, "mcp__ext__"))
	require.NotEqual(t, keptExistingMCP, mappedReadFile)
	require.LessOrEqual(t, len(mappedReadFile), maxAnthropicToolNameLen)

	// 验证结构化精准还原：只还原 tool_use.name，绝不误改 input 参数中的文件名和正文文本。
	nonStreamResp := fmt.Sprintf(
		`{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"text","text":"准备读取 %s.json"},{"type":"tool_use","id":"toolu_a","name":%q,"input":{"path":"%s.json"}},{"type":"tool_use","id":"toolu_b","name":"mcp__ext__read_file","input":{"path":"a.json"}}]}`,
		mappedReadFile, mappedReadFile, mappedReadFile,
	)
	restoredJSON := reverseToolNamesIfPresent(c, []byte(nonStreamResp))
	require.Equal(t, fmt.Sprintf("准备读取 %s.json", mappedReadFile), gjson.GetBytes(restoredJSON, "content.0.text").String())
	require.Equal(t, "read_file", gjson.GetBytes(restoredJSON, "content.1.name").String())
	require.Equal(t, fmt.Sprintf("%s.json", mappedReadFile), gjson.GetBytes(restoredJSON, "content.1.input.path").String())
	require.Equal(t, "mcp__ext__read_file", gjson.GetBytes(restoredJSON, "content.2.name").String())

	// 验证流式 SSE：content_block_start 还原 name，input_json_delta 原样保留不被误改。
	sseStart := fmt.Sprintf("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_a\",\"name\":%q,\"input\":{}}}\n\n", mappedReadFile)
	restoredStart := string(reverseToolNamesIfPresent(c, []byte(sseStart)))
	require.Contains(t, restoredStart, `"name":"read_file"`)

	sseDelta := fmt.Sprintf("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\\\"%s.json\\\"}\"}}", mappedReadFile)
	restoredDelta := string(reverseToolNamesIfPresent(c, []byte(sseDelta)))
	require.Equal(t, sseDelta, restoredDelta)

	// 验证 Responses 完整流式生命周期（output_item.added / arguments.delta / arguments.done / output_item.done / completed / incomplete）：
	// 工具名字段全部还原为 read_file，arguments/delta/正文中的文件名保持原样不被误改。
	respAdded := fmt.Sprintf("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":%q,\"arguments\":\"\"}}\n\n", mappedReadFile)
	require.Contains(t, string(reverseToolNamesIfPresent(c, []byte(respAdded))), `"name":"read_file"`)

	respArgDelta := fmt.Sprintf("data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":%q,\"delta\":\"{\\\"path\\\":\\\"%s.json\\\"}\"}", mappedReadFile, mappedReadFile)
	restoredArgDelta := reverseToolNamesIfPresent(c, []byte(respArgDelta))
	argDeltaJSON := strings.TrimPrefix(string(restoredArgDelta), "data: ")
	require.Equal(t, "read_file", gjson.Get(argDeltaJSON, "name").String())
	require.Equal(t, fmt.Sprintf(`{"path":"%s.json"}`, mappedReadFile), gjson.Get(argDeltaJSON, "delta").String())

	respArgDone := fmt.Sprintf("data: {\"type\":\"response.function_call_arguments.done\",\"item_id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":%q,\"arguments\":\"{\\\"path\\\":\\\"%s.json\\\"}\"}", mappedReadFile, mappedReadFile)
	restoredArgDone := reverseToolNamesIfPresent(c, []byte(respArgDone))
	argDoneJSON := strings.TrimPrefix(string(restoredArgDone), "data: ")
	require.Equal(t, "read_file", gjson.Get(argDoneJSON, "name").String())
	require.Equal(t, fmt.Sprintf(`{"path":"%s.json"}`, mappedReadFile), gjson.Get(argDoneJSON, "arguments").String())

	respCompleted := fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"检查 %s.json\"}]},{\"type\":\"function_call\",\"id\":\"fc_1\",\"name\":%q,\"arguments\":\"{\\\"path\\\":\\\"%s.json\\\"}\"}]}}", mappedReadFile, mappedReadFile, mappedReadFile)
	restoredCompleted := reverseToolNamesIfPresent(c, []byte(respCompleted))
	completedJSON := strings.TrimPrefix(string(restoredCompleted), "data: ")
	require.Equal(t, fmt.Sprintf("检查 %s.json", mappedReadFile), gjson.Get(completedJSON, "response.output.0.content.0.text").String())
	require.Equal(t, "read_file", gjson.Get(completedJSON, "response.output.1.name").String())
	require.Equal(t, fmt.Sprintf(`{"path":"%s.json"}`, mappedReadFile), gjson.Get(completedJSON, "response.output.1.arguments").String())

	respIncomplete := fmt.Sprintf("data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_2\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc_2\",\"name\":%q,\"arguments\":\"{}\"}]}}", mappedReadFile)
	restoredIncomplete := reverseToolNamesIfPresent(c, []byte(respIncomplete))
	incompleteJSON := strings.TrimPrefix(string(restoredIncomplete), "data: ")
	require.Equal(t, "read_file", gjson.Get(incompleteJSON, "response.output.0.name").String())
}

func TestAccountBodyOverrideForwardEntryOpus55ThinkingCompat(t *testing.T) {
	upstream := &anthropicHTTPUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"id":"msg_3","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`,
			)),
		},
	}
	svc := &GatewayService{
		cfg:                  &config.Config{},
		httpUpstream:         upstream,
		responseHeaderFilter: compileResponseHeaderFilter(&config.Config{}),
	}
	a := bodyOverrideTestAccount()
	a.Credentials["api_key"] = "test-only-key"
	a.Extra = map[string]any{"anthropic_passthrough": true}
	a.Credentials[credKeyBodyOverrides] = map[string]any{"system": bodyOverrideVSCodeTestBilling}

	// 从 Forward 真实入口传入 claude-opus-5-5 + thinking.type=enabled，验证不会被前置 validateClaude55Request 拦成 400。
	reqBody := []byte(`{"model":"claude-opus-5-5","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
	c.Set("api_key", &APIKey{ID: 168})

	parsed := &ParsedRequest{Body: NewRequestBodyRef(reqBody), Model: "claude-opus-5-5"}
	_, err := svc.Forward(context.Background(), c, a, parsed)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "adaptive", gjson.GetBytes(upstream.lastBody, "thinking.type").String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "thinking.budget_tokens").Exists())
}

func TestAccountBodyOverrideRejectsInvalidFinalClaudeParams(t *testing.T) {
	svc := &GatewayService{cfg: &config.Config{}}
	inboundBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)

	cases := []struct {
		name      string
		overrides map[string]any
		wantErr   string
	}{
		{
			name:      "max_tokens override blocked to protect inflight reservation",
			overrides: map[string]any{"max_tokens": 64000},
			wantErr:   "max_tokens",
		},
		{
			name:      "max_tokens over model limit also blocked",
			overrides: map[string]any{"max_tokens": 64001},
			wantErr:   "max_tokens",
		},
		{
			name:      "service_tier override blocked to protect billing multiplier",
			overrides: map[string]any{"service_tier": "priority"},
			wantErr:   "service_tier",
		},
		{
			name:      "speed override blocked to protect fast mode billing",
			overrides: map[string]any{"speed": "fast"},
			wantErr:   "speed",
		},
		{
			name:      "temperature out of range after override",
			overrides: map[string]any{"temperature": 2},
			wantErr:   "temperature: 2 is not in the allowed range [0, 1]",
		},
	}

	for _, tc := range cases {
		t.Run("messages_"+tc.name, func(t *testing.T) {
			a := bodyOverrideTestAccount()
			a.Credentials["api_key"] = "test-only-key"
			a.Credentials[credKeyBodyOverrides] = tc.overrides
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(inboundBody))
			c.Set("api_key", &APIKey{ID: 168})

			_, _, err := svc.buildUpstreamRequest(context.Background(), c, a, inboundBody, "test-only-key", "api_key", "claude-sonnet-4-5", false, false)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})

		t.Run("passthrough_"+tc.name, func(t *testing.T) {
			a := bodyOverrideTestAccount()
			a.Credentials["api_key"] = "test-only-key"
			a.Credentials[credKeyBodyOverrides] = tc.overrides
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(inboundBody))
			c.Set("api_key", &APIKey{ID: 168})

			_, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, a, inboundBody, "test-only-key")
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
