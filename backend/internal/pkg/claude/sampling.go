package claude

import "strings"

var temperatureRejectingFamilies = []string{
	"claude-opus-4-7",
	"claude-opus-4-8",
}

func RejectsTemperature(model string) bool {
	if IsOpus55(model) || IsFable52(model) || IsMythos52(model) {
		return true
	}
	id := normalizeEffortModelID(model)
	for _, family := range temperatureRejectingFamilies {
		if id == family || strings.HasPrefix(id, family+"-") {
			return true
		}
	}
	return false
}

// IsClaudeModel 复用现有模型名规范化，识别带供应商前缀、日期和本地后缀的 Claude 模型。
func IsClaudeModel(model string) bool {
	return strings.HasPrefix(normalizeEffortModelID(model), "claude-")
}

// HasFixedSampling 仅标记官方已明确不支持自定义采样的新模型，未知型号不猜测能力。
func HasFixedSampling(model string) bool {
	id := normalizeEffortModelID(model)
	for _, family := range []string{
		"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5",
		"claude-opus-4.7", "claude-opus-4.8",
		"claude-sonnet-5", "claude-haiku-5-5",
		"claude-fable-5", "claude-mythos-5", "claude-mythos-preview",
	} {
		if id == family || strings.HasPrefix(id, family+"-") || strings.HasPrefix(id, family+".") ||
			strings.HasPrefix(id, family+"@") || strings.HasPrefix(id, family+":") {
			return true
		}
	}
	return false
}
