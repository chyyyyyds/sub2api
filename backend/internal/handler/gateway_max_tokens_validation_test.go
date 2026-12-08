package handler

import (
	"fmt"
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

func TestGatewayMessagesRejectsMaxTokensBeforeStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, model := range []string{"claude-opus-5-5", "claude-fable-5-2"} {
		for _, stream := range []bool{false, true} {
			for _, ua := range []string{"curl/8.0", "claude-cli/2.1.126 (external, claude-vscode)"} {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", model, stream, ua), func(t *testing.T) {
					body := fmt.Sprintf(`{"model":%q,"stream":%v,"max_tokens":130000,"messages":[{"role":"user","content":"hi"}]}`, model, stream)
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
					c.Request.Header.Set("User-Agent", ua)
					c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 1, UserID: 1})
					c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
					// 无并发队列、号池和传输器依赖，超限请求应直接返回 JSON 400。
					(&GatewayHandler{}).Messages(c)
					require.Equal(t, http.StatusBadRequest, rec.Code)
					require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
					require.JSONEq(t, fmt.Sprintf(`{"type":"error","error":{"type":"invalid_request_error","message":%q}}`, "max_tokens: 130000 > 128000, which is the maximum allowed number of output tokens for "+model), rec.Body.String())
					require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
					require.NotContains(t, rec.Body.String(), "event:")
				})
			}
		}
	}
}
