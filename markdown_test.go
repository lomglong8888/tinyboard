package main

import (
	"strings"
	"testing"
)

func TestMarkdownRenderBasics(t *testing.T) {
	r := newMarkdownRenderer()
	out := string(r.Render("# Title\n\nHello **bold** and `inline code`.\nline two\n\n- one\n- two\n\n> quote\n\n[link](https://example.com)\n"))

	for _, want := range []string{
		"<h1>Title</h1>",
		"<strong>bold</strong>",
		"<code>inline code</code>",
		".\nline two</p>", // 软换行保留为源文本换行，由 CSS white-space: pre-wrap 显示为换行
		"<ul>",
		"<li>one</li>",
		"<blockquote>",
		`<a href="https://example.com">link</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown output missing %q; got:\n%s", want, out)
		}
	}
}

func TestPlainTextIndentationPreserved(t *testing.T) {
	r := newMarkdownRenderer()
	src := "原理图\n       +12V\n         ├────┐\n        RB    RC\n  00  |  1 |  1\n\n- 列表项\n  - 嵌套项\n"
	out := string(r.Render(src))
	if strings.Contains(out, "<code>") || strings.Contains(out, "<pre") {
		t.Errorf("plain text diagram should not become a code block: %s", out)
	}
	for _, want := range []string{
		"\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0+12V",
		"\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0├────┐",
		"\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0\u00a0RB    RC",
		"\u00a0\u00a000  |  1 |  1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered output lost indentation %q; got:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "<li>列表项\n<ul>") && !strings.Contains(out, "<li>列表项</li>") {
		t.Errorf("nested list structure broken: %s", out)
	}
}

func TestMarkdownCodeHighlighting(t *testing.T) {
	r := newMarkdownRenderer()
	src := "```go\npackage main\n\nfunc main() { println(\"hi\") }\n```\n"
	out := string(r.Render(src))
	if !strings.Contains(out, `class="chroma"`) {
		t.Fatalf("highlighted code block missing chroma wrapper; got:\n%s", out)
	}
	if !strings.Contains(out, `class="kn"`) {
		t.Errorf("highlighted code block missing keyword token; got:\n%s", out)
	}
	if !strings.Contains(out, "println") {
		t.Errorf("highlighted code block missing code text; got:\n%s", out)
	}

	css, err := buildHighlightCSS()
	if err != nil {
		t.Fatalf("buildHighlightCSS: %v", err)
	}
	cssStr := string(css)
	for _, want := range []string{".chroma", "@media (prefers-color-scheme: dark)"} {
		if !strings.Contains(cssStr, want) {
			t.Errorf("highlight CSS missing %q", want)
		}
	}
}

func TestMarkdownMathDelimiters(t *testing.T) {
	r := newMarkdownRenderer()
	src := strings.Join([]string{
		"行内 $a^2 + b^2 = c^2$ 公式。",
		"",
		"$$",
		`\int_0^1 x^2 \, dx = \frac{1}{3}`,
		"$$",
		"",
		`也有 \(x_1 + y_1\) 和 \[ z = 1 \]。`,
		"",
		"价格 $5 和 $10 不是公式。",
		"",
		"`$not_math$` 保持原样。",
		"",
		"```text",
		"$not_math_block$",
		"$$",
		"```",
		"",
		"```text",
		"second fence",
		"```",
		"",
		"$$",
		"z = \\alpha + \\beta",
		"$$",
	}, "\n")
	out := string(r.Render(src))

	for _, want := range []string{
		`<span class="math-inline" data-tex="a^2 + b^2 = c^2">`,
		`<div class="math-display" data-tex="\int_0^1 x^2 \, dx = \frac{1}{3}">`,
		`<span class="math-inline" data-tex="x_1 + y_1">`,
		`<span class="math-display" data-tex="z = 1">`,
		"价格 $5 和 $10 不是公式。",
		"<code>$not_math$</code>",
		"$not_math_block$",
		`<div class="math-display" data-tex="z = \alpha + \beta">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("math output missing %q; got:\n%s", want, out)
		}
	}
	if strings.Contains(out, `data-tex="$not_math$"`) {
		t.Errorf("inline code should not be treated as math; got:\n%s", out)
	}
}

func TestMarkdownMathEscapesHTML(t *testing.T) {
	r := newMarkdownRenderer()
	out := string(r.Render(`$a < b \text{&}"q"$`))
	if strings.Contains(out, "< b") || strings.Contains(out, `"q"`) {
		t.Errorf("math output contains unescaped characters: %s", out)
	}
	for _, want := range []string{"data-tex=\"a &lt; b", "a &lt; b"} {
		if !strings.Contains(out, want) {
			t.Errorf("math output missing escaped %q; got: %s", want, out)
		}
	}
}

func TestMarkdownSanitizesRawHTMLAndDangerousLinks(t *testing.T) {
	r := newMarkdownRenderer()
	out := string(r.Render("<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))\n"))
	lower := strings.ToLower(out)
	for _, forbidden := range []string{"<script", "<img", "onerror=", "javascript:"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("markdown output contains forbidden %q: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, "raw HTML omitted") {
		t.Errorf("expected raw HTML to be omitted; got: %s", out)
	}
}

func TestMathPlaceholderCollision(t *testing.T) {
	r := newMarkdownRenderer()
	src := "TINYBOARDMATHPLACEHOLDER0E and $x+1$"
	out := string(r.Render(src))
	if !strings.Contains(out, "TINYBOARDMATHPLACEHOLDER") {
		t.Errorf("literal placeholder text was lost: %s", out)
	}
	if !strings.Contains(out, `<span class="math-inline" data-tex="x+1">`) {
		t.Errorf("math next to literal placeholder was not rendered: %s", out)
	}
}

func TestIndexRendersMarkdownMathAndHighlighting(t *testing.T) {
	app, _, _ := newTestApp(t, nil)
	body := "**粗体** $E = mc^2$\n\n```python\nprint(\"hi\")\n```"
	rec := doRequest(app, "POST", "/api/messages", []byte(body), map[string]string{"Content-Type": "text/plain"})
	if rec.Code != 201 {
		t.Fatalf("create message status = %d, body = %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, "GET", "/", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{
		"<strong>粗体</strong>",
		`<span class="math-inline" data-tex="E = mc^2">`,
		`class="chroma"`,
		`href="/static/katex/katex.min.css"`,
		`href="/static/style.css?v=` + version + `"`,
		`src="/static/katex/katex.min.js" defer`,
		`src="/static/math.js?v=` + version + `" defer`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index page missing %q", want)
		}
	}
	// /raw 将 Markdown 转为可读纯文本，而 JSON API 保留原始 Markdown。
	rec = doRequest(app, "GET", "/raw?format=content", nil, nil)
	rawPlain := rec.Body.String()
	if !strings.Contains(rawPlain, `粗体 E = mc²`) || !strings.Contains(rawPlain, `print("hi")`) {
		t.Errorf("/raw plain text mismatch: %q", rawPlain)
	}
	for _, forbidden := range []string{"**", "$E = mc^2$", "```"} {
		if strings.Contains(rawPlain, forbidden) {
			t.Errorf("/raw still contains %q: %q", forbidden, rawPlain)
		}
	}
	rec = doRequest(app, "GET", "/api/messages", nil, nil)
	msgs := decodeMessages(t, rec.Body.Bytes())
	if len(msgs) != 1 || msgs[0].Content != body {
		t.Errorf("API message content changed: %#v", msgs)
	}
}

func TestKatexStaticAssets(t *testing.T) {
	app, _, _ := newTestApp(t, nil)

	cases := []struct {
		target      string
		contentType string
		wantBody    string
	}{
		{"/static/katex/katex.min.js", "text/javascript; charset=utf-8", "katex"},
		{"/static/katex/katex.min.css", "text/css; charset=utf-8", ".katex"},
		{"/static/katex/fonts/KaTeX_Main-Regular.woff2", "font/woff2", ""},
		{"/static/math.js", "text/javascript; charset=utf-8", "data-tex"},
		{"/static/highlight.css", "text/css; charset=utf-8", ".chroma"},
	}
	for _, tc := range cases {
		rec := doRequest(app, "GET", tc.target, nil, nil)
		if rec.Code != 200 {
			t.Errorf("GET %s status = %d", tc.target, rec.Code)
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != tc.contentType {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.target, got, tc.contentType)
		}
		if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
			t.Errorf("GET %s body missing %q", tc.target, tc.wantBody)
		}
	}

	for _, target := range []string{"/static/katex/", "/static/katex/missing.js", "/static/katex/../style.css"} {
		rec := doRequest(app, "GET", target, nil, nil)
		if rec.Code == 200 {
			t.Errorf("GET %s should not succeed, status = %d", target, rec.Code)
		}
	}

	rec := doRequest(app, "GET", "/static/math.js", nil, nil)
	if rec.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Errorf("math.js Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
}
