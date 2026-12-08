package service

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
)

// ValidateClaudeSamplingRequest 校验 Claude 请求的采样字段，不修改或补齐请求正文。
// @Description body 为原始请求 JSON，model 为本次校验使用的模型，apiVersion 为客户端声明的 Anthropic API 版本；返回英文参数错误，nil 表示通过。
// 调用方应在内容检查、并发排队和 SSE 输出之前校验；账号映射后再次校验实际模型。
func ValidateClaudeSamplingRequest(body []byte, model, apiVersion string) error {
	// 第三方兼容模型与 OpenAI 模型保留各自的参数契约，不套用 Claude 的范围和版本限制。
	if !claude.IsClaudeModel(model) {
		return nil
	}
	fields := []string{"temperature", "top_p", "top_k"}
	hasParameters := false
	for _, field := range fields {
		value := gjson.GetBytes(body, field)
		if !value.Exists() {
			continue
		}
		hasParameters = true
		if value.Type != gjson.Number {
			return fmt.Errorf("%s must be a number", field)
		}
		number := value.Float()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return fmt.Errorf("%s must be a finite number", field)
		}
		if field == "top_k" {
			if number < 0 || number != math.Trunc(number) {
				return fmt.Errorf("top_k must be a non-negative integer")
			}
		} else if number < 0 || number > 1 {
			return fmt.Errorf("%s: %g is not in the allowed range [0, 1]", field, number)
		}
	}
	if !hasParameters {
		return nil
	}
	// 新 API 已移除全部采样字段；旧客户端未声明版本时沿用现有旧版本默认行为。
	version := strings.TrimSpace(apiVersion)
	if claudeSamplingParametersRemoved(version) {
		for _, field := range fields {
			if gjson.GetBytes(body, field).Exists() {
				return fmt.Errorf("%s is not supported in Anthropic API version %s; omit this parameter", field, version)
			}
		}
	}
	if !claude.HasFixedSampling(model) {
		return nil
	}
	// 兼容官方旧版客户端单独携带的默认值，既不依据 UA 绕过，也不静默覆盖用户参数。
	if value := gjson.GetBytes(body, "temperature"); value.Exists() && value.Float() != 1 {
		return fmt.Errorf("%s does not support non-default temperature; omit temperature or set it to 1", model)
	}
	if value := gjson.GetBytes(body, "top_p"); value.Exists() && value.Float() != 0.99 {
		return fmt.Errorf("%s does not support non-default top_p; omit top_p or set it to 0.99", model)
	}
	if gjson.GetBytes(body, "top_k").Exists() {
		return fmt.Errorf("%s does not support top_k; omit this parameter", model)
	}
	if gjson.GetBytes(body, "temperature").Exists() && gjson.GetBytes(body, "top_p").Exists() {
		return fmt.Errorf("%s does not allow temperature and top_p together; omit at least one parameter", model)
	}
	return nil
}

// claudeSamplingParametersRemoved 只识别合法日期版本，不顺带改变未知版本的原有处理。
func claudeSamplingParametersRemoved(version string) bool {
	version = strings.TrimSpace(version)
	_, err := time.Parse("2006-01-02", version)
	return err == nil && version >= "2026-10-21"
}
