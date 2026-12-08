package localdocument

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDocumentCompatibilityPreservesNativeParts(t *testing.T) {
	for _, part := range []string{
		`{"type":"input_file","file_id":"file-api-1"}`,
		`{"type":"input_file","filename":"已上传.pdf","file_id":"file-api-1"}`,
		`{"type":"input_file","file_url":"https://example.invalid/file.pdf"}`,
		`{"type":"input_file","filename":"数据.txt","file_data":"aGVsbG8="}`,
		`{"type":"input_file","filename":"数据.csv","file_data":"aGVsbG8="}`,
		`{"type":"input_file","filename":"文件.exe","file_data":"aGVsbG8="}`,
	} {
		body := []byte(`{"input":[{"role":"user","content":[` + part + `]}]}`)
		got, changed, err := RewriteResponses(context.Background(), body)
		require.NoError(t, err, part)
		require.False(t, changed)
		require.Equal(t, body, got)
	}
}

func TestDocumentCompatibilityBusyFailsWithoutQueue(t *testing.T) {
	slots <- struct{}{}
	slots <- struct{}{}
	defer func() { <-slots; <-slots }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err := RewriteResponses(ctx, fixtureRequest(t, "lesson.docx"))
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 429, e.Status)
	require.Equal(t, "document_parser_busy", e.Code)
	// 解析槽位被占满时，普通文本、图片、工具输出及原生文件引用都不能跟着排队。
	for _, body := range [][]byte{
		[]byte(`{"input":"正常聊天"}`),
		[]byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`),
		[]byte(`{"input":[{"type":"function_call_output","call_id":"call_1","output":"执行结果"}]}`),
		[]byte(`{"input":[{"role":"user","content":[{"type":"input_file","file_id":"file-api-1"}]}]}`),
	} {
		got, changed, err := RewriteResponses(ctx, body)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, body, got)
	}
}

func TestDocumentCompatibilityTableChecksCumulativeText(t *testing.T) {
	paragraph := `<w:p><w:r><w:t>` + strings.Repeat("a", 96<<10) + `</w:t></w:r></w:p>`
	d := xml.NewDecoder(strings.NewReader(`<w:tr xmlns:w="` + wordNamespace + `"><w:tc>` + strings.Repeat(paragraph, 32) + `</w:tc></w:tr>`))
	token, err := d.Token()
	require.NoError(t, err)
	r := &docxRenderer{}
	_, err = r.row(d, token.(xml.StartElement))
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 413, e.Status)
	require.Less(t, d.InputOffset(), int64(MaxTextBytes+(256<<10)), "应及时停止读取超限表格")
}

func minimalDOCX(t *testing.T, document, numbering string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, contents := range map[string]string{
		"[Content_Types].xml": "<Types/>",
		"word/document.xml":   `<w:document xmlns:w="` + wordNamespace + `"><w:body>` + document + `</w:body></w:document>`,
		"word/numbering.xml":  `<w:numbering xmlns:w="` + wordNamespace + `">` + numbering + `</w:numbering>`,
	} {
		f, err := z.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(contents))
		require.NoError(t, err)
	}
	require.NoError(t, z.Close())
	return b.Bytes()
}

func TestDocumentCompatibilityCountsEmptyListItems(t *testing.T) {
	properties := `<w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr>`
	data := minimalDOCX(t, `<w:p>`+properties+`</w:p><w:p>`+properties+`<w:r><w:t>第二条教学目标</w:t></w:r></w:p>`,
		`<w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl></w:abstractNum><w:num w:numId="1"><w:abstractNumId w:val="1"/></w:num>`)
	got, _, err := RewriteResponses(context.Background(), documentRequest(t, "目标.docx", data))
	require.NoError(t, err)
	require.Contains(t, gjson.GetBytes(got, "input.1.content.1.text").String(), "2. 第二条教学目标")
}

func TestDocumentCompatibilityNullReferencesAndMixedParts(t *testing.T) {
	body := fixtureRequest(t, "lesson.docx")
	var request map[string]any
	require.NoError(t, json.Unmarshal(body, &request))
	message := request["input"].([]any)[1].(map[string]any)
	parts := message["content"].([]any)
	parts[1].(map[string]any)["file_id"] = nil
	parts[1].(map[string]any)["file_url"] = nil
	native := map[string]any{"type": "input_file", "filename": "原生引用.pdf", "file_id": "file-api-keep", "file_data": nil, "opaque": "原样保留"}
	message["content"] = append(parts, native)
	body, err := json.Marshal(request)
	require.NoError(t, err)
	got, changed, err := RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, gjson.GetBytes(got, "input.1.content.1.text").String(), "教学目标")
	require.Equal(t, gjson.GetBytes(body, "input.1.content.3").Raw, gjson.GetBytes(got, "input.1.content.3").Raw)
}

func TestDocumentCompatibilityCanceledParagraph(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := xml.NewDecoder(strings.NewReader(`<w:p xmlns:w="` + wordNamespace + `"><w:r><w:t>正文</w:t></w:r></w:p>`))
	start, err := d.Token()
	require.NoError(t, err)
	cancel()
	r := &docxRenderer{ctx: ctx}
	_, err = r.paragraph(d, start.(xml.StartElement))
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 408, e.Status)
}

func TestDocumentCompatibilityMetadataAndNestedTables(t *testing.T) {
	data := minimalDOCX(t, `<w:p><w:r><w:t>正文</w:t></w:r></w:p>`, strings.Repeat(" ", maxDOCXMetadataBytes+1))
	_, err := extractDOCX(context.Background(), data)
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 413, e.Status)
	p := func(s string) string { return `<w:p><w:r><w:t>` + s + `</w:t></w:r></w:p>` }
	data = minimalDOCX(t, `<w:tbl><w:tr><w:tc>`+p("外层前文")+`<w:tbl><w:tr><w:tc>`+p("内层文字")+`</w:tc></w:tr></w:tbl>`+p("外层后文")+`</w:tc><w:tc>`+p("第二单元格")+`</w:tc></w:tr></w:tbl>`+p("文档末段"), "")
	text, err := extractDOCX(context.Background(), data)
	require.NoError(t, err)
	require.Contains(t, text, "外层前文 / 内层文字 / 外层后文\t第二单元格")
	require.Contains(t, text, "文档末段")
}

func TestDocumentCompatibilityChildLimitsDoNotChangeParent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("生产 Linux 子进程资源限制")
	}
	requireTool(t, "prlimit")
	before, err := os.ReadFile("/proc/self/limits")
	require.NoError(t, err)
	cmd, err := documentCommand(context.Background(), "cat", []string{"/proc/self/limits"})
	require.NoError(t, err)
	output, err := cmd.Output()
	require.NoError(t, err)
	require.Regexp(t, `Max address space\s+536870912\s+536870912`, string(output))
	require.Regexp(t, `Max cpu time\s+20\s+20`, string(output))
	require.Regexp(t, `Max core file size\s+0\s+0`, string(output))
	after, err := os.ReadFile("/proc/self/limits")
	require.NoError(t, err)
	require.Equal(t, before, after, "资源限制只能作用于解析子进程")
}

func TestDocumentCompatibilityCleansTemporaryFiles(t *testing.T) {
	requireTool(t, "pdftotext")
	if runtime.GOOS == "linux" {
		requireTool(t, "prlimit")
	}
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	for _, name := range []string{"lesson.pdf", "encrypted.pdf"} {
		_, _, _ = RewriteResponses(context.Background(), fixtureRequest(t, name))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestDocumentCompatibilityConcurrentRequestsStayIsolated(t *testing.T) {
	data, err := os.ReadFile("testdata/lesson.docx")
	require.NoError(t, err)
	requests := make([][]byte, 32)
	for i := range requests {
		requests[i] = documentRequest(t, fmt.Sprintf("客户%d.docx", i), data)
	}
	var wg sync.WaitGroup
	var successes atomic.Int32
	for i, body := range requests {
		wg.Add(1)
		go func(i int, body []byte) {
			defer wg.Done()
			got, changed, err := RewriteResponses(context.Background(), body)
			if err != nil {
				var e *Error
				if assert.ErrorAs(t, err, &e) {
					assert.Equal(t, 429, e.Status)
				}
				return
			}
			successes.Add(1)
			assert.True(t, changed)
			assert.Contains(t, gjson.GetBytes(got, "input.1.content.1.text").String(), fmt.Sprintf("【附件正文：客户%d.docx】", i))
		}(i, body)
	}
	wg.Wait()
	require.Positive(t, successes.Load())
}

func TestDocumentCompatibilityPlainTextAvoidsCopyingLargeBody(t *testing.T) {
	text := strings.Repeat("普通对话正文", 1<<17)
	for _, body := range [][]byte{
		[]byte(`{"model":"deepseek-flash","input":"` + text + `"}`),
		[]byte(`{"model":"deepseek-flash","input":` + strconv.QuoteToASCII(text) + `}`),
	} {
		var got []byte
		var changed bool
		var err error
		allocations := testing.AllocsPerRun(10, func() { got, changed, err = RewriteResponses(context.Background(), body) })
		require.NoError(t, err)
		require.False(t, changed)
		require.Zero(t, allocations, "无附件普通请求不应复制或解码大段正文")
		require.Same(t, &body[0], &got[0])
	}
}

func TestDocumentCompatibilityEscapedFileTypeIsParsed(t *testing.T) {
	body := fixtureRequest(t, "lesson.docx")
	escaped := string([]byte{'\\', 'u', '0', '0', '6', '9'}) + "nput_file"
	body = bytes.Replace(body, []byte("input_file"), []byte(escaped), 1)
	got, changed, err := RewriteResponses(context.Background(), body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, gjson.GetBytes(got, "input.1.content.1.text").String(), "教学目标")
}
