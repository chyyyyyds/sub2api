package localdocument

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func fixtureRequest(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return documentRequest(t, name, data)
}

func documentRequest(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	part := map[string]string{"type": "input_file", "filename": name, "file_data": "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(data)}
	encoded, err := json.Marshal(part)
	require.NoError(t, err)
	return []byte(`{"model":"deepseek-v4.1-flash","stream":true,"opaque_number":9007199254740993,"tools":[{"type":"function","name":"保留工具"}],"input":[{"role":"system","content":"保留系统提示"},{"role":"user","content":[{"type":"input_text","text":"请读取附件中的教学目标"},` + string(encoded) + `,{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`)
}

func requireTool(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		if os.Getenv("LOCAL_DOCUMENT_REQUIRE_TOOLS") == "1" {
			t.Fatalf("真实文档验收缺少 %s", name)
		}
		t.Skipf("本机未安装 %s，Docker 验收必须设置 LOCAL_DOCUMENT_REQUIRE_TOOLS=1", name)
	}
}

func TestRewriteDOCXPreservesPromptAndNumbering(t *testing.T) {
	body := fixtureRequest(t, "lesson.docx")
	got, changed, err := RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.True(t, changed)
	text := gjson.GetBytes(got, "input.1.content.1.text").String()
	require.Contains(t, text, "1. 理解作者的观点")
	require.Contains(t, text, "2. 学习作者鲜明的立场和严密的论证")
	require.Contains(t, text, "活动\t内容")
	require.Contains(t, text, "初读\t明观点")
	require.NotContains(t, string(got), "input_file")
	require.NotContains(t, string(got), "file_data")
	for _, path := range []string{"model", "stream", "opaque_number", "tools", "input.0", "input.1.content.0", "input.1.content.2"} {
		require.Equal(t, gjson.GetBytes(body, path).Raw, gjson.GetBytes(got, path).Raw, path)
	}
	// 已替换的正文可重复经过入口，不应再次解析或附加归因。
	again, changed, err := RewriteResponses(context.Background(), got)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, got, again)
}

func TestRewriteRealPDFPreservesPageTen(t *testing.T) {
	requireTool(t, "pdftotext")
	got, changed, err := RewriteResponses(context.Background(), fixtureRequest(t, "lesson.pdf"))
	require.NoError(t, err)
	require.True(t, changed)
	text := gjson.GetBytes(got, "input.1.content.1.text").String()
	require.Contains(t, text, "【PDF 第 10 页】\n初读文本，明观点")
	require.Equal(t, 10, strings.Count(text, "【PDF 第 "))
}

func TestRewriteRealLegacyDOC(t *testing.T) {
	requireTool(t, "antiword")
	got, _, err := RewriteResponses(context.Background(), fixtureRequest(t, "simple-list.doc"))
	require.NoError(t, err)
	text := gjson.GetBytes(got, "input.1.content.1.text").String()
	require.Contains(t, text, "1. First item in list")
	require.Contains(t, text, "2. Second item in list")
	require.Contains(t, text, "3. Third item in list")
	require.NotContains(t, string(got), "input_file")
}

func TestRewriteRejectsUnreadablePDF(t *testing.T) {
	requireTool(t, "pdftotext")
	for _, name := range []string{"blank.pdf", "encrypted.pdf"} {
		t.Run(name, func(t *testing.T) {
			got, changed, err := RewriteResponses(context.Background(), fixtureRequest(t, name))
			require.Error(t, err)
			require.Nil(t, got)
			require.False(t, changed)
		})
	}
}

func TestRewriteDocumentValidation(t *testing.T) {
	for _, tc := range []struct{ name, part, role, code string }{
		{"conflicting_sources", `{"type":"input_file","filename":"a.pdf","file_data":"aGVsbG8=","file_id":"file-api-1"}`, "user", "ambiguous_document_source"},
		{"missing_data", `{"type":"input_file","filename":"a.pdf"}`, "user", "invalid_document_file"},
		{"bad_base64", `{"type":"input_file","filename":"a.pdf","file_data":"@@@"}`, "user", "invalid_document_encoding"},
		{"wrong_format", `{"type":"input_file","filename":"a.pdf","file_data":"aGVsbG8="}`, "user", "invalid_document_format"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"input":[{"role":"` + tc.role + `","content":[` + tc.part + `]}]}`)
			got, changed, err := RewriteResponses(context.Background(), body)
			var e *Error
			require.ErrorAs(t, err, &e)
			require.Equal(t, tc.code, e.Code)
			require.False(t, changed)
			require.Nil(t, got)
		})
	}
}

func TestRewriteLimitsAndCancellation(t *testing.T) {
	body := fixtureRequest(t, "lesson.docx")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := RewriteResponses(ctx, body)
	require.Error(t, err)

	slots <- struct{}{}
	slots <- struct{}{}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	_, _, err = RewriteResponses(ctx, body)
	cancel()
	<-slots
	<-slots
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, "document_parser_busy", e.Code)
	require.Equal(t, 429, e.Status)

	_, err = decodeFile(strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxFileBytes)+1))
	require.ErrorAs(t, err, &e)
	require.Equal(t, 413, e.Status)

	var req map[string]any
	require.NoError(t, json.Unmarshal(body, &req))
	input := req["input"].([]any)
	content := input[1].(map[string]any)["content"].([]any)
	parts := make([]any, MaxFiles+1)
	for i := range parts {
		parts[i] = content[1]
	}
	input[1].(map[string]any)["content"] = parts
	body, err = json.Marshal(req)
	require.NoError(t, err)
	_, _, err = RewriteResponses(context.Background(), body)
	require.ErrorAs(t, err, &e)
	require.Equal(t, 413, e.Status)
}

func TestDOCXRejectsBrokenAndOversizedZIP(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("word/document.xml")
	require.NoError(t, err)
	_, err = f.Write([]byte(`<w:document xmlns:w="` + wordNamespace + `"><w:body><w:p>`))
	require.NoError(t, err)
	f, err = z.Create("[Content_Types].xml")
	require.NoError(t, err)
	_, err = f.Write([]byte("<Types/>"))
	require.NoError(t, err)
	require.NoError(t, z.Close())
	_, err = extractDOCX(context.Background(), b.Bytes())
	require.Error(t, err)

	b.Reset()
	z = zip.NewWriter(&b)
	f, err = z.Create("word/document.xml")
	require.NoError(t, err)
	_, err = ioCopyRepeated(f, 33<<20)
	require.NoError(t, err)
	require.NoError(t, z.Close())
	_, err = extractDOCX(context.Background(), b.Bytes())
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 413, e.Status)
}

func ioCopyRepeated(w interface{ Write([]byte) (int, error) }, n int) (int, error) {
	chunk := bytes.Repeat([]byte("a"), 1024)
	for total := 0; total < n; total += len(chunk) {
		if _, err := w.Write(chunk); err != nil {
			return total, err
		}
	}
	return n, nil
}

func TestMissingParserDoesNotForwardRawFile(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, _, err := RewriteResponses(context.Background(), fixtureRequest(t, "lesson.pdf"))
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 503, e.Status)
	require.Equal(t, "document_parser_unavailable", e.Code)
}

func TestPlainRequestsUnchanged(t *testing.T) {
	body := []byte(`{"model":"deepseek-flash", "input":"你好"}`)
	got, changed, err := RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, body, got)
	body = []byte(`{"input":[{"type":"input_file"}]}`)
	got, changed, err = RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, body, got)
}

func TestMultipleDocumentsAreAtomicAndKeepOrder(t *testing.T) {
	body := fixtureRequest(t, "lesson.docx")
	var request map[string]any
	require.NoError(t, json.Unmarshal(body, &request))
	message := request["input"].([]any)[1].(map[string]any)
	parts := message["content"].([]any)
	second := map[string]any{"type": "input_file", "filename": "第二份.docx", "file_data": parts[1].(map[string]any)["file_data"]}
	message["content"] = append(parts, second)
	body, err := json.Marshal(request)
	require.NoError(t, err)
	got, changed, err := RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, gjson.GetBytes(got, "input.1.content.1.text").String(), "lesson.docx")
	require.Contains(t, gjson.GetBytes(got, "input.1.content.3.text").String(), "第二份.docx")
	// 任一文件失败时整次请求终止，不把部分正文与未解析附件一起交给模型。
	second["file_data"] = "@@@"
	body, err = json.Marshal(request)
	require.NoError(t, err)
	got, changed, err = RewriteResponses(context.Background(), body)
	require.Error(t, err)
	require.False(t, changed)
	require.Nil(t, got)
}

func TestLongChineseFilenameKeepsExtension(t *testing.T) {
	name := safeFilename("C:\\临时目录\\" + strings.Repeat("教学设计", 30) + ".docx")
	require.Equal(t, ".docx", filepath.Ext(name))
	require.NotContains(t, name, "临时目录")
	require.Less(t, len(name), 240)
}
