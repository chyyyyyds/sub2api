package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayMessagesRejectsSamplingBeforeStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, ua := range []string{"curl/8.0", "claude-cli/2.1.126 (external, claude-vscode)", "Claude/1.0.0"} {
		for _, tc := range []struct{ field, version, message string }{
			{`"temperature":5`, "2023-06-01", "temperature: 5 is not in the allowed range [0, 1]"},
			{`"top_p":3`, "2023-06-01", "top_p: 3 is not in the allowed range [0, 1]"},
			{`"top_k":-1`, "2023-06-01", "top_k must be a non-negative integer"},
			{`"temperature":{}`, "2023-06-01", "temperature must be a number"},
			{`"temperature":1`, "2026-10-21", "temperature is not supported in Anthropic API version 2026-10-21"},
		} {
			t.Run(ua+tc.field+tc.version, func(t *testing.T) {
				body := `{"model":"claude-opus-5-5","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}],` + tc.field + `}`
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				c.Request.Header.Set("User-Agent", ua)
				c.Request.Header.Set("anthropic-version", tc.version)
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 1, UserID: 1})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
				// 无并发、审计或号池依赖也能返回 400，确保没有排队、上游调用或 SSE 心跳。
				(&GatewayHandler{}).Messages(c)
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
				require.Equal(t, "error", gjson.Get(rec.Body.String(), "type").String())
				require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
				require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), tc.message)
				require.NotContains(t, rec.Body.String(), "event:")
			})
		}
	}
}
