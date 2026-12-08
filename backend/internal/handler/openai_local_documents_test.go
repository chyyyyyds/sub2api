package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareLocalResponsesDocumentsScope(t *testing.T) {
	data, err := os.ReadFile("../pkg/localdocument/testdata/lesson.docx")
	require.NoError(t, err)
	body := []byte(fmt.Sprintf(`{"model":"deepseek-flash","input":[{"role":"user","content":[{"type":"input_file","filename":"教学设计.docx","file_data":"%s"}]}]}`, base64.StdEncoding.EncodeToString(data)))
	for _, tc := range []struct {
		name, platform        string
		disabled, wantChanged bool
	}{
		{"DeepSeek开启", service.PlatformDeepseek, false, true},
		{"DeepSeek关闭", service.PlatformDeepseek, true, false},
		{"OpenAI保持原生", service.PlatformOpenAI, false, false},
		{"Gemini保持原生", service.PlatformGemini, false, false},
		{"Claude保持原生", service.PlatformAnthropic, false, false},
		{"Grok保持原生", service.PlatformGrok, false, false},
		{"Antigravity保持原生", service.PlatformAntigravity, false, false},
		{"Kimi保持原生", service.PlatformKimi, false, false},
		{"智谱保持原生", service.PlatformZhipu, false, false},
		{"MiniMax保持原生", service.PlatformMiniMax, false, false},
		{"OpenCode保持原生", service.PlatformOpenCodeGo, false, false},
		{"TypeSafe保持原生", service.PlatformTypeSafe, false, false},
		{"CommandCode保持原生", service.PlatformCommandCode, false, false},
		{"Cline保持原生", service.PlatformCline, false, false},
		{"未知平台保持原生", "unknown-provider", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1/responses", bytes.NewReader(body))
			h := &OpenAIGatewayHandler{cfg: &config.Config{Gateway: config.GatewayConfig{DisableLocalDocumentParsing: tc.disabled}}}
			got, ok := h.prepareLocalResponsesDocuments(c, &service.APIKey{Group: &service.Group{Platform: tc.platform}}, body)
			require.True(t, ok)
			if tc.wantChanged {
				require.Contains(t, gjson.GetBytes(got, "input.0.content.0.text").String(), "2. 学习作者鲜明的立场和严密的论证")
			} else {
				require.Equal(t, body, got)
			}
		})
	}
}

func TestPrepareLocalResponsesDocumentsCompositeAndEndpoints(t *testing.T) {
	data, err := os.ReadFile("../pkg/localdocument/testdata/lesson.docx")
	require.NoError(t, err)
	body := []byte(fmt.Sprintf(`{"model":"public-model-alias","input":[{"role":"user","content":[{"type":"input_file","filename":"目标.docx","file_data":"%s"}]}]}`, base64.StdEncoding.EncodeToString(data)))
	for _, tc := range []struct {
		name, platform, path, method string
		nativeCompact, changed       bool
	}{
		{"复合分组DeepSeek", service.PlatformDeepseek, "/v1/responses", "POST", false, true},
		{"复合分组OpenAI", service.PlatformOpenAI, "/v1/responses", "POST", false, false},
		{"复合分组Claude", service.PlatformAnthropic, "/v1/responses", "POST", false, false},
		{"复合分组Gemini", service.PlatformGemini, "/v1/responses", "POST", false, false},
		{"复合分组Grok", service.PlatformGrok, "/v1/responses", "POST", false, false},
		{"根Responses入口", service.PlatformDeepseek, "/responses", "POST", false, true},
		{"OpenAI前缀入口", service.PlatformDeepseek, "/openai/v1/responses", "POST", false, true},
		{"压缩入口不接管", service.PlatformDeepseek, "/v1/responses/compact", "POST", false, false},
		{"原生压缩不接管", service.PlatformDeepseek, "/responses", "POST", true, false},
		{"Chat入口不接管", service.PlatformDeepseek, "/v1/chat/completions", "POST", false, false},
		{"Messages入口不接管", service.PlatformDeepseek, "/v1/messages", "POST", false, false},
		{"WebSocket入口不接管", service.PlatformDeepseek, "/v1/responses", "GET", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(tc.method, tc.path, bytes.NewReader(body))
			c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), tc.platform))
			if tc.nativeCompact {
				service.MarkOpenAINativeCompactionV2(c)
			}
			h := &OpenAIGatewayHandler{}
			got, ok := h.prepareLocalResponsesDocuments(c, &service.APIKey{Group: &service.Group{Platform: service.PlatformComposite}}, body)
			require.True(t, ok)
			require.False(t, c.Writer.Written())
			if tc.changed {
				require.Contains(t, gjson.GetBytes(got, "input.0.content.0.text").String(), "教学目标")
			} else {
				require.Equal(t, body, got)
			}
		})
	}
}

func TestPrepareLocalResponsesDocumentsNormalRequestsStayUntouched(t *testing.T) {
	// 不安装解析工具、客户端已取消时，普通请求仍然原样返回，不取得解析槽位。
	t.Setenv("PATH", t.TempDir())
	for _, body := range [][]byte{
		[]byte(`{"model":"deepseek-flash","input":"普通聊天"}`),
		[]byte(`{"model":"deepseek-flash","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`),
		[]byte(`{"model":"deepseek-flash","tools":[{"type":"function","name":"read_file"}],"input":[{"type":"function_call_output","call_id":"c1","output":"工具执行结果"}]}`),
		[]byte(`{"model":"deepseek-flash","input":[{"role":"user","content":[{"type":"input_file","filename":"已上传.pdf","file_id":"file-api-1"}]}]}`),
		[]byte(`{"model":"deepseek-flash","input":[{"role":"user","content":[{"type":"input_file","filename":"记录.txt","file_data":"aGVsbG8="}]}]}`),
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", bytes.NewReader(body))
		ctx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(ctx)
		h := &OpenAIGatewayHandler{}
		got, ok := h.prepareLocalResponsesDocuments(c, &service.APIKey{Group: &service.Group{Platform: service.PlatformDeepseek}}, body)
		require.True(t, ok)
		require.Equal(t, body, got)
		require.False(t, c.Writer.Written())
	}
}

func TestPrepareLocalResponsesDocumentsRejectsBeforeStream(t *testing.T) {
	for _, stream := range []bool{false, true} {
		body := []byte(fmt.Sprintf(`{"model":"deepseek-flash","stream":%t,"input":[{"role":"user","content":[{"type":"input_file","filename":"损坏.pdf","file_data":"@@@"}]}]}`, stream))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", bytes.NewReader(body))
		h := &OpenAIGatewayHandler{}
		got, ok := h.prepareLocalResponsesDocuments(c, &service.APIKey{Group: &service.Group{Platform: service.PlatformDeepseek}}, body)
		require.False(t, ok)
		require.Nil(t, got)
		require.Equal(t, 400, w.Code)
		require.Equal(t, "invalid_document_encoding", gjson.Get(w.Body.String(), "error.code").String())
		require.Equal(t, "input", gjson.Get(w.Body.String(), "error.param").String())
	}
}
