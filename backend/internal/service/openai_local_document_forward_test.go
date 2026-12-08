package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/localdocument"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 验证同一份已解析正文在原生 Responses 和降级 Chat Completions 中均不会丢失。
func TestLocalDocumentForwardNativeAndChat(t *testing.T) {
	data, err := os.ReadFile("../pkg/localdocument/testdata/lesson.docx")
	require.NoError(t, err)
	for _, protocol := range []string{APIProtocolResponses, APIProtocolChatCompletions} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", protocol, stream), func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"model":"deepseek-flash","stream":%t,"input":[{"role":"user","content":[{"type":"input_text","text":"逐字返回第2条目标"},{"type":"input_file","filename":"教学设计.docx","file_data":"%s"}]}]}`, stream, base64.StdEncoding.EncodeToString(data)))
				body, changed, err := localdocument.RewriteResponses(context.Background(), body)
				require.NoError(t, err)
				require.True(t, changed)
				account := deepSeekNativeResponsesImageAccount()
				account.Credentials["api_protocol"] = protocol
				response := `{"id":"resp_document","object":"response","model":"deepseek-flash","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":100,"output_tokens":2,"total_tokens":102}}`
				contentType := "application/json"
				if protocol == APIProtocolChatCompletions {
					response = deepSeekChatFallbackOKBody
				}
				if stream {
					contentType = "text/event-stream"
					if protocol == APIProtocolResponses {
						response = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + response + "}\n\n"
					} else {
						response = "data: {\"id\":\"chatcmpl_document\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":2,\"total_tokens\":102}}\n\ndata: [DONE]\n\n"
					}
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(response))}}
				svc := &OpenAIGatewayService{cfg: deepSeekChatFallbackTestConfig(), httpUpstream: upstream}
				c := newDeepSeekChatFallbackContext(t, body)
				result, err := svc.Forward(context.Background(), c, account, body)
				require.NoError(t, err)
				require.NotNil(t, result)
				path := "input.0.content.1.text"
				if protocol == APIProtocolChatCompletions {
					path = "messages.0.content"
				}
				require.Contains(t, gjson.GetBytes(upstream.lastBody, path).String(), "2. 学习作者鲜明的立场和严密的论证")
				require.NotContains(t, string(upstream.lastBody), "input_file")
				require.NotContains(t, string(upstream.lastBody), "file_data")
				require.Len(t, upstream.requests, 1)
			})
		}
	}
}
