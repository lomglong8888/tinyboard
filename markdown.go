package main

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"html/template"
	"strings"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
)

const (
	highlightLightStyle = "github"
	highlightDarkStyle  = "github-dark"
)

// markdownRenderer 把留言正文渲染为安全的 HTML，代码块使用 Chroma 高亮（class 模式），
// 数学公式先抽离为占位符，渲染后再替换为带 data-tex 的占位元素，由前端 KaTeX 排版。
type markdownRenderer struct {
	md goldmark.Markdown
}

func newMarkdownRenderer() *markdownRenderer {
	md := goldmark.New(
		goldmark.WithExtensions(
			extension.GFM,
			highlighting.NewHighlighting(
				highlighting.WithStyle(highlightLightStyle),
				highlighting.WithFormatOptions(chromahtml.WithClasses(true)),
			),
		),
	)
	return &markdownRenderer{md: md}
}

// Render 将 Markdown 源文本渲染为可直接写入页面的 HTML。
// goldmark 默认不输出原始 HTML 并过滤危险链接，数学占位符由本函数自行转义后替换。
func (r *markdownRenderer) Render(src string) template.HTML {
	processed, segments := extractMath(preserveIndentation(src))
	var buf bytes.Buffer
	if err := r.md.Convert([]byte(processed), &buf); err != nil {
		return template.HTML("<p>" + stdhtml.EscapeString(src) + "</p>")
	}
	out := buf.String()
	for _, seg := range segments {
		attrs := ` data-tex="` + stdhtml.EscapeString(seg.tex) + `"`
		fallback := stdhtml.EscapeString(seg.tex)
		if seg.display {
			block := "<p>" + seg.placeholder + "</p>"
			if strings.Contains(out, block) {
				repl := `<div class="math-display"` + attrs + `>` + fallback + `</div>`
				out = strings.Replace(out, block, repl, 1)
				continue
			}
			repl := `<span class="math-display"` + attrs + `>` + fallback + `</span>`
			out = strings.Replace(out, seg.placeholder, repl, 1)
			continue
		}
		repl := `<span class="math-inline"` + attrs + `>` + fallback + `</span>`
		out = strings.Replace(out, seg.placeholder, repl, 1)
	}
	return template.HTML(out)
}

// buildHighlightCSS 生成亮色与暗色两套 Chroma 样式表；
// 暗色规则包裹在 prefers-color-scheme: dark 媒体查询中，选择器与亮色一致以便覆盖。
func buildHighlightCSS() ([]byte, error) {
	formatter := chromahtml.New(chromahtml.WithClasses(true))
	light := styles.Get(highlightLightStyle)
	if light == nil {
		light = styles.Fallback
	}
	dark := styles.Get(highlightDarkStyle)
	if dark == nil {
		dark = styles.Fallback
	}
	var out bytes.Buffer
	if err := formatter.WriteCSS(&out, light); err != nil {
		return nil, err
	}
	var darkCSS bytes.Buffer
	if err := formatter.WriteCSS(&darkCSS, dark); err != nil {
		return nil, err
	}
	out.WriteString("@media (prefers-color-scheme: dark) {\n")
	out.Write(darkCSS.Bytes())
	out.WriteString("}\n")
	return out.Bytes(), nil
}

// preserveIndentation 把普通文本行的行首缩进替换为不换行空格。
// Markdown 解析器会裁掉段落行首空白、浏览器会折叠连续空格，
// 替换后配合 CSS white-space: pre-wrap 可以保留纯文本 ASCII 图示与表格对齐；
// 围栏代码块内保持原样，Markdown 块级语法行（标题、列表、引用、表格等）不做转换。
func preserveIndentation(src string) string {
	lines := strings.Split(src, "\n")
	inFence := false
	var fenceChar byte
	fenceLen := 0
	for idx, line := range lines {
		if inFence {
			if fenceEndLine(line, 0, fenceChar, fenceLen) {
				inFence = false
			}
			continue
		}
		if c, l, ok := fenceStartLine(line, 0); ok {
			inFence, fenceChar, fenceLen = true, c, l
			continue
		}
		i := 0
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i == 0 || i == len(line) {
			continue
		}
		rest := line[i:]
		if isMarkdownBlockStart(rest) {
			continue
		}
		var b strings.Builder
		b.Grow(len(line) + i*2)
		for j := 0; j < i; j++ {
			if line[j] == '\t' {
				b.WriteString("\u00a0\u00a0\u00a0\u00a0")
			} else {
				b.WriteString("\u00a0")
			}
		}
		b.WriteString(rest)
		lines[idx] = b.String()
	}
	return strings.Join(lines, "\n")
}

// isMarkdownBlockStart 判断去除前导空白后的行是否以 Markdown 块级语法开头。
func isMarkdownBlockStart(rest string) bool {
	if rest == "" {
		return false
	}
	switch rest[0] {
	case '>', '|', '[', '~', '`':
		return true
	case '#':
		i := 0
		for i < len(rest) && rest[i] == '#' {
			i++
		}
		return i <= 6 && (i == len(rest) || rest[i] == ' ' || rest[i] == '\t')
	case '-', '*', '+', '_':
		if len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t' {
			return true
		}
		return isThematicBreak(rest)
	}
	if rest[0] >= '0' && rest[0] <= '9' {
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i < len(rest) && (rest[i] == '.' || rest[i] == ')') {
			return i+1 == len(rest) || rest[i+1] == ' ' || rest[i+1] == '\t'
		}
	}
	return false
}

func isThematicBreak(rest string) bool {
	var marker byte
	count := 0
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if marker == 0 {
			marker = c
		} else if c != marker {
			return false
		}
		count++
	}
	return count >= 3
}

type mathSegment struct {
	placeholder string
	tex         string
	display     bool
}

const mathPlaceholderBase = "TINYBOARDMATHPLACEHOLDER"

// extractMath 把数学公式从 Markdown 中剥离为占位符，避免其中的下划线、星号等被 Markdown 解析。
// 支持 $$...$$、\[...\]、\(...\) 与 $...$；围栏代码块与行内代码中的内容保持原样。
func extractMath(src string) (string, []mathSegment) {
	prefix := mathPlaceholderBase
	for strings.Contains(src, prefix) {
		prefix += "X"
	}
	var b strings.Builder
	b.Grow(len(src))
	var segments []mathSegment

	add := func(tex string, display bool) {
		ph := fmt.Sprintf("%s%dE", prefix, len(segments))
		segments = append(segments, mathSegment{placeholder: ph, tex: tex, display: display})
		b.WriteString(ph)
	}

	n := len(src)
	inFence := false
	var fenceChar byte
	fenceLen := 0
	lineStart := true
	i := 0
	for i < n {
		if lineStart {
			lineStart = false
			fenceLine := false
			if !inFence {
				if c, l, ok := fenceStartLine(src, i); ok {
					inFence, fenceChar, fenceLen = true, c, l
					fenceLine = true
				}
			} else if fenceEndLine(src, i, fenceChar, fenceLen) {
				inFence = false
				fenceLine = true
			}
			if fenceLine {
				// 围栏边界行整体原样复制，避免结束行的反引号与后续代码围栏配对成行内代码。
				end := endOfLine(src, i)
				b.WriteString(src[i:end])
				i = end
				if i < n && src[i] == '\n' {
					b.WriteByte('\n')
					i++
				}
				lineStart = true
				continue
			}
		}

		c := src[i]
		if inFence {
			b.WriteByte(c)
			i++
			if c == '\n' {
				lineStart = true
			}
			continue
		}

		if c == '`' {
			run := 1
			for i+run < n && src[i+run] == '`' {
				run++
			}
			if closeIdx := findBacktickRun(src, i+run, run); closeIdx >= 0 {
				end := closeIdx + run
				b.WriteString(src[i:end])
				i = end
				continue
			}
			b.WriteString(src[i : i+run])
			i += run
			continue
		}

		if c == '\\' && i+1 < n {
			next := src[i+1]
			if next == '(' || next == '[' {
				closer := byte(')')
				if next == '[' {
					closer = ']'
				}
				if end := findEscapedCloser(src, i+2, closer); end > i+2 {
					tex := strings.TrimSpace(src[i+2 : end])
					if tex != "" {
						add(tex, next == '[')
						i = end + 2
						continue
					}
				}
			}
			b.WriteByte(c)
			if i+1 < n {
				b.WriteByte(next)
				i += 2
			} else {
				i++
			}
			continue
		}

		if c == '$' {
			if i+1 < n && src[i+1] == '$' {
				if end := findUnescapedDoubleDollar(src, i+2); end > i+2 {
					tex := strings.TrimSpace(src[i+2 : end])
					if tex != "" {
						add(tex, true)
						i = end + 2
						continue
					}
				}
			} else if i+1 < n && !isSpaceByte(src[i+1]) {
				if end := findInlineDollarEnd(src, i+1); end > i+1 {
					tex := src[i+1 : end]
					if strings.TrimSpace(tex) != "" {
						add(tex, false)
						i = end + 1
						continue
					}
				}
			}
		}

		b.WriteByte(c)
		i++
		if c == '\n' {
			lineStart = true
		}
	}
	return b.String(), segments
}

// fenceStartLine 判断行首是否为围栏代码块起始行（最多 3 个前导空格，至少 3 个 ` 或 ~）。
func fenceStartLine(src string, start int) (byte, int, bool) {
	j := start
	for j < len(src) && j-start < 3 && src[j] == ' ' {
		j++
	}
	if j >= len(src) || (src[j] != '`' && src[j] != '~') {
		return 0, 0, false
	}
	c := src[j]
	k := j
	for k < len(src) && src[k] == c {
		k++
	}
	if k-j >= 3 {
		return c, k - j, true
	}
	return 0, 0, false
}

// fenceEndLine 判断行首是否为匹配的围栏结束行（其后只能有空白）。
func fenceEndLine(src string, start int, fenceChar byte, fenceLen int) bool {
	j := start
	for j < len(src) && j-start < 3 && src[j] == ' ' {
		j++
	}
	k := j
	for k < len(src) && src[k] == fenceChar {
		k++
	}
	return k-j >= fenceLen && onlySpaceToEOL(src, k)
}

func endOfLine(src string, start int) int {
	for i := start; i < len(src); i++ {
		if src[i] == '\n' {
			return i
		}
	}
	return len(src)
}

func onlySpaceToEOL(src string, start int) bool {
	for i := start; i < len(src); i++ {
		switch src[i] {
		case ' ', '\t', '\r':
		case '\n':
			return true
		default:
			return false
		}
	}
	return true
}

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func findBacktickRun(src string, start, run int) int {
	for i := start; i < len(src); i++ {
		if src[i] != '`' {
			continue
		}
		j := i
		for j < len(src) && src[j] == '`' {
			j++
		}
		if j-i == run {
			return i
		}
		i = j - 1
	}
	return -1
}

// findEscapedCloser 查找 \) 或 \] 的结束位置（返回反斜杠下标）。
func findEscapedCloser(src string, start int, closer byte) int {
	for i := start; i+1 < len(src); i++ {
		if src[i] != '\\' {
			continue
		}
		if src[i+1] == closer {
			return i
		}
		i++
	}
	return -1
}

// findUnescapedDoubleDollar 查找下一个未被转义的 $$ 起始下标。
func findUnescapedDoubleDollar(src string, start int) int {
	for i := start; i+1 < len(src); i++ {
		if src[i] == '\\' {
			i++
			continue
		}
		if src[i] == '$' && src[i+1] == '$' {
			return i
		}
	}
	return -1
}

// findInlineDollarEnd 查找行内 $...$ 的结束 $ 下标。
// 结束 $ 前不能是空白、后不能是数字，且公式不跨行。
func findInlineDollarEnd(src string, start int) int {
	for i := start; i < len(src); i++ {
		c := src[i]
		if c == '\\' {
			i++
			continue
		}
		if c == '\n' || c == '\r' {
			return -1
		}
		if c == '$' {
			if isSpaceByte(src[i-1]) {
				return -1
			}
			if i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9' {
				return -1
			}
			return i
		}
	}
	return -1
}
