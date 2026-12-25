package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestPlainTextRenderer(t *testing.T) {
	r := newPlainRenderer()
	src := strings.Join([]string{
		"## 标题",
		"",
		"这是 **粗体** 和 `code`，以及 [链接](https://example.com)。",
		"",
		"- 第一项",
		"- 第二项",
		"",
		"> 引用内容",
		"",
		"```c",
		"int main(void) { return 0; }",
		"```",
		"",
		"| 列A | 列B |",
		"| --- | --- |",
		"| 1 | 2 |",
		"",
		"公式：$E = mc^2$。",
		"",
		"$$",
		`\int_0^1 x^2 \, dx = \frac{1}{3}`,
		"$$",
	}, "\n")
	out := r.Render(src)

	for _, want := range []string{
		"标题",
		"这是 粗体 和 code，以及 链接 (https://example.com)。",
		"- 第一项\n- 第二项",
		"引用内容",
		"int main(void) { return 0; }",
		"列A | 列B",
		"1   | 2",
		"公式：E = mc²。",
		"∫₀¹ x² dx = 1/3",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plain output missing %q; got:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"##", "**", "```", "$E", "$$", `\frac`, `\int`} {
		if strings.Contains(out, forbidden) {
			t.Errorf("plain output still contains Markdown/TeX marker %q:\n%s", forbidden, out)
		}
	}
}

func TestPlainTextMathAndStructure(t *testing.T) {
	r := newPlainRenderer()
	out := r.Render("已知 $V_{CC}=12\\,\\text{V}$，$R_C=2\\,\\text{k}\\Omega$，$\\bar{A}\\bar{B}$。\n\n- [x] 已完成\n- [ ] 未完成")
	for _, want := range []string{
		"V_(CC)=12 V",
		"R_C=2 kΩ",
		"A\u0304B\u0304",
		"- [x] 已完成\n- [ ] 未完成",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plain output missing %q; got:\n%s", want, out)
		}
	}
}

func TestPlainTextTableWithMathAlignment(t *testing.T) {
	r := newPlainRenderer()
	out := r.Render("| $AB \\backslash CD$ | 00 |\n| --- | --- |\n| 1 | 2 |")
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 table lines, got %d: %q", len(lines), out)
	}
	for _, line := range lines {
		if len([]rune(line)) != len([]rune(lines[0])) {
			t.Errorf("table line width mismatch: %q vs %q\nfull:\n%s", line, lines[0], out)
		}
	}
	if !strings.Contains(lines[0], `AB \ CD`) {
		t.Errorf("math in table header not converted: %q", lines[0])
	}
}

func TestRawEndpointReturnsReadablePlainText(t *testing.T) {
	app, _, _ := newTestApp(t, nil)
	body := "## 粗体标题\n\n公式 $E=mc^2$\n\n```c\nint x = 1;\n```"
	rec := doRequest(app, http.MethodPost, "/api/messages", []byte(body), map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create message status = %d, body = %q", rec.Code, rec.Body.String())
	}

	rec = doRequest(app, http.MethodGet, "/raw", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /raw status = %d", rec.Code)
	}
	raw := rec.Body.String()
	for _, want := range []string{"粗体标题", "公式 E=mc²", "int x = 1;"} {
		if !strings.Contains(raw, want) {
			t.Errorf("/raw missing readable text %q; got:\n%s", want, raw)
		}
	}
	for _, forbidden := range []string{"##", "**", "$E=mc^2$", "```"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("/raw still contains raw syntax %q; got:\n%s", forbidden, raw)
		}
	}

	rec = doRequest(app, http.MethodGet, "/raw?format=content", nil, nil)
	content := rec.Body.String()
	if strings.Contains(content, "##") || strings.Contains(content, "```") {
		t.Errorf("/raw?format=content still contains Markdown syntax: %q", content)
	}
	if !strings.Contains(content, "粗体标题\n\n公式 E=mc²\n\nint x = 1;") {
		t.Errorf("/raw?format=content = %q", content)
	}

	// JSON 与 /latest 仍返回未经转换的原始 Markdown 内容。
	rec = doRequest(app, http.MethodGet, "/api/messages", nil, nil)
	msgs := decodeMessages(t, rec.Body.Bytes())
	if len(msgs) != 1 || msgs[0].Content != body {
		t.Errorf("JSON API content changed: %#v", msgs)
	}
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if !strings.Contains(rec.Body.String(), "## 粗体标题") {
		t.Errorf("/latest should keep raw content: %q", rec.Body.String())
	}
}
