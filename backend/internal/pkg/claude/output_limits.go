package claude

import "strings"

// MaxOutputTokens 返回普通 Messages 请求的已知官方最大输出量；未知型号返回 0。
// 只维护明确型号，避免将未来型号或第三方模型错误地套用旧上限。
// 来源：https://platform.claude.com/docs/en/build-with-claude/thinking#output-limits
// 核对日期：2026-11-29；Message Batches 专用的 300K beta 不适用于此处。
func MaxOutputTokens(model string) int {
	// 复用供应商前缀、快照日期及 thinking 后缀的规范化，兼容 Bedrock 版本后缀。
	id := normalizeEffortModelID(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(model)), "-v1:0"))
	id = strings.ReplaceAll(id, ".", "-")
	switch id {
	case "claude-fable-5-2", "claude-mythos-5-2", "claude-fable-5-1", "claude-mythos-5-1",
		"claude-fable-5", "claude-mythos-5", "claude-mythos-preview",
		"claude-opus-5-5", "claude-opus-5", "claude-opus-4-8", "claude-opus-4-7", "claude-opus-4-6",
		"claude-sonnet-5-5", "claude-sonnet-5", "claude-sonnet-4-6", "claude-haiku-5-5":
		return 128000
	case "claude-opus-4-5", "claude-sonnet-4-5", "claude-haiku-4-5":
		return 64000
	default:
		return 0
	}
}
