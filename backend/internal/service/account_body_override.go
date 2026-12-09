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

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	credKeyBodyOverrideEnabled  = "body_override_enabled"
	credKeyBodyOverrides        = "body_overrides"
	bodyOverrideIngressKey      = "account_body_override_ingress"
	maxBodyOverrideBytes        = 65536
	bodyOverrideVSCodeSDKPrompt = "You are a Claude agent, built on Anthropic's Claude Agent SDK."
	bodyOverrideMCPToolPrefix   = "mcp__ext__"
	maxAnthropicToolNameLen     = 64
)

// AccountBodyOverrideConfig 描述账号 credentials 中的正文覆写配置。
// @Description Anthropic API Key 账号的出站正文覆写；支持客户端自动跳过，其他请求自动隔离并同步会话标识。
type AccountBodyOverrideConfig struct {
	// Enabled 是否启用正文覆写，缺省关闭。
	Enabled bool `json:"body_override_enabled" example:"false"`
	// Overrides 需要合并的 JSON 字段；system 前置追加，VS Code 归因前缀自动补齐 SDK 身份块，禁止修改 model、messages、stream 及 max_tokens/max_completion_tokens/max_output_tokens/service_tier/speed 等计费相关字段。
	Overrides map[string]any `json:"body_overrides" swaggertype:"object"`
}

var bodyOverrideFieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var claudeDesktopUserAgent = regexp.MustCompile(`(?i)(?:^|\s)claude(?:-desktop)?/\d`)

// protectedBodyOverrideFields 受保护的顶层字段：
// - model/messages/stream 属于协议路由核心字段；
// - max_tokens/max_completion_tokens/max_output_tokens/service_tier/speed 直接影响在途余额预留与计费倍率，
//   禁止在准入预留之后通过账号正文覆写上调或改写，防止绕过低余额严格预留防穿仓。
var protectedBodyOverrideFields = map[string]struct{}{
	"model":                 {},
	"messages":              {},
	"stream":                {},
	"max_tokens":            {},
	"max_completion_tokens": {},
	"max_output_tokens":     {},
	"service_tier":          {},
	"speed":                 {},
}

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
		if _, protected := protectedBodyOverrideFields[name]; protected || !bodyOverrideFieldName.MatchString(name) {
			return invalid("正文覆写不允许修改 model、messages、stream、max_tokens、max_completion_tokens、max_output_tokens、service_tier、speed 或使用非标准顶层字段名")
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
	// 当命中 VS Code 客户端伪装时，将第三方裸工具名透明映射为 mcp__ext__ 前缀，
	// 并将映射表存入 gin.Context，由响应侧 reverseToolNamesIfPresent 自动还原。
	if isVSCodeBodyOverrideSystem(plan.Body) {
		var existingRW *ToolNameRewrite
		if c != nil {
			existingRW = toolNameRewriteFromContext(c)
		}
		if rw := buildBodyOverrideMCPToolRewrite(plan.Body, existingRW); rw != nil {
			plan.Body = applyToolNameRewritePreservingCache(plan.Body, rw)
			if c != nil {
				c.Set(toolNameRewriteKey, rw)
			}
		}
	}
	// 兼容仅支持 adaptive 思考的新版模型（如 claude-opus-5-5），避免旧版 enabled+budget_tokens 触发上游 400。
	plan.Body = sanitizeBodyOverrideThinking(plan.Body)
	// 正文覆写合并完成后，按最终模型与最终正文重新校验 Claude 输出上限与采样参数，
	// 防止账号覆写将合法入站请求改写为超限 max_tokens 或非法 temperature/top_p/top_k 后绕过入站校验。
	if finalModel := strings.TrimSpace(gjson.GetBytes(plan.Body, "model").String()); finalModel != "" {
		if err := ValidateClaudeMaxTokensRequest(plan.Body, finalModel); err != nil {
			return plan, err
		}
		apiVersion := ""
		if c != nil && c.Request != nil {
			apiVersion = strings.TrimSpace(c.Request.Header.Get("anthropic-version"))
		}
		if overrideVer, ok := account.HeaderOverrideValue("anthropic-version"); ok && !plan.SkipHeaderOverrides && strings.TrimSpace(overrideVer) != "" {
			apiVersion = strings.TrimSpace(overrideVer)
		}
		if err := ValidateClaudeSamplingRequest(plan.Body, finalModel, apiVersion); err != nil {
			return plan, err
		}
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
			if value.String() == "" {
				return nil // 空字符串与未传 system 一致，不向上游发送空文本块。
			}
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
	// 兼容已保存的 VS Code 单段模板：归因头后紧接 SDK 身份块，再保留配置及客户原有内容。
	// 只补齐账号配置前缀，不删除或替换客户归因块；客户端跳过、请求头和会话隔离仍由原逻辑处理。
	if len(added) > 0 {
		first := gjson.GetBytes(added[0], "text").String()
		if strings.HasPrefix(first, "x-anthropic-billing-header:") && strings.Contains(first, "cc_entrypoint=claude-vscode;") {
			if len(added) < 2 || gjson.GetBytes(added[1], "text").String() != bodyOverrideVSCodeSDKPrompt {
				identity, _ := json.Marshal(map[string]string{"type": "text", "text": bodyOverrideVSCodeSDKPrompt})
				completed := make([]json.RawMessage, 0, len(added)+1)
				completed = append(completed, added[0], identity)
				added = append(completed, added[1:]...)
			}
		}
	}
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

func (p accountBodyOverridePlan) applyHeaders(ctx context.Context, account *Account, headers http.Header) {
	if !p.SkipHeaderOverrides {
		account.ApplyHeaderOverrides(ctx, headers)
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

// isVSCodeBodyOverrideSystem 判断覆写后的请求正文是否携带 VS Code 归因块。
// 仅在伪装为 VS Code 插件时才对第三方工具名补齐 mcp__ 前缀，避免误伤其他普通覆写配置。
func isVSCodeBodyOverrideSystem(body []byte) bool {
	system := gjson.GetBytes(body, "system")
	if !system.IsArray() {
		return false
	}
	blocks := system.Array()
	if len(blocks) == 0 {
		return false
	}
	first := blocks[0].Get("text").String()
	return strings.HasPrefix(first, "x-anthropic-billing-header:") && strings.Contains(first, "cc_entrypoint=claude-vscode;")
}

// buildBodyOverrideMCPToolRewrite 扫描请求体中的 tools、tool_choice 和历史 tool_use，
// 为所有非 mcp__ 开头的自定义工具构造 mcp__ext__ 双向映射表；合并已有映射以保证同请求重试幂等，
// 同时预留客户端已存在的全部原始工具名（含已有 mcp__ 工具），避免生成别名时重名冲突。
func buildBodyOverrideMCPToolRewrite(body []byte, existing *ToolNameRewrite) *ToolNameRewrite {
	rw := &ToolNameRewrite{
		Forward:        make(map[string]string),
		Reverse:        make(map[string]string),
		StructuredOnly: true,
	}
	// reserved 记录所有已占用的出站工具名（含已有映射目标与客户端原始工具名），防止别名碰撞。
	reserved := make(map[string]string)
	if existing != nil {
		for k, v := range existing.Forward {
			rw.Forward[k] = v
		}
		for k, v := range existing.Reverse {
			rw.Reverse[k] = v
			reserved[k] = v
		}
	}

	var candidates []string
	seen := make(map[string]struct{})
	reserve := func(name string) {
		if name == "" {
			return
		}
		if _, ok := reserved[name]; !ok {
			reserved[name] = name
		}
	}
	collect := func(name string) {
		if name == "" {
			return
		}
		// 先预留原始名称（特别是已带 mcp__ 前缀的工具），避免被其他工具的别名撞名。
		reserve(name)
		if strings.HasPrefix(name, "mcp__") {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		candidates = append(candidates, name)
	}

	if tools := gjson.GetBytes(body, "tools"); tools.IsArray() {
		tools.ForEach(func(_, tool gjson.Result) bool {
			name := tool.Get("name").String()
			if shouldMimicToolName(tool.Get("type").String()) {
				collect(name)
			} else {
				reserve(name)
			}
			return true
		})
	}
	if choice := gjson.GetBytes(body, "tool_choice"); choice.Get("type").String() == "tool" {
		collect(choice.Get("name").String())
	}
	if messages := gjson.GetBytes(body, "messages"); messages.IsArray() {
		messages.ForEach(func(_, msg gjson.Result) bool {
			content := msg.Get("content")
			if content.IsArray() {
				content.ForEach(func(_, block gjson.Result) bool {
					if block.Get("type").String() == "tool_use" {
						collect(block.Get("name").String())
					}
					return true
				})
			}
			return true
		})
	}

	for _, name := range candidates {
		if _, exists := rw.Forward[name]; exists {
			continue
		}
		mapped := mapBodyOverrideMCPToolName(name, reserved)
		rw.Forward[name] = mapped
		rw.Reverse[mapped] = name
		reserved[mapped] = name
	}

	if len(rw.Forward) == 0 {
		return nil
	}

	rw.ReverseOrdered = make([][2]string, 0, len(rw.Reverse))
	for fake, realName := range rw.Reverse {
		rw.ReverseOrdered = append(rw.ReverseOrdered, [2]string{fake, realName})
	}
	// 按假名长度降序排列，防止短假名是长假名前缀时在响应还原阶段被误替换。
	sort.SliceStable(rw.ReverseOrdered, func(i, j int) bool {
		if len(rw.ReverseOrdered[i][0]) != len(rw.ReverseOrdered[j][0]) {
			return len(rw.ReverseOrdered[i][0]) > len(rw.ReverseOrdered[j][0])
		}
		return rw.ReverseOrdered[i][0] < rw.ReverseOrdered[j][0]
	})
	return rw
}

// mapBodyOverrideMCPToolName 生成满足 Anthropic 64 字符上限的确定性 mcp__ext__ 工具名。
func mapBodyOverrideMCPToolName(name string, used map[string]string) string {
	candidate := bodyOverrideMCPToolPrefix + name
	if len(candidate) <= maxAnthropicToolNameLen {
		if existing, conflict := used[candidate]; !conflict || existing == name {
			return candidate
		}
	}
	sum := sha256.Sum256([]byte(name))
	hash8 := hex.EncodeToString(sum[:])[:8]
	// 10(prefix) + 45(head) + 1(_) + 8(hash) = 64 字符，确保不超限且多轮对话结果稳定。
	headLen := maxAnthropicToolNameLen - len(bodyOverrideMCPToolPrefix) - 1 - len(hash8)
	if headLen > len(name) {
		headLen = len(name)
	}
	base := fmt.Sprintf("%s%s_%s", bodyOverrideMCPToolPrefix, name[:headLen], hash8)
	if existing, conflict := used[base]; !conflict || existing == name {
		return base
	}
	for suffix := 1; ; suffix++ {
		tag := strconv.Itoa(suffix)
		trimLen := headLen - len(tag) - 1
		if trimLen < 0 {
			trimLen = 0
		}
		alt := fmt.Sprintf("%s%s_%s_%s", bodyOverrideMCPToolPrefix, name[:trimLen], hash8, tag)
		if existing, conflict := used[alt]; !conflict || existing == name {
			return alt
		}
	}
}

// applyToolNameRewritePreservingCache 仅替换请求体中的工具名，不额外修改 cache_control 断点。
func applyToolNameRewritePreservingCache(body []byte, rw *ToolNameRewrite) []byte {
	if rw == nil || len(rw.Forward) == 0 {
		return body
	}
	var edits []toolNameSpan
	addName := func(name gjson.Result) {
		if !name.Exists() {
			return
		}
		fake, ok := rw.Forward[name.String()]
		if !ok {
			return
		}
		encoded, err := json.Marshal(fake)
		if err != nil || name.Index < 0 || name.Index+len(name.Raw) > len(body) ||
			!bytes.Equal(body[name.Index:name.Index+len(name.Raw)], []byte(name.Raw)) {
			return
		}
		edits = append(edits, toolNameSpan{name.Index, name.Index + len(name.Raw), encoded})
	}

	if tools := gjson.GetBytes(body, "tools"); tools.IsArray() {
		tools.ForEach(func(_, tool gjson.Result) bool {
			if shouldMimicToolName(tool.Get("type").String()) {
				addName(tool.Get("name"))
			}
			return true
		})
	}
	if choice := gjson.GetBytes(body, "tool_choice"); choice.Get("type").String() == "tool" {
		addName(choice.Get("name"))
	}
	if messages := gjson.GetBytes(body, "messages"); messages.IsArray() {
		messages.ForEach(func(_, msg gjson.Result) bool {
			content := msg.Get("content")
			if content.IsArray() {
				content.ForEach(func(_, block gjson.Result) bool {
					if block.Get("type").String() == "tool_use" {
						addName(block.Get("name"))
					}
					return true
				})
			}
			return true
		})
	}
	if len(edits) == 0 {
		return body
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	out := make([]byte, 0, len(body)+len(edits)*len(bodyOverrideMCPToolPrefix))
	pos := 0
	for _, edit := range edits {
		if edit.start < pos {
			continue
		}
		out = append(out, body[pos:edit.start]...)
		out = append(out, edit.value...)
		pos = edit.end
	}
	return append(out, body[pos:]...)
}

// sanitizeBodyOverrideThinkingForValidation 在 Forward / CountTokens 前置校验前调用：
// 当账号开启了正文覆写且入站为非官方客户端时，按目标模型先对副本做 thinking 兼容转换，
// 避免 validateClaude55Request 提前以 400 拦截，且不修改共享的 parsed.Body。
func sanitizeBodyOverrideThinkingForValidation(ctx context.Context, c *gin.Context, account *Account, body []byte, modelID string) []byte {
	if account == nil || !account.IsBodyOverrideEnabled() {
		return body
	}
	if resolveBodyOverrideIngress(ctx, c, body).Supported {
		return body
	}
	return sanitizeBodyOverrideThinkingForModel(body, modelID)
}

// sanitizeBodyOverrideThinking 兼容新版 Claude 模型（如 Opus 4.7+/5.x、Fable 5、Sonnet 5.5）的思考参数：
// 这类模型已废弃旧版固定预算 thinking.type="enabled"，需要自动转为 adaptive 并移除 budget_tokens。
func sanitizeBodyOverrideThinking(body []byte) []byte {
	return sanitizeBodyOverrideThinkingForModel(body, gjson.GetBytes(body, "model").String())
}

func sanitizeBodyOverrideThinkingForModel(body []byte, modelID string) []byte {
	thinking := gjson.GetBytes(body, "thinking")
	if !thinking.Exists() || !thinking.IsObject() {
		return body
	}
	thinkingType := thinking.Get("type").String()
	if thinkingType == "" {
		return body
	}
	if isBedrockFable5(modelID) {
		if thinkingType == "enabled" {
			body, _ = sjson.SetBytes(body, "thinking.type", "adaptive")
		}
		if thinkingType == "enabled" || thinkingType == "adaptive" {
			body, _ = sjson.DeleteBytes(body, "thinking.budget_tokens")
		}
		return body
	}
	if claude.IsSonnet55(modelID) {
		switch thinkingType {
		case "enabled":
			body, _ = sjson.SetBytes(body, "thinking.type", "adaptive")
			body, _ = sjson.DeleteBytes(body, "thinking.budget_tokens")
		case "disabled":
			body, _ = sjson.SetBytes(body, "thinking.type", "between_tools")
		}
		return body
	}
	if isBedrockOpus47OrNewer(modelID) && thinkingType == "enabled" {
		body, _ = sjson.SetBytes(body, "thinking.type", "adaptive")
		body, _ = sjson.DeleteBytes(body, "thinking.budget_tokens")
	}
	return body
}
