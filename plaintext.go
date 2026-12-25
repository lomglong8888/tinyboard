package main

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// plainRenderer 把 Markdown 留言转换为可读纯文本，供 /raw 页面与终端使用。
type plainRenderer struct {
	parser goldmark.Markdown
}

func newPlainRenderer() *plainRenderer {
	return &plainRenderer{
		parser: goldmark.New(goldmark.WithExtensions(extension.GFM)),
	}
}

// Render 把 Markdown 源文本转换为不含语法标记的可读纯文本。
func (p *plainRenderer) Render(src string) string {
	processed, segments := extractMath(preserveIndentation(src))
	source := []byte(processed)
	math := make(map[string]string, len(segments))
	for _, seg := range segments {
		math[seg.placeholder] = texToPlain(seg.tex)
	}
	doc := p.parser.Parser().Parse(text.NewReader(source))
	w := &plainWriter{source: source, math: math}
	w.blocks(doc)
	out := strings.Join(w.blocksList, "\n\n")
	out = strings.ReplaceAll(out, "\u00a0", " ")
	out = strings.Trim(out, "\n")
	return out
}

type plainWriter struct {
	source     []byte
	math       map[string]string
	blocksList []string
}

// expandMath 把文本片段中的数学占位符替换为可读纯文本公式。
func (w *plainWriter) expandMath(s string) string {
	if len(w.math) == 0 || !strings.Contains(s, "TINYBOARDMATHPLACEHOLDER") {
		return s
	}
	for placeholder, plain := range w.math {
		s = strings.ReplaceAll(s, placeholder, plain)
	}
	return s
}

func (w *plainWriter) addBlock(s string) {
	s = strings.Trim(s, "\n")
	if s == "" {
		return
	}
	w.blocksList = append(w.blocksList, s)
}

func (w *plainWriter) blocks(parent ast.Node) {
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		w.block(c)
	}
}

func (w *plainWriter) block(n ast.Node) {
	switch n.Kind() {
	case ast.KindHeading, ast.KindParagraph, ast.KindTextBlock:
		w.addBlock(w.inlineChildren(n))
	case ast.KindBlockquote:
		w.blocks(n)
	case ast.KindList:
		if list, ok := n.(*ast.List); ok {
			w.addBlock(w.renderList(list))
		}
	case ast.KindFencedCodeBlock, ast.KindCodeBlock:
		w.addBlock(w.codeLines(n))
	case ast.KindThematicBreak:
		w.addBlock("--------")
	case extast.KindTable:
		w.addBlock(w.renderTable(n))
	case ast.KindHTMLBlock:
		// 与 HTML 渲染一致：原始 HTML 不输出。
	default:
		if n.HasChildren() {
			w.blocks(n)
		}
	}
}

func (w *plainWriter) codeLines(n ast.Node) string {
	var b strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(w.source))
	}
	return b.String()
}

func (w *plainWriter) renderList(list *ast.List) string {
	var lines []string
	number := list.Start
	if number <= 0 {
		number = 1
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		li, ok := item.(*ast.ListItem)
		if !ok {
			continue
		}
		marker := "- "
		if list.IsOrdered() {
			marker = strconv.Itoa(number) + ". "
			number++
		}
		child := &plainWriter{source: w.source, math: w.math}
		child.blocks(li)
		content := strings.Join(child.blocksList, "\n")
		contentLines := strings.Split(strings.TrimRight(content, "\n"), "\n")
		pad := strings.Repeat(" ", len(marker))
		for i, line := range contentLines {
			if i == 0 {
				lines = append(lines, marker+line)
			} else {
				lines = append(lines, pad+line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (w *plainWriter) renderTable(table ast.Node) string {
	var rows [][]string
	headerRows := 0
	for c := table.FirstChild(); c != nil; c = c.NextSibling() {
		switch c.Kind() {
		case extast.KindTableHeader:
			rows = append(rows, w.tableCells(c))
			headerRows = len(rows)
		case extast.KindTableRow:
			rows = append(rows, w.tableCells(c))
		}
	}
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	widths := make([]int, cols)
	for _, row := range rows {
		for i, cell := range row {
			if n := displayWidth(cell); n > widths[i] {
				widths[i] = n
			}
		}
	}
	formatRow := func(row []string) string {
		padded := make([]string, cols)
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			padded[i] = cell + strings.Repeat(" ", widths[i]-displayWidth(cell))
		}
		return strings.Join(padded, " | ")
	}
	var out []string
	for i, row := range rows {
		out = append(out, formatRow(row))
		if headerRows > 0 && i == headerRows-1 {
			seps := make([]string, cols)
			for j := range seps {
				seps[j] = strings.Repeat("-", widths[j])
			}
			out = append(out, strings.Join(seps, "-+-"))
		}
	}
	return strings.Join(out, "\n")
}

func (w *plainWriter) tableCells(node ast.Node) []string {
	var cells []string
	for c := node.FirstChild(); c != nil; c = c.NextSibling() {
		text := strings.TrimSpace(w.inlineChildren(c))
		text = strings.ReplaceAll(text, "\n", " ")
		cells = append(cells, text)
	}
	return cells
}

func displayWidth(s string) int {
	width := 0
	for _, r := range s {
		if isWideRune(r) {
			width += 2
		} else {
			width++
		}
	}
	return width
}

func isWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff,
		r == 0x200d:
		return true
	}
	return false
}

func (w *plainWriter) inlineChildren(n ast.Node) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		b.WriteString(w.inlineNode(c))
	}
	return b.String()
}

func (w *plainWriter) inlineNode(n ast.Node) string {
	switch t := n.(type) {
	case *ast.Text:
		s := w.expandMath(string(t.Segment.Value(w.source)))
		if t.SoftLineBreak() || t.HardLineBreak() {
			s += "\n"
		}
		return s
	case *ast.String:
		return w.expandMath(string(t.Value))
	case *ast.AutoLink:
		label := string(t.Label(w.source))
		url := string(t.URL(w.source))
		if label != "" && label != url {
			return label + " (" + url + ")"
		}
		return url
	case *ast.Link:
		text := w.inlineChildren(t)
		dest := string(t.Destination)
		if dest != "" && dest != text {
			return text + " (" + dest + ")"
		}
		return text
	case *ast.Image:
		alt := strings.TrimSpace(w.inlineChildren(t))
		if alt == "" {
			alt = "图片"
		}
		dest := string(t.Destination)
		if dest != "" {
			return "[" + alt + "](" + dest + ")"
		}
		return "[" + alt + "]"
	case *extast.TaskCheckBox:
		if t.IsChecked {
			return "[x] "
		}
		return "[ ] "
	case *ast.RawHTML:
		return ""
	default:
		if n.HasChildren() {
			return w.inlineChildren(n)
		}
		return ""
	}
}

// texToPlain 把常见 LaTeX 公式转换成便于阅读的 Unicode 纯文本。
func texToPlain(tex string) string {
	out := texToPlainString(strings.TrimSpace(tex))
	out = strings.Join(strings.Fields(out), " ")
	return out
}

var texSymbols = map[string]string{
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ε",
	"zeta": "ζ", "eta": "η", "theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ",
	"lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π", "rho": "ρ", "sigma": "σ",
	"tau": "τ", "upsilon": "υ", "phi": "φ", "varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω",
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ", "Pi": "Π",
	"Sigma": "Σ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	"infty": "∞", "partial": "∂", "nabla": "∇", "pm": "±", "mp": "∓", "times": "×", "div": "÷",
	"cdot": "·", "cdots": "⋯", "ldots": "…", "dots": "…", "vdots": "⋮", "ddots": "⋱",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "ne": "≠", "neq": "≠", "approx": "≈",
	"equiv": "≡", "propto": "∝", "sim": "∼", "to": "→", "rightarrow": "→", "leftarrow": "←",
	"Rightarrow": "⇒", "Leftarrow": "⇐", "Leftrightarrow": "⇔", "leftrightarrow": "↔",
	"in": "∈", "notin": "∉", "subset": "⊂", "subseteq": "⊆", "cup": "∪", "cap": "∩",
	"forall": "∀", "exists": "∃", "sum": "Σ", "prod": "∏", "int": "∫", "iint": "∬", "oint": "∮",
	"lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉", "circ": "°", "degree": "°",
	"angle": "∠", "perp": "⊥", "parallel": "∥", "odot": "⊙", "backslash": "\\",
	"lim": "lim", "log": "log", "ln": "ln", "sin": "sin", "cos": "cos", "tan": "tan",
	"max": "max", "min": "min", "exp": "exp", "det": "det", "arg": "arg", "gcd": "gcd",
}

var texSuperscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '-': '⁻', '=': '⁼', '(': '⁽', ')': '⁾', 'n': 'ⁿ', 'i': 'ⁱ', 'x': 'ˣ',
}

var texSubscripts = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄', '5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '-': '₋', '=': '₌', '(': '₍', ')': '₎',
	'a': 'ₐ', 'e': 'ₑ', 'h': 'ₕ', 'i': 'ᵢ', 'j': 'ⱼ', 'k': 'ₖ', 'l': 'ₗ', 'm': 'ₘ', 'n': 'ₙ',
	'o': 'ₒ', 'p': 'ₚ', 'r': 'ᵣ', 's': 'ₛ', 't': 'ₜ', 'u': 'ᵤ', 'v': 'ᵥ', 'x': 'ₓ',
}

func texToPlainString(tex string) string {
	var b strings.Builder
	n := len(tex)
	for i := 0; i < n; {
		c := tex[i]
		switch {
		case c == '\\':
			cmd, next := readTexCommand(tex, i)
			i = next
			switch cmd {
			case "frac", "dfrac", "tfrac":
				num, ni := readTexGroup(tex, i)
				i = ni
				den, ni := readTexGroup(tex, i)
				i = ni
				b.WriteString(joinFrac(texToPlainString(num), texToPlainString(den)))
			case "sqrt":
				root := ""
				if i < n && tex[i] == '[' {
					if end := strings.IndexByte(tex[i:], ']'); end >= 0 {
						root = strings.TrimSpace(texToPlainString(tex[i+1 : i+end]))
						i += end + 1
					}
				}
				arg, ni := readTexGroup(tex, i)
				i = ni
				inner := strings.TrimSpace(texToPlainString(arg))
				if root != "" {
					b.WriteString(root + "√(" + inner + ")")
				} else {
					b.WriteString("√(" + inner + ")")
				}
			case "text", "mathrm", "mathbf", "mathit", "mathsf", "mathtt", "operatorname", "mathbb", "mathcal", "textbf", "textit":
				arg, ni := readTexGroup(tex, i)
				i = ni
				b.WriteString(texToPlainString(arg))
			case "bar", "overline":
				arg, ni := readTexGroup(tex, i)
				i = ni
				inner := strings.TrimSpace(texToPlainString(arg))
				b.WriteString(inner)
				if inner != "" {
					b.WriteString("\u0304")
				}
			case "left", "right", "big", "Big", "bigl", "bigr":
				if i < n && tex[i] == '.' {
					i++
				}
			case "begin", "end":
				_, ni := readTexGroup(tex, i)
				i = ni
			case "\\":
				b.WriteByte('\n')
			case ",", ";", ":", "!", " ", "quad", "qquad":
				if cmd != "!" {
					b.WriteByte(' ')
				}
			default:
				if sym, ok := texSymbols[cmd]; ok {
					b.WriteString(sym)
				} else if len(cmd) == 1 && !isASCIILetter(cmd[0]) {
					b.WriteString(cmd)
				} else {
					b.WriteString(cmd)
				}
			}
		case c == '{':
			arg, ni := readTexGroup(tex, i)
			i = ni
			b.WriteString(texToPlainString(arg))
		case c == '}':
			i++
		case c == '^' || c == '_':
			arg, ni := readTexArgument(tex, i+1)
			i = ni
			inner := strings.TrimSpace(texToPlainString(arg))
			if c == '^' {
				b.WriteString(plainScript(inner, texSuperscripts, '^'))
			} else {
				b.WriteString(plainScript(inner, texSubscripts, '_'))
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func plainScript(inner string, table map[rune]rune, marker byte) string {
	if inner == "" {
		return ""
	}
	if inner == "°" && marker == '^' {
		return "°"
	}
	runes := []rune(inner)
	if len(runes) == 1 {
		if mapped, ok := table[runes[0]]; ok {
			return string(mapped)
		}
		return string(marker) + inner
	}
	all := true
	var b strings.Builder
	for _, r := range runes {
		mapped, ok := table[r]
		if !ok {
			all = false
			break
		}
		b.WriteRune(mapped)
	}
	if all {
		return b.String()
	}
	return string(marker) + "(" + inner + ")"
}

func joinFrac(num, den string) string {
	num = strings.TrimSpace(num)
	den = strings.TrimSpace(den)
	if !isSimpleTexToken(num) {
		num = "(" + num + ")"
	}
	if !isSimpleTexToken(den) {
		den = "(" + den + ")"
	}
	return num + "/" + den
}

func isSimpleTexToken(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' {
			continue
		}
		if r == '-' && i == 0 {
			continue
		}
		if unicode.Is(unicode.Greek, r) {
			continue
		}
		return false
	}
	return true
}

func readTexCommand(tex string, start int) (string, int) {
	i := start + 1
	if i >= len(tex) {
		return "", i
	}
	if isASCIILetter(tex[i]) {
		j := i
		for j < len(tex) && isASCIILetter(tex[j]) {
			j++
		}
		return tex[i:j], j
	}
	_, size := utf8.DecodeRuneInString(tex[i:])
	return tex[i : i+size], i + size
}

func readTexGroup(tex string, i int) (string, int) {
	for i < len(tex) && (tex[i] == ' ' || tex[i] == '\t' || tex[i] == '\n') {
		i++
	}
	if i >= len(tex) {
		return "", i
	}
	if tex[i] != '{' {
		return readTexArgument(tex, i)
	}
	depth := 1
	start := i + 1
	i++
	for i < len(tex) && depth > 0 {
		switch tex[i] {
		case '\\':
			i += 2
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return tex[start:i], i + 1
			}
		}
		i++
	}
	return tex[start:], len(tex)
}

func readTexArgument(tex string, i int) (string, int) {
	for i < len(tex) && (tex[i] == ' ' || tex[i] == '\t' || tex[i] == '\n') {
		i++
	}
	if i >= len(tex) {
		return "", i
	}
	if tex[i] == '{' {
		return readTexGroup(tex, i)
	}
	if tex[i] == '\\' {
		start := i
		_, next := readTexCommand(tex, i)
		return tex[start:next], next
	}
	_, size := utf8.DecodeRuneInString(tex[i:])
	return tex[i : i+size], i + size
}

func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
