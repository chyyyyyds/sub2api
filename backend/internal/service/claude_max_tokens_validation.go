package service

import (
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
)

// ValidateClaudeMaxTokensRequest 在出站前校验已知 Claude 型号的输出上限，不改写请求。
// @Description body 为原始请求 JSON，其中 max_tokens 为客户端要求的最大输出量；model 为请求或映射后的模型名。返回 nil 表示上限检查通过，否则返回包含请求值、官方上限及模型名的英文错误消息。
func ValidateClaudeMaxTokensRequest(body []byte, model string) error {
	limit := claude.MaxOutputTokens(model)
	if limit == 0 {
		return nil
	}
	// 此处只校验上限；缺省字段、类型及其他请求约束继续沿用原有处理。
	value := gjson.GetBytes(body, "max_tokens")
	if value.Type == gjson.Number && value.Float() > float64(limit) {
		return fmt.Errorf("max_tokens: %s > %d, which is the maximum allowed number of output tokens for %s", value.Raw, limit, model)
	}
	return nil
}
