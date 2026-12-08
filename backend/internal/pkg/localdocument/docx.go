package localdocument

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const wordNamespace = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
const strictWordNamespace = "http://purl.oclc.org/ooxml/wordprocessingml/main"
const maxDOCXMetadataBytes = 2 << 20
const maxDOCXDefinitions = 4096
const maxDOCXParagraphs = 100000

type xmlValue struct {
	Val string `xml:"val,attr"`
}
type numProperties struct {
	Level xmlValue `xml:"ilvl"`
	ID    xmlValue `xml:"numId"`
}
type paragraphProperties struct {
	Style  xmlValue       `xml:"pStyle"`
	Number *numProperties `xml:"numPr"`
}
type numberingLevel struct {
	Index  int      `xml:"ilvl,attr"`
	Start  xmlValue `xml:"start"`
	Format xmlValue `xml:"numFmt"`
	Text   xmlValue `xml:"lvlText"`
}
type numberingDefinition struct {
	AbstractID xmlValue `xml:"abstractNumId"`
	ID         string   `xml:"numId,attr"`
	Overrides  []struct {
		Index int             `xml:"ilvl,attr"`
		Start xmlValue        `xml:"startOverride"`
		Level *numberingLevel `xml:"lvl"`
	} `xml:"lvlOverride"`
}
type docxNumbering struct {
	Abstracts []struct {
		ID     string           `xml:"abstractNumId,attr"`
		Levels []numberingLevel `xml:"lvl"`
	} `xml:"abstractNum"`
	Numbers []numberingDefinition `xml:"num"`
}
type docxStyle struct {
	ID         string              `xml:"styleId,attr"`
	BasedOn    xmlValue            `xml:"basedOn"`
	Properties paragraphProperties `xml:"pPr"`
}
type docxRenderer struct {
	ctx        context.Context
	levels     map[string]map[int]numberingLevel
	styles     map[string]docxStyle
	counts     map[string]map[int]int
	text       strings.Builder
	usedText   int
	paragraphs int
	tableDepth int
}

// ZIP 解压和 XML 解码过程也响应取消，不能只在最外层段落之间检查超时。
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func docxDecodeError(ctx context.Context, message string) error {
	if ctx != nil && ctx.Err() != nil {
		return parseContextError()
	}
	return invalid("document_parse_failed", message)
}

func (r *docxRenderer) canceled() bool { return r.ctx != nil && r.ctx.Err() != nil }

func wordName(n xml.Name, local string) bool {
	return n.Local == local && (n.Space == wordNamespace || n.Space == strictWordNamespace)
}

func extractDOCX(ctx context.Context, data []byte) (string, error) {
	if ctx.Err() != nil {
		return "", parseContextError()
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", invalid("document_parse_failed", "DOCX 压缩结构损坏或文件已加密")
	}
	if len(z.File) > 2048 {
		return "", tooLarge("DOCX 内部文件数量过多")
	}
	files := make(map[string]*zip.File)
	var unpacked uint64
	for _, f := range z.File {
		unpacked += f.UncompressedSize64
		if unpacked > 64<<20 || f.UncompressedSize64 > 32<<20 {
			return "", tooLarge("DOCX 解压后体积过大，请拆分文件")
		}
		if _, exists := files[f.Name]; exists {
			return "", invalid("document_parse_failed", "DOCX 存在重复的内部文件")
		}
		files[f.Name] = f
	}
	if files["word/document.xml"] == nil || files["[Content_Types].xml"] == nil {
		return "", invalid("invalid_document_format", "文件不是标准的 Word DOCX 文档")
	}
	renderer := &docxRenderer{ctx: ctx, levels: make(map[string]map[int]numberingLevel), styles: make(map[string]docxStyle), counts: make(map[string]map[int]int)}
	if f := files["word/numbering.xml"]; f != nil {
		raw, err := readDOCXXML(ctx, f, maxDOCXMetadataBytes)
		if err != nil {
			return "", err
		}
		var numbering docxNumbering
		if xml.NewDecoder(&contextReader{ctx: ctx, reader: bytes.NewReader(raw)}).Decode(&numbering) != nil {
			return "", docxDecodeError(ctx, "DOCX 列表编号结构损坏")
		}
		if len(numbering.Abstracts) > maxDOCXDefinitions || len(numbering.Numbers) > maxDOCXDefinitions {
			return "", tooLarge("DOCX 编号定义过多，请简化文档")
		}
		renderer.loadNumbering(numbering)
	}
	if f := files["word/styles.xml"]; f != nil {
		raw, err := readDOCXXML(ctx, f, maxDOCXMetadataBytes)
		if err != nil {
			return "", err
		}
		var styles struct {
			Items []docxStyle `xml:"style"`
		}
		if xml.NewDecoder(&contextReader{ctx: ctx, reader: bytes.NewReader(raw)}).Decode(&styles) != nil {
			return "", docxDecodeError(ctx, "DOCX 段落样式结构损坏")
		}
		if len(styles.Items) > maxDOCXDefinitions {
			return "", tooLarge("DOCX 样式定义过多，请简化文档")
		}
		for _, style := range styles.Items {
			renderer.styles[style.ID] = style
		}
	}
	raw, err := readDOCXXML(ctx, files["word/document.xml"], 32<<20)
	if err != nil {
		return "", err
	}
	d := xml.NewDecoder(&contextReader{ctx: ctx, reader: bytes.NewReader(raw)})
	rootSeen, bodySeen, inBody := false, false, false
	for {
		if ctx.Err() != nil {
			return "", parseContextError()
		}
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", docxDecodeError(ctx, "DOCX 正文结构损坏")
		}
		switch t := token.(type) {
		case xml.StartElement:
			if wordName(t.Name, "document") {
				rootSeen = true
			}
			if wordName(t.Name, "body") {
				bodySeen, inBody = true, true
				continue
			}
			if !inBody {
				continue
			}
			if wordName(t.Name, "p") {
				paragraph, err := renderer.paragraph(d, t)
				if err != nil {
					return "", err
				}
				renderer.text.WriteString(paragraph + "\n")
			} else if wordName(t.Name, "tr") {
				row, err := renderer.row(d, t)
				if err != nil {
					return "", err
				}
				renderer.text.WriteString(strings.Join(row, "\t") + "\n")
			} else if wordName(t.Name, "del") {
				if d.Skip() != nil {
					return "", docxDecodeError(ctx, "DOCX 修订结构损坏")
				}
			}
		case xml.EndElement:
			if wordName(t.Name, "body") {
				inBody = false
			}
		}
		if renderer.text.Len() > MaxTextBytes {
			return "", tooLarge("DOCX 正文超过 2 MiB，请拆分文档")
		}
	}
	if !rootSeen || !bodySeen {
		return "", invalid("document_parse_failed", "DOCX 缺少有效的正文结构")
	}
	return strings.TrimSpace(renderer.text.String()), nil
}

// 按实际解压字节再次检查上限，不仅依赖 ZIP 头里的大小声明；不解压到磁盘。
func readDOCXXML(ctx context.Context, f *zip.File, limit int64) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, parseContextError()
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, tooLarge("DOCX XML 或元数据体积过大，请简化文档")
	}
	r, err := f.Open()
	if err != nil {
		return nil, invalid("document_parse_failed", "DOCX 内部文件无法读取")
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(&contextReader{ctx: ctx, reader: r}, limit+1))
	if int64(len(data)) > limit {
		return nil, tooLarge("DOCX XML 正文体积过大")
	}
	if err != nil {
		return nil, docxDecodeError(ctx, "DOCX 内部文件校验失败")
	}
	return data, nil
}

func (r *docxRenderer) loadNumbering(def docxNumbering) {
	abstracts := make(map[string]map[int]numberingLevel)
	for _, abstract := range def.Abstracts {
		levels := make(map[int]numberingLevel)
		for _, level := range abstract.Levels {
			if level.Index >= 0 && level.Index < 9 {
				levels[level.Index] = level
			}
		}
		abstracts[abstract.ID] = levels
	}
	for _, number := range def.Numbers {
		levels := make(map[int]numberingLevel)
		for index, level := range abstracts[number.AbstractID.Val] {
			levels[index] = level
		}
		for _, override := range number.Overrides {
			if override.Index < 0 || override.Index >= 9 {
				continue
			}
			level := levels[override.Index]
			if override.Level != nil {
				level = *override.Level
			}
			if override.Start.Val != "" {
				level.Start = override.Start
			}
			levels[override.Index] = level
		}
		r.levels[number.ID] = levels
	}
}

func (r *docxRenderer) paragraph(d *xml.Decoder, start xml.StartElement) (string, error) {
	r.paragraphs++
	if r.paragraphs > maxDOCXParagraphs {
		return "", tooLarge("DOCX 段落数量过多，请拆分文档")
	}
	var text strings.Builder
	var props paragraphProperties
	for {
		if r.canceled() {
			return "", parseContextError()
		}
		token, err := d.Token()
		if err != nil {
			return "", docxDecodeError(r.ctx, "DOCX 段落结构损坏")
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch {
			case wordName(t.Name, "pPr"):
				if d.DecodeElement(&props, &t) != nil {
					return "", docxDecodeError(r.ctx, "DOCX 段落属性损坏")
				}
			case wordName(t.Name, "t"):
				var value string
				if d.DecodeElement(&value, &t) != nil {
					return "", docxDecodeError(r.ctx, "DOCX 文字结构损坏")
				}
				text.WriteString(value)
			case wordName(t.Name, "tab"):
				text.WriteByte('\t')
			case wordName(t.Name, "br"), wordName(t.Name, "cr"):
				text.WriteByte('\n')
			case wordName(t.Name, "del"), wordName(t.Name, "drawing"), wordName(t.Name, "pict"):
				if d.Skip() != nil {
					return "", docxDecodeError(r.ctx, "DOCX 对象结构损坏")
				}
			}
		case xml.EndElement:
			if t.Name == start.Name {
				value := strings.TrimSpace(text.String())
				// 空的自动编号项同样占据一个编号，不能让后面的“第 2 条”变成第 1 条。
				prefix := r.numberPrefix(props)
				if value != "" {
					value = prefix + value
				}
				r.usedText += len(value) + 1
				if r.usedText > MaxTextBytes {
					return "", tooLarge("DOCX 正文超过 2 MiB，请拆分文档")
				}
				return value, nil
			}
		}
		if text.Len() > MaxTextBytes-r.usedText {
			return "", tooLarge("DOCX 段落超过正文上限")
		}
	}
}

func (r *docxRenderer) row(d *xml.Decoder, start xml.StartElement) ([]string, error) {
	r.tableDepth++
	defer func() { r.tableDepth-- }()
	if r.tableDepth > 16 {
		return nil, tooLarge("DOCX 嵌套表格层级过深，请简化文档")
	}
	var cells []string
	var paragraphs []string
	rowBytes := 0
	for {
		if r.canceled() {
			return nil, parseContextError()
		}
		token, err := d.Token()
		if err != nil {
			return nil, docxDecodeError(r.ctx, "DOCX 表格结构损坏")
		}
		switch t := token.(type) {
		case xml.StartElement:
			if wordName(t.Name, "p") {
				p, err := r.paragraph(d, t)
				if err != nil {
					return nil, err
				}
				paragraphs = append(paragraphs, p)
				rowBytes += len(p) + 3
			} else if wordName(t.Name, "tr") {
				nested, err := r.row(d, t)
				if err != nil {
					return nil, err
				}
				value := strings.Join(nested, "\t")
				paragraphs = append(paragraphs, value)
				rowBytes += len(value) + 3
			} else if wordName(t.Name, "del") {
				if d.Skip() != nil {
					return nil, docxDecodeError(r.ctx, "DOCX 修订结构损坏")
				}
			}
		case xml.EndElement:
			if wordName(t.Name, "tc") {
				rowBytes++
				cells = append(cells, strings.Join(paragraphs, " / "))
				paragraphs = nil
			}
			if t.Name == start.Name {
				return cells, nil
			}
		}
		if rowBytes > MaxTextBytes {
			return nil, tooLarge("DOCX 表格正文超过 2 MiB，请拆分文档")
		}
	}
}

func (r *docxRenderer) numberPrefix(props paragraphProperties) string {
	// Word 的自动编号常定义在样式中；只读 w:t 会丢掉“第 2 条”等定位信息。
	styleID := props.Style.Val
	num := props.Number
	for visited := 0; visited < 16 && styleID != ""; visited++ {
		style, ok := r.styles[styleID]
		if !ok {
			break
		}
		if num == nil {
			num = style.Properties.Number
		} else if num.ID.Val == "" && style.Properties.Number != nil {
			copy := *num
			copy.ID = style.Properties.Number.ID
			num = &copy
		}
		styleID = style.BasedOn.Val
	}
	if num == nil || num.ID.Val == "" || num.ID.Val == "0" {
		return ""
	}
	index, _ := strconv.Atoi(num.Level.Val)
	if index < 0 || index >= 9 {
		return ""
	}
	levels := r.levels[num.ID.Val]
	level, ok := levels[index]
	if !ok {
		return "【列表项】 "
	}
	counts := r.counts[num.ID.Val]
	if counts == nil {
		counts = make(map[int]int)
		r.counts[num.ID.Val] = counts
	}
	if _, ok := counts[index]; !ok {
		counts[index] = listStart(level)
	} else {
		counts[index]++
	}
	for i := index + 1; i < 9; i++ {
		delete(counts, i)
	}
	label := level.Text.Val
	if label == "" {
		label = "%" + strconv.Itoa(index+1) + "."
	}
	if level.Format.Val == "bullet" {
		return "• "
	}
	for i := 0; i < 9; i++ {
		n, ok := counts[i]
		if !ok {
			n = listStart(levels[i])
		}
		label = strings.ReplaceAll(label, "%"+strconv.Itoa(i+1), listNumber(n, levels[i].Format.Val))
	}
	return label + " "
}

func listStart(level numberingLevel) int {
	n, err := strconv.Atoi(level.Start.Val)
	if err != nil || n < 0 || n > 1000000 {
		return 1
	}
	return n
}

func listNumber(n int, format string) string {
	if n > 0 && (format == "lowerLetter" || format == "upperLetter") {
		var chars []byte
		for n > 0 {
			n--
			chars = append([]byte{byte('a' + n%26)}, chars...)
			n /= 26
		}
		label := string(chars)
		if format == "upperLetter" {
			label = strings.ToUpper(label)
		}
		return label
	}
	if n > 0 && n < 4000 && (format == "lowerRoman" || format == "upperRoman") {
		values := []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1}
		labels := []string{"M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"}
		var result strings.Builder
		for i, value := range values {
			for n >= value {
				result.WriteString(labels[i])
				n -= value
			}
		}
		if format == "lowerRoman" {
			return strings.ToLower(result.String())
		}
		return result.String()
	}
	return fmt.Sprint(n)
}
