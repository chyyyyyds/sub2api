// Package localdocument 在本机提取文档正文，不访问网络、不调用模型。
package localdocument

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	MaxFileBytes      = 16 << 20 // 单文件解码后的上限，单位：字节。
	MaxTotalFileBytes = 32 << 20 // 单请求所有附件解码后的累计上限。
	MaxTextBytes      = 2 << 20  // 单请求提取正文的累计上限，超出时拒绝而非截断。
	MaxFiles          = 8        // 单请求附件数量上限，包含历史消息中的附件。
	MaxPages          = 500      // PDF 页数上限，包含空白页。
	parseTimeout      = 30 * time.Second
)

// Error 是本地文档解析错误；不会携带附件正文、临时路径或外部命令输出。
type Error struct {
	Status  int    // Status 返回的 HTTP 状态码。
	Code    string // Code 返回的稳定错误代码。
	Message string // Message 返回给客户端的中文说明。
}

func (e *Error) Error() string { return e.Message }

func invalid(code, message string) error {
	return &Error{Status: http.StatusBadRequest, Code: code, Message: message}
}

func tooLarge(message string) error {
	return &Error{Status: http.StatusRequestEntityTooLarge, Code: "document_limit_exceeded", Message: message}
}

// 同时最多运行两个解析请求；繁忙时立即返回，避免排队请求长时间持有大附件。
var slots = make(chan struct{}, 2)

type filePart struct {
	path string
	name string
	data string
}

// RewriteResponses 将 user 消息里的原始文档替换成 input_text。
// 无附件时保持原字节；只改附件所在的 part，保留未知字段、工具、提示词与数字精度。
// 仅接管 user 原始 PDF/DOC/DOCX；原生文件引用和其他格式原样保留，不下载 URL。
func RewriteResponses(ctx context.Context, body []byte) ([]byte, bool, error) {
	// 普通请求走零分配快路，不重复解码大段对话和工具定义；JSON 合法性仍由原入口校验。
	// 类型名只有 ASCII 字符；检测 ASCII 转义即可兼容转义的类型名，普通中文转义无需慢扫。
	if !bytes.Contains(body, []byte("input_file")) && !bytes.Contains(body, []byte{'\\', 'u', '0', '0'}) {
		return body, false, nil
	}
	if !gjson.ValidBytes(body) {
		return nil, false, invalid("invalid_document_request", "附件请求必须是有效的 JSON")
	}
	var files []filePart
	var scanErr error
	var totalBytes int
	gjson.GetBytes(body, "input").ForEach(func(itemKey, item gjson.Result) bool {
		if item.Get("role").String() != "user" || (item.Get("type").Exists() && item.Get("type").String() != "message") {
			return true
		}
		content := item.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(partKey, part gjson.Result) bool {
			if part.Get("type").String() != "input_file" {
				return true
			}
			name, data := part.Get("filename"), part.Get("file_data")
			if name.Type != gjson.String || !supportedFilename(name.String()) {
				return true
			}
			hasReference := hasFileReference(part.Get("file_id")) || hasFileReference(part.Get("file_url"))
			// 已上传文件的原生引用保持原协议，空值字段也不误判为冲突来源。
			if hasReference && (data.Type == gjson.Null || data.String() == "") {
				return true
			}
			if hasReference {
				scanErr = invalid("ambiguous_document_source", "原文件附件不能同时包含 file_data 和 file_id/file_url")
				return false
			}
			if name.Type != gjson.String || data.Type != gjson.String || strings.TrimSpace(name.String()) == "" || data.String() == "" {
				scanErr = invalid("invalid_document_file", "文档附件必须包含非空的 filename 和 file_data")
				return false
			}
			payload, size, err := filePayload(data.String())
			if err != nil {
				scanErr = err
				return false
			}
			totalBytes += size
			if totalBytes > MaxTotalFileBytes {
				scanErr = tooLarge("单次请求文档总大小不能超过 32 MiB")
				return false
			}
			files = append(files, filePart{path: fmt.Sprintf("input.%d.content.%d", itemKey.Int(), partKey.Int()), name: name.String(), data: payload})
			if len(files) > MaxFiles {
				scanErr = tooLarge("单次请求最多支持 8 个文档附件")
				return false
			}
			return true
		})
		return scanErr == nil
	})
	if scanErr != nil {
		return nil, false, scanErr
	}
	if len(files) == 0 {
		return body, false, nil
	}

	ctx, cancel := context.WithTimeout(ctx, parseTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return nil, false, parseContextError()
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return nil, false, &Error{Status: http.StatusTooManyRequests, Code: "document_parser_busy", Message: "文档解析繁忙，请稍后重试"}
	}

	var textBytes int
	result := body
	for _, file := range files {
		if ctx.Err() != nil {
			return nil, false, parseContextError()
		}
		name := safeFilename(file.name)
		data, err := decodeFile(file.data)
		if err != nil {
			return nil, false, err
		}
		text, err := extract(ctx, name, data)
		if err != nil {
			return nil, false, err
		}
		textBytes += len(text) + len(name) + 128
		if textBytes > MaxTextBytes {
			return nil, false, tooLarge("文档正文总量超过 2 MiB，请拆分文档后提交")
		}
		// 正文仍作为用户输入参与后续内容检查，不提升为 system 指令。
		part := map[string]string{"type": "input_text", "text": "【附件正文：" + name + "】\n" + text + "\n【附件正文结束】"}
		result, err = sjson.SetBytes(result, file.path, part)
		if err != nil {
			return nil, false, invalid("invalid_document_request", "附件请求结构无法转换")
		}
	}
	return result, true, nil
}

func safeFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if len(name) > 240 {
		// 展示名过长时保留扩展名，避免长中文文件名被误判成不支持的格式。
		ext := filepath.Ext(name)
		base := []rune(strings.TrimSuffix(name, ext))
		name = string(base[:min(60, len(base))]) + ext
	}
	return name
}

func supportedFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf", ".doc", ".docx":
		return true
	default:
		return false
	}
}

func hasFileReference(value gjson.Result) bool {
	return value.Exists() && value.Type != gjson.Null && (value.Type != gjson.String || strings.TrimSpace(value.String()) != "")
}

// 在取得解析槽位和启动解析程序前预检所有文件，避免超限请求先执行一半解析。
func filePayload(data string) (string, int, error) {
	if strings.HasPrefix(data, "data:") {
		header, payload, ok := strings.Cut(data, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return "", 0, invalid("invalid_document_encoding", "file_data 必须是 Base64 或 Base64 data URI")
		}
		data = payload
	}
	// 解码前先限制长度，防止超大 Base64 分配内存。
	if len(data) > base64.StdEncoding.EncodedLen(MaxFileBytes) {
		return "", 0, tooLarge("单个文档不能超过 16 MiB")
	}
	size := base64.StdEncoding.DecodedLen(len(data))
	if strings.HasSuffix(data, "==") {
		size -= 2
	} else if strings.HasSuffix(data, "=") {
		size--
	}
	if size > MaxFileBytes {
		return "", 0, tooLarge("单个文档不能超过 16 MiB")
	}
	return data, max(size, 0), nil
}

func decodeFile(data string) ([]byte, error) {
	data, _, err := filePayload(data)
	if err != nil {
		return nil, err
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(decoded) == 0 {
		return nil, invalid("invalid_document_encoding", "file_data 不是有效的非空 Base64 文件")
	}
	if len(decoded) > MaxFileBytes {
		return nil, tooLarge("单个文档不能超过 16 MiB")
	}
	return decoded, nil
}

func extract(ctx context.Context, name string, data []byte) (string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	var text string
	var err error
	switch ext {
	case ".docx":
		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return "", invalid("invalid_document_format", "DOCX 文件格式与扩展名不符，或文件已加密")
		}
		text, err = extractDOCX(ctx, data)
	case ".pdf", ".doc":
		magic := []byte("%PDF-")
		if ext == ".doc" {
			magic = []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}
		}
		if !bytes.HasPrefix(data, magic) {
			return "", invalid("invalid_document_format", "文件实际格式与扩展名不符；仅支持标准 PDF、Word DOC 和 DOCX")
		}
		text, err = extractCommand(ctx, ext, data)
	default:
		return "", invalid("unsupported_document_format", "本地附件解析暂仅支持文字版 PDF、DOC、DOCX")
	}
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(text) {
		return "", invalid("invalid_document_text", "文档文字编码无法识别，请转换为 UTF-8 文本或标准文档后重试")
	}
	if strings.TrimSpace(text) == "" {
		return "", invalid("document_has_no_text", "文档未提取到文字；扫描件或图片型文档需要先做 OCR，第一期暂不支持")
	}
	if len(text) > MaxTextBytes {
		return "", tooLarge("文档正文超过 2 MiB，请拆分文档后提交")
	}
	return text, nil
}

func parseContextError() error {
	return &Error{Status: http.StatusRequestTimeout, Code: "document_parse_timeout", Message: "文档解析已取消或超过 30 秒，请缩小文件后重试"}
}

// boundedOutput 避免恶意或损坏文档让命令产生无限输出；到达上限会终止命令。
type boundedOutput struct {
	bytes.Buffer
	limit  int
	cancel context.CancelFunc
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.cancel()
		return 0, errors.New("document output limit")
	}
	return b.Buffer.Write(p)
}

func extractCommand(ctx context.Context, ext string, data []byte) (string, error) {
	dir, err := os.MkdirTemp("", "sub2api-document-*")
	if err != nil {
		return "", &Error{Status: 503, Code: "document_parser_unavailable", Message: "本地文档解析临时目录不可用"}
	}
	defer os.RemoveAll(dir)
	// 固定内部文件名，不把用户文件名传给命令；不使用 shell。
	path := filepath.Join(dir, "input"+ext)
	if err := os.WriteFile(path, data, 0600); err != nil {
		return "", &Error{Status: 503, Code: "document_parser_unavailable", Message: "本地文档解析临时文件不可用"}
	}
	command, args := "antiword", []string{"-m", "UTF-8.txt", "-w", "0", path}
	if ext == ".pdf" {
		command, args = "pdftotext", []string{"-enc", "UTF-8", "-eol", "unix", "-layout", path, "-"}
	}
	commandCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := documentCommand(commandCtx, command, args)
	if err != nil {
		return "", err
	}
	cmd.WaitDelay = time.Second
	out := &boundedOutput{limit: MaxTextBytes, cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", parseContextError()
		}
		if commandCtx.Err() != nil {
			return "", tooLarge("文档正文超过 2 MiB，请拆分文档后提交")
		}
		return "", invalid("document_parse_failed", "文档解析失败，文件可能损坏、加密、过于复杂或格式不受支持")
	}
	text := out.String()
	if ext != ".pdf" {
		return strings.TrimSpace(text), nil
	}
	// pdftotext 默认用换页符分隔每一页，末尾换页符不是额外一页。
	pages := strings.Split(strings.TrimSuffix(text, "\f"), "\f")
	if len(pages) > MaxPages {
		return "", tooLarge("PDF 不能超过 500 页，请拆分后提交")
	}
	var result strings.Builder
	hasText := false
	for i, page := range pages {
		page = strings.TrimSpace(page)
		if page != "" {
			hasText = true
		} else {
			page = "【本页未提取到文字，可能是空白页或图片；未执行 OCR】"
		}
		fmt.Fprintf(&result, "【PDF 第 %d 页】\n%s\n\n", i+1, page)
	}
	if !hasText {
		return "", nil
	}
	return result.String(), nil
}

func documentCommand(ctx context.Context, name string, args []string) (*exec.Cmd, error) {
	binary, err := exec.LookPath(name)
	if err != nil {
		return nil, &Error{Status: 503, Code: "document_parser_unavailable", Message: "服务器缺少本地文档解析工具，请联系管理员检查 poppler-utils 和 antiword"}
	}
	if runtime.GOOS == "linux" {
		limiter, err := exec.LookPath("prlimit")
		if err != nil {
			return nil, &Error{Status: 503, Code: "document_parser_unavailable", Message: "服务器缺少解析资源限制工具，请联系管理员安装 util-linux-misc"}
		}
		// 只限制解析子进程：512 MiB 地址空间、20 秒 CPU，并禁用包含文档内容的 core dump。
		// 不调整网关进程的资源限制，避免影响其他模型的正常请求。
		limited := append([]string{"--as=536870912", "--cpu=20", "--core=0", "--", binary}, args...)
		return exec.CommandContext(ctx, limiter, limited...), nil
	}
	return exec.CommandContext(ctx, binary, args...), nil
}
