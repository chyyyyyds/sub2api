package handler

import (
	"errors"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/localdocument"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// prepareLocalResponsesDocuments 在调度和内容检查前完成解析。
// 第一阶段仅作用于 DeepSeek 平台的 HTTP Responses，其他渠道保留原生文件能力。
func (h *OpenAIGatewayHandler) prepareLocalResponsesDocuments(c *gin.Context, apiKey *service.APIKey, body []byte) ([]byte, bool) {
	if h.cfg != nil && h.cfg.Gateway.DisableLocalDocumentParsing {
		return body, true
	}
	if openAICompatibleRequestPlatform(c.Request.Context(), apiKey) != service.PlatformDeepseek {
		return body, true
	}
	// 压缩请求可能已经启动 SSE 心跳；不在压缩或其他协议入口接管附件。
	if c.Request.Method != http.MethodPost || !isBareOpenAIResponsesPath(c) || service.IsOpenAINativeCompactionV2(c) {
		return body, true
	}
	rewritten, _, err := localdocument.RewriteResponses(c.Request.Context(), body)
	if err == nil {
		return rewritten, true
	}
	var documentErr *localdocument.Error
	if !errors.As(err, &documentErr) {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "本地文档解析失败")
		return nil, false
	}
	errorType := "invalid_request_error"
	if documentErr.Status >= 500 {
		errorType = "api_error"
	}
	if documentErr.Status == http.StatusTooManyRequests {
		c.Header("Retry-After", "1")
	}
	// 解析失败时直接返回稳定错误，不调用上游、不参与账号池重试。
	c.JSON(documentErr.Status, gin.H{"error": gin.H{
		"type": errorType, "code": documentErr.Code, "message": documentErr.Message, "param": "input",
	}})
	return nil, false
}
