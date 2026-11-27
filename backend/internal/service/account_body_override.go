package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	credKeyBodyOverrideEnabled = "body_override_enabled"
	credKeyBodyOverrides       = "body_overrides"
	bodyOverrideIngressKey     = "account_body_override_ingress"
	maxBodyOverrideBytes       = 65536
)

// AccountBodyOverrideConfig 描述账号 credentials 中的正文覆写配置。
// @Description Anthropic API Key 账号的出站正文覆写；支持客户端自动跳过，其他请求自动隔离并同步会话标识。
type AccountBodyOverrideConfig struct {
	// Enabled 是否启用正文覆写，缺省关闭。
	Enabled bool `json:"body_override_enabled" example:"false"`
	// Overrides 需要合并的 JSON 字段；对象递归合并，system 前置追加，禁止修改 model、messages、stream。
	Overrides map[string]any `json:"body_overrides" swaggertype:"object"`
}

var bodyOverrideFieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var claudeDesktopUserAgent = regexp.MustCompile(`(?i)(?:^|\s)claude(?:-desktop)?/\d`)

// IsBodyOverrideEligible 仅对 Anthropic Messages API Key 账号开放，避免影响其他协议和 OAuth。
func (a *Account) IsBodyOverrideEligible() bool {
	return a != nil && a.Platform == PlatformAnthropic && a.Type == AccountTypeAPIKey
}

func (a *Account) IsBodyOverrideEnabled() bool {
	if !a.IsBodyOverrideEligible() {
		return false
	}
	enabled, _ := a.Credentials[credKeyBodyOverrideEnabled].(bool)
	return enabled
}

// NormalizeBodyOverrideCredentials 在新增、编辑、复制、批量保存时统一校验，禁止绕过前端直接提交危险配置。
func NormalizeBodyOverrideCredentials(credentials map[string]any) error {
	if credentials == nil {
		return nil
	}
	invalid := func(message string) error {
		return infraerrors.BadRequest("INVALID_BODY_OVERRIDE", message)
	}
	if value, ok := credentials[credKeyBodyOverrideEnabled]; ok {
		if _, valid := value.(bool); !valid {
			return invalid("正文覆写开关必须是布尔值")
		}
	}
	value, exists := credentials[credKeyBodyOverrides]
	if !exists {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > maxBodyOverrideBytes {
		return invalid("正文覆写必须是可序列化且不超过 64 KiB 的 JSON 对象")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return invalid("正文覆写必须是 JSON 对象")
	}
	for name, field := range fields {
		if !bodyOverrideFieldName.MatchString(name) || name == "model" || name == "messages" || name == "stream" {
			return invalid("正文覆写不允许修改 model、messages、stream 或使用非标准顶层字段名")
		}
		if name == "metadata" && !gjson.ParseBytes(field).IsObject() {
			return invalid("metadata 必须是 JSON 对象")
		}
		if name == "system" && !validBodyOverrideSystem(field) {
			return invalid("system 必须是字符串或由 text 文本块组成的数组")
		}
	}
	// 保留 JSON 数值精度，并将 map[string]string 等调用方类型统一为 JSON 对象。
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var normalized map[string]any
	if err := decoder.Decode(&normalized); err != nil {
		return invalid("正文覆写不是有效的 JSON 对象")
	}
	if !bodyOverrideDepthValid(normalized, 0) {
		return invalid("正文覆写 JSON 嵌套深度不能超过 16 层")
	}
	credentials[credKeyBodyOverrides] = normalized
	return nil
}

func bodyOverrideDepthValid(value any, depth int) bool {
	if depth > 16 {
		return false
	}
	switch object := value.(type) {
	case map[string]any:
		for _, child := range object {
			if !bodyOverrideDepthValid(child, depth+1) {
				return false
			}
		}
	case []any:
		for _, child := range object {
			if !bodyOverrideDepthValid(child, depth+1) {
				return false
			}
		}
	}
	return true
}

func validBodyOverrideSystem(raw []byte) bool {
	value := gjson.ParseBytes(raw)
	if value.Type == gjson.String {
		return true
	}
	if !value.IsArray() {
		return false
	}
	for _, block := range value.Array() {
		if !block.IsObject() || block.Get("type").String() != "text" || block.Get("text").Type != gjson.String || block.Get("text").String() == "" {
			return false
		}
	}
	return true
}

type bodyOverrideIngress struct {
	Supported bool
	KeyID     int64
	SessionID string
	DeviceID  string
}

type accountBodyOverridePlan struct {
	Body                []byte
	SessionID           string
	SkipHeaderOverrides bool
}

// supportedBodyOverrideClient 只读取覆写前的入站特征；绝不根据账号将要写出的 UA 判断。
func supportedBodyOverrideClient(ctx context.Context, headers http.Header, body []byte) bool {
	if IsClaudeCodeClient(ctx) {
		return true
	}
	ua := headers.Get("User-Agent")
	// 对官方 CLI、VS Code 扩展、桌面客户端及其轻量辅助请求采用保守跳过策略。
	if claudeCodeUAPattern.MatchString(ua) || claudeDesktopUserAgent.MatchString(ua) {
		return true
	}
	// 中转站可能替换 UA；兼容保留归因块的新客户端，以及只保留官方身份提示词的旧客户端。
	if ParseMetadataUserID(gjson.GetBytes(body, "metadata.user_id").String()) == nil {
		return false
	}
	return systemHasBillingAttributionBlock(body) || systemIncludesClaudeCodePrompt(gjson.GetBytes(body, "system").Value())
}

func bodyOverrideInputSession(headers http.Header, body []byte) (string, string) {
	header := strings.TrimSpace(headers.Get("X-Claude-Code-Session-Id"))
	var session, device string
	if parsed := ParseMetadataUserID(gjson.GetBytes(body, "metadata.user_id").String()); parsed != nil {
		session, device = strings.TrimSpace(parsed.SessionID), parsed.DeviceID
	} else if raw := gjson.GetBytes(body, "metadata.user_id").String(); gjson.Valid(raw) {
		// 自制客户端可能只提供 session_id；提取会话不要求具备官方 metadata 的全部字段。
		if value := gjson.Get(raw, "session_id"); value.Type == gjson.String {
			session = strings.TrimSpace(value.String())
			device = gjson.Get(raw, "device_id").String()
		}
	}
	// 两处标识冲突时无法可靠判定真实会话，退回按请求隔离，不随意归并对话。
	if header != "" && session != "" && header != session {
		return "", ""
	}
	if session == "" {
		session = header
	}
	if session == "" {
		for _, name := range []string{"Session-Id", "Session_Id", "Conversation-Id", "Conversation_Id", "X-Session-Id", "X-Conversation-Id"} {
			if session = strings.TrimSpace(headers.Get(name)); session != "" {
				break
			}
		}
	}
	if session == "" {
		for _, name := range []string{"session_id", "conversation_id"} {
			if value := gjson.GetBytes(body, name); value.Type == gjson.String {
				session = strings.TrimSpace(value.String())
				if session != "" {
					break
				}
			}
		}
	}
	if len(session) > 1024 {
		return "", ""
	}
	return session, device
}

func resolveBodyOverrideIngress(ctx context.Context, c *gin.Context, body []byte) *bodyOverrideIngress {
	if c != nil {
		if value, ok := c.Get(bodyOverrideIngressKey); ok {
			if cached, valid := value.(*bodyOverrideIngress); valid {
				return cached
			}
		}
	}
	headers := make(http.Header)
	state := &bodyOverrideIngress{}
	if c != nil && c.Request != nil {
		headers = c.Request.Header
		if value, ok := c.Get("api_key"); ok {
			if key, valid := value.(*APIKey); valid && key != nil {
				state.KeyID = key.ID
			}
		}
	}
	state.Supported = supportedBodyOverrideClient(ctx, headers, body)
	if !state.Supported {
		source, device := bodyOverrideInputSession(headers, body)
		if source != "" && state.KeyID > 0 {
			// 只使用真正的下游 Key ID 隔离，不用上游账号、出口 IP 或首句文本猜测用户身份。
			namespace := "account-body-override/v1/" + strconv.FormatInt(state.KeyID, 10)
			encoded, _ := json.Marshal([]string{namespace, device, source})
			state.SessionID = generateSessionUUID(string(encoded))
		} else {
			// 无会话或无已认证 Key 时，每个入站请求新建一次；本请求内重试复用，避免头体漂移。
			state.SessionID = uuid.NewString()
		}
		deviceSeed := "account-body-override/device/" + strconv.FormatInt(state.KeyID, 10)
		if state.KeyID <= 0 {
			deviceSeed += "/" + state.SessionID
		}
		digest := sha256.Sum256([]byte(deviceSeed))
		state.DeviceID = hex.EncodeToString(digest[:])
	}
	if c != nil {
		c.Set(bodyOverrideIngressKey, state)
	}
	return state
}

// prepareAccountBodyOverride 在各 Messages 出站构建器共享使用，不修改 c.Request 或账号配置。
func prepareAccountBodyOverride(ctx context.Context, c *gin.Context, account *Account, body []byte) (accountBodyOverridePlan, error) {
	plan := accountBodyOverridePlan{Body: body}
	if !account.IsBodyOverrideEnabled() {
		return plan, nil
	}
	state := resolveBodyOverrideIngress(ctx, c, body)
	if state.Supported {
		plan.SkipHeaderOverrides = true
		return plan, nil
	}
	// 热路径也验证一份独立配置，避免旧库数据或配置变更绕过保存校验。
	configuration := map[string]any{credKeyBodyOverrides: account.Credentials[credKeyBodyOverrides]}
	if configuration[credKeyBodyOverrides] == nil {
		configuration[credKeyBodyOverrides] = map[string]any{}
	}
	if err := NormalizeBodyOverrideCredentials(configuration); err != nil {
		return plan, err
	}
	raw, _ := json.Marshal(configuration[credKeyBodyOverrides])
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := fields[key]
		var err error
		if key == "system" {
			configured := gjson.ParseBytes(value)
			if configured.Type == gjson.String && configured.String() == "" || configured.IsArray() && len(configured.Array()) == 0 {
				continue // 空前缀不生成 system:null，也不覆盖客户原有系统说明。
			}
			value, err = prependBodyOverrideSystem(value, gjson.GetBytes(plan.Body, "system"))
		} else if gjson.ParseBytes(value).IsObject() {
			value, err = mergeBodyOverrideObject(gjson.GetBytes(plan.Body, key).Raw, value)
		}
		if err != nil {
			return plan, err
		}
		plan.Body, err = sjson.SetRawBytes(plan.Body, key, value)
		if err != nil {
			return plan, fmt.Errorf("合并正文覆写字段 %s 失败: %w", key, err)
		}
	}
	// 会话字段最后写入，配置中的固定 session/device 不能破坏隔离规则。
	userID := FormatMetadataUserID(state.DeviceID, "", state.SessionID, NewMetadataFormatMinVersion)
	var err error
	plan.Body, err = sjson.SetBytes(plan.Body, "metadata.user_id", userID)
	if err != nil {
		return plan, fmt.Errorf("写入正文会话标识失败: %w", err)
	}
	plan.SessionID = state.SessionID
	return plan, nil
}

func mergeBodyOverrideObject(original string, overrides []byte) ([]byte, error) {
	var base, patch map[string]json.RawMessage
	_ = json.Unmarshal([]byte(original), &base)
	if base == nil {
		base = map[string]json.RawMessage{}
	}
	if err := json.Unmarshal(overrides, &patch); err != nil {
		return nil, err
	}
	for key, value := range patch {
		if gjson.ParseBytes(value).IsObject() {
			merged, err := mergeBodyOverrideObject(string(base[key]), value)
			if err != nil {
				return nil, err
			}
			value = merged
		}
		base[key] = value
	}
	return json.Marshal(base)
}

func prependBodyOverrideSystem(prefix []byte, existing gjson.Result) ([]byte, error) {
	blocks := func(value gjson.Result) []json.RawMessage {
		if value.Type == gjson.String {
			text, _ := json.Marshal(map[string]string{"type": "text", "text": value.String()})
			return []json.RawMessage{text}
		}
		var result []json.RawMessage
		for _, block := range value.Array() {
			result = append(result, json.RawMessage(block.Raw))
		}
		return result
	}
	added, current := blocks(gjson.ParseBytes(prefix)), blocks(existing)
	// 重试再次进入构建器时不重复前置同一配置，避免提示词无限增长。
	matched := len(current) >= len(added)
	for i := 0; matched && i < len(added); i++ {
		var a, b any
		_ = json.Unmarshal(added[i], &a)
		_ = json.Unmarshal(current[i], &b)
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		matched = bytes.Equal(x, y)
	}
	if matched {
		return json.Marshal(current)
	}
	return json.Marshal(append(added, current...))
}

func (p accountBodyOverridePlan) applyHeaders(account *Account, headers http.Header) {
	if !p.SkipHeaderOverrides {
		account.ApplyHeaderOverrides(headers)
	}
	if p.SessionID != "" {
		deleteHeaderAllForms(headers, "X-Claude-Code-Session-Id")
		setHeaderRaw(headers, "X-Claude-Code-Session-Id", p.SessionID)
	}
}

// prepareAccountBodyOverrideProbe 用于管理员账号自检。探测正文由服务器合成，
// 不能将其中的官方模板误判成真实下游客户端；也不能复用管理员浏览器的会话信息。
func prepareAccountBodyOverrideProbe(ctx context.Context, account *Account, body []byte) (accountBodyOverridePlan, error) {
	if !account.IsBodyOverrideEnabled() {
		return accountBodyOverridePlan{Body: body}, nil
	}
	probe := &gin.Context{Request: &http.Request{Header: make(http.Header)}}
	probeContext := SetClaudeCodeClient(ctx, false)
	resolveBodyOverrideIngress(probeContext, probe, []byte(`{}`))
	return prepareAccountBodyOverride(probeContext, probe, account, body)
}
