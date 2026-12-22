package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func baseTestConfig(t *testing.T) Config {
	t.Helper()
	return Config{
		Addr:           "127.0.0.1:0",
		DBPath:         testDBPath(t),
		Title:          "TinyBoard",
		MaxLength:      2000,
		PageSize:       50,
		RateLimit:      0, // 大多数处理器测试关闭限流，限流行为在专门测试中验证
		LogLevel:       slog.LevelError,
		CSRFProtection: true, // 默认开启跨站校验；关闭行为由专门测试覆盖
	}
}

func newTestApp(t *testing.T, mutate func(*Config)) (*App, *Store, Config) {
	t.Helper()
	cfg := baseTestConfig(t)
	if mutate != nil {
		mutate(&cfg)
	}
	store := openTestStore(t, cfg.DBPath)
	t.Cleanup(func() { _ = store.Close() })
	app, err := NewApp(cfg, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, store, cfg
}

func doRequest(app *App, method, target string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	return doRequestWith(app, method, target, body, headers, nil)
}

func doRequestWith(app *App, method, target string, body []byte, headers map[string]string, modify func(*http.Request)) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if modify != nil {
		modify(req)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func decodeMessage(t *testing.T, body []byte) Message {
	t.Helper()
	var m Message
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode message JSON %q: %v", truncateForLog(body, 200), err)
	}
	return m
}

func decodeMessages(t *testing.T, body []byte) []Message {
	t.Helper()
	var msgs []Message
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("decode messages JSON %q: %v", truncateForLog(body, 200), err)
	}
	return msgs
}

func decodeAPIError(t *testing.T, body []byte) string {
	t.Helper()
	var e apiErrorBody
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("decode error JSON %q: %v", truncateForLog(body, 200), err)
	}
	if e.Error == "" {
		t.Errorf("API error body has empty error field: %q", body)
	}
	return e.Error
}

func truncateForLog(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "..."
}

func messageIDs(msgs []Message) []int64 {
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	return ids
}

func TestSubmissionFormats(t *testing.T) {
	app, store, _ := newTestApp(t, nil)

	// 1. 纯文本
	rec := doRequest(app, http.MethodPost, "/api/messages", []byte("Hello World"),
		map[string]string{"Content-Type": "text/plain; charset=utf-8"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("text/plain status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("create Content-Type = %q", got)
	}
	first := decodeMessage(t, rec.Body.Bytes())
	if first.ID != 1 || first.Content != "Hello World" {
		t.Errorf("first message = %+v", first)
	}
	if got := rec.Header().Get("Location"); got != "/api/messages/1" {
		t.Errorf("Location = %q", got)
	}
	if _, err := time.Parse(time.RFC3339, first.CreatedAt); err != nil {
		t.Errorf("created_at %q is not RFC3339: %v", first.CreatedAt, err)
	}

	// 2. JSON：中文、Emoji、多行、自定义发帖人
	jsonBody := []byte(`{"content":"你好，世界 🌍\n第二行 with emoji 😀\n第三行","author":"  小明  "} `)
	rec = doRequest(app, http.MethodPost, "/api/messages", jsonBody,
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("json status = %d, body = %q", rec.Code, rec.Body.String())
	}
	second := decodeMessage(t, rec.Body.Bytes())
	wantSecond := "你好，世界 🌍\n第二行 with emoji 😀\n第三行"
	if second.ID != 2 || second.Content != wantSecond || second.Author != "小明" {
		t.Errorf("second message = %#v, want content %#v and author 小明", second, wantSecond)
	}

	// 3. urlencoded 表单（带发帖人）
	form := url.Values{
		"content": {"表单提交\n# 标题 & <tag>\nhttps://example.com/a?b=1"},
		"author":  {"Alice & Bob"},
	}
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("form status = %d, body = %q", rec.Code, rec.Body.String())
	}
	third := decodeMessage(t, rec.Body.Bytes())
	if third.ID != 3 || third.Content != form.Get("content") || third.Author != "Alice & Bob" {
		t.Errorf("third message = %#v", third)
	}

	// 4. 纯文本 CRLF/CR 统一规范化为 LF
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte("a\r\nb\rc"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("crlf status = %d, body = %q", rec.Code, rec.Body.String())
	}
	fourth := decodeMessage(t, rec.Body.Bytes())
	if fourth.ID != 4 || fourth.Content != "a\nb\nc" || fourth.Author != "" {
		t.Errorf("normalized content = %q, author = %q; want %q and anonymous", fourth.Content, fourth.Author, "a\nb\nc")
	}

	// 单条读取与计数
	rec = doRequest(app, http.MethodGet, "/api/messages/2", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET message status = %d", rec.Code)
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got != second {
		t.Errorf("GET /api/messages/2 = %+v, want %+v", got, second)
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/4", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET anonymous message status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"author"`) {
		t.Errorf("anonymous message JSON should omit author field: %s", rec.Body.String())
	}
	rec = doRequest(app, http.MethodGet, "/api/count", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"count\":4}\n" {
		t.Errorf("count response = %d %q", rec.Code, rec.Body.String())
	}
	if count, err := store.CountMessages(t.Context()); err != nil || count != 4 {
		t.Errorf("stored count = %d, %v; want 4", count, err)
	}
}

func TestAuthorSubmissionDisplayAndRaw(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	formCT := "application/x-www-form-urlencoded"
	xssAuthor := `<script>alert("author")</script>`

	form := url.Values{"content": {"带签名的留言"}, "author": {"  " + xssAuthor + "  "}}
	rec := doRequestWith(app, http.MethodPost, "/messages", []byte(form.Encode()),
		map[string]string{"Content-Type": formCT, "Origin": "http://example.com"}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("authored form status = %d, body = %q", rec.Code, rec.Body.String())
	}
	rec = doRequestWith(app, http.MethodPost, "/messages",
		[]byte(url.Values{"content": {"匿名留言"}, "author": {"   "}}.Encode()),
		map[string]string{"Content-Type": formCT, "Origin": "http://example.com"}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous form status = %d, body = %q", rec.Code, rec.Body.String())
	}

	rec = doRequest(app, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "<script>alert") {
		t.Error("index page contains unescaped author script (stored XSS)")
	}
	for _, want := range []string{
		`name="author"`, `maxlength="50"`, "Author: &lt;script&gt;alert(", ">Anonymous</span>",
		"带签名的留言", "匿名留言",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index page missing %q", want)
		}
	}

	rec = doRequest(app, http.MethodGet, "/api/messages", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/messages status = %d", rec.Code)
	}
	msgs := decodeMessages(t, rec.Body.Bytes())
	if len(msgs) != 2 || msgs[0].Author != xssAuthor || msgs[1].Author != "" {
		t.Fatalf("messages authors = %#v", msgs)
	}
	if strings.Contains(rec.Body.String(), `"author":""`) {
		t.Errorf("anonymous message should omit author field: %s", rec.Body.String())
	}

	wantRaw := fmt.Sprintf("[1] %s Author: %s\n带签名的留言\n\n[2] %s\n匿名留言\n\n",
		msgs[0].CreatedAt, xssAuthor, msgs[1].CreatedAt)
	rec = doRequest(app, http.MethodGet, "/raw", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != wantRaw {
		t.Errorf("/raw authored output mismatch\ngot:  %q\nwant: %q", rec.Body.String(), wantRaw)
	}
	rec = doRequest(app, http.MethodGet, "/raw?format=content", nil, nil)
	if rec.Body.String() != "带签名的留言\n\n匿名留言\n\n" {
		t.Errorf("/raw?format=content = %q", rec.Body.String())
	}

	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "匿名留言" {
		t.Errorf("/latest = %d %q, want content only", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/1", nil, nil)
	if got := decodeMessage(t, rec.Body.Bytes()); got.Author != xssAuthor {
		t.Errorf("GET /api/messages/1 author = %q, want %q", got.Author, xssAuthor)
	}
	if count, _ := store.CountMessages(t.Context()); count != 2 {
		t.Errorf("stored count = %d, want 2", count)
	}
}

func TestAuthorValidationAndAnonymousDefault(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	fifty := strings.Repeat("😀", maxAuthorLength)

	rec := doRequest(app, http.MethodPost, "/api/messages",
		[]byte(fmt.Sprintf(`{"content":"边界作者","author":"  %s  "}`, fifty)),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("50-char author status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got.Author != fifty {
		t.Errorf("trimmed author = %q, want %q", got.Author, fifty)
	}

	rec = doRequest(app, http.MethodPost, "/api/messages",
		[]byte(fmt.Sprintf(`{"content":"超长作者","author":"%s"}`, strings.Repeat("😀", maxAuthorLength+1))),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("51-char author status = %d, want 400", rec.Code)
	}
	if got := decodeAPIError(t, rec.Body.Bytes()); !strings.Contains(got, "author") {
		t.Errorf("51-char author error = %q", got)
	}

	rec = doRequest(app, http.MethodPost, "/api/messages",
		[]byte(`{"content":"空白作者","author":" \t "}`),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("blank JSON author status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got.Author != "" {
		t.Errorf("blank JSON author = %q, want anonymous", got.Author)
	}

	form := url.Values{"content": {"空表单作者"}, "author": {""}}
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("blank form author status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got.Author != "" {
		t.Errorf("blank form author = %q, want anonymous", got.Author)
	}
	if count, _ := store.CountMessages(t.Context()); count != 3 {
		t.Errorf("stored count = %d, want 3", count)
	}
}

func TestValidationRejectsInvalidInput(t *testing.T) {
	app, store, _ := newTestApp(t, func(cfg *Config) { cfg.MaxLength = 5 })

	formCT := "application/x-www-form-urlencoded"
	big := strings.Repeat("a", 70<<10)
	cases := []struct {
		name     string
		ct       string
		body     []byte
		wantCode int
		wantMsg  string
	}{
		{"empty text", "text/plain", []byte(""), 400, "empty"},
		{"whitespace only", "text/plain", []byte(" \t\r\n  "), 400, "empty"},
		{"too long ascii", "text/plain", []byte("123456"), 400, "5"},
		{"six emoji", "text/plain", []byte("😀😀😀😀😀😀"), 400, "5"},
		{"nul byte", "text/plain", []byte("ab\x00cd"), 400, "NUL"},
		{"invalid utf8 text", "text/plain", []byte{0xff, 0xfe, 'a'}, 400, "UTF-8"},
		{"invalid utf8 json", "application/json", []byte("{\"content\":\"\xff\"}"), 400, "UTF-8"},
		{"empty json object", "application/json", []byte(`{}`), 400, "empty"},
		{"null json", "application/json", []byte(`null`), 400, "empty"},
		{"malformed json", "application/json", []byte(`{"content":`), 400, "invalid JSON"},
		{"json wrong type", "application/json", []byte(`{"content":123}`), 400, "invalid JSON"},
		{"json unknown field", "application/json", []byte(`{"content":"ok","name":"x"}`), 400, "invalid JSON"},
		{"json trailing data", "application/json", []byte(`{"content":"ok"} {"content":"x"}`), 400, "invalid JSON"},
		{"missing content type", "", []byte("hello"), 415, "Content-Type"},
		{"xml content type", "application/xml", []byte("<x/>"), 415, "unsupported"},
		{"malformed content type", "text/plain; =bad", []byte("hello"), 415, "unsupported"},
		{"form empty", formCT, []byte("content="), 400, "empty"},
		{"form bad escape", formCT, []byte("content=%zz"), 400, "invalid form"},
		{"author too long", "application/json", []byte(`{"content":"ok","author":"` + strings.Repeat("名", 51) + `"}`), 400, "author"},
		{"author newline", "application/json", []byte(`{"content":"ok","author":"a\nb"}`), 400, "author"},
		{"author control", "application/json", []byte(`{"content":"ok","author":"a\tb"}`), 400, "author"},
		{"author bidi", "application/json", []byte(`{"content":"ok","author":"a\u202eb"}`), 400, "author"},
		{"author invalid utf8 form", formCT, []byte("content=ok&author=%ff"), 400, "author"},
		{"author wrong type", "application/json", []byte(`{"content":"ok","author":123}`), 400, "invalid JSON"},
		{"oversized text", "text/plain", []byte(big), 413, "too large"},
		{"oversized json", "application/json", []byte(`{"content":"` + big + `"}`), 413, "too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string]string{}
			if tc.ct != "" {
				headers["Content-Type"] = tc.ct
			}
			rec := doRequest(app, http.MethodPost, "/api/messages", tc.body, headers)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body = %q", rec.Code, tc.wantCode, truncateForLog(rec.Body.Bytes(), 300))
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want JSON", got)
			}
			msg := decodeAPIError(t, rec.Body.Bytes())
			if !strings.Contains(msg, tc.wantMsg) {
				t.Errorf("error %q does not contain %q", msg, tc.wantMsg)
			}
		})
	}

	if count, _ := store.CountMessages(t.Context()); count != 0 {
		t.Fatalf("invalid submissions created %d messages", count)
	}

	// 恰好 5 个 Unicode 字符（每个 4 字节）应被接受。
	rec := doRequest(app, http.MethodPost, "/api/messages", []byte("😀😀😀😀😀"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("5 emoji status = %d, body = %q", rec.Code, rec.Body.String())
	}
	msg := decodeMessage(t, rec.Body.Bytes())
	if msg.Content != "😀😀😀😀😀" {
		t.Errorf("emoji content = %q", msg.Content)
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("count = %d, want 1", count)
	}
}

func TestRawEndpointFormatsAndParameters(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	seedMessages(t, store, 3)

	full := "[1] 2026-01-01T00:00:00Z\nseed-1\n\n" +
		"[2] 2026-01-01T00:00:00Z\nseed-2\n\n" +
		"[3] 2026-01-01T00:00:00Z\nseed-3\n\n"

	cases := []struct {
		target string
		want   string
	}{
		{"/raw", full},
		{"/raw?limit=2", "[2] 2026-01-01T00:00:00Z\nseed-2\n\n[3] 2026-01-01T00:00:00Z\nseed-3\n\n"},
		{"/raw?after=1", "[2] 2026-01-01T00:00:00Z\nseed-2\n\n[3] 2026-01-01T00:00:00Z\nseed-3\n\n"},
		{"/raw?after=1&limit=1", "[2] 2026-01-01T00:00:00Z\nseed-2\n\n"},
		{"/raw?order=desc", "[3] 2026-01-01T00:00:00Z\nseed-3\n\n[2] 2026-01-01T00:00:00Z\nseed-2\n\n[1] 2026-01-01T00:00:00Z\nseed-1\n\n"},
		{"/raw?order=desc&limit=2", "[3] 2026-01-01T00:00:00Z\nseed-3\n\n[2] 2026-01-01T00:00:00Z\nseed-2\n\n"},
		{"/raw?order=asc&limit=2", "[1] 2026-01-01T00:00:00Z\nseed-1\n\n[2] 2026-01-01T00:00:00Z\nseed-2\n\n"},
		{"/raw?limit=2&after=0", "[1] 2026-01-01T00:00:00Z\nseed-1\n\n[2] 2026-01-01T00:00:00Z\nseed-2\n\n"},
		{"/raw?format=content", "seed-1\n\nseed-2\n\nseed-3\n\n"},
		{"/raw?format=content&limit=1", "seed-3\n\n"},
		{"/raw?format=content&after=2", "seed-3\n\n"},
		{"/raw?after=999", ""},
	}
	for _, tc := range cases {
		rec := doRequest(app, http.MethodGet, tc.target, nil, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, body = %q", tc.target, rec.Code, rec.Body.String())
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q", tc.target, got)
		}
		if rec.Body.String() != tc.want {
			t.Errorf("GET %s body mismatch\ngot:  %q\nwant: %q", tc.target, rec.Body.String(), tc.want)
		}
		if strings.Contains(strings.ToLower(rec.Body.String()), "<html") || strings.Contains(rec.Body.String(), "\x1b[") {
			t.Errorf("GET %s contains HTML or ANSI escapes", tc.target)
		}
	}

	for _, target := range []string{
		"/raw?limit=0", "/raw?limit=-1", "/raw?limit=abc", "/raw?limit=",
		"/raw?after=-1", "/raw?after=abc", "/raw?after=",
		"/raw?order=up", "/raw?format=json", "/raw?format=text",
	} {
		rec := doRequest(app, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", target, rec.Code)
		}
		if rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("GET %s error Content-Type = %q", target, rec.Header().Get("Content-Type"))
		}
	}
}

func TestRawSanitizesTerminalControls(t *testing.T) {
	app, _, _ := newTestApp(t, nil)
	rawContent := "\x1b[31mred\x1b[0m\x07\b\u009b31m\u202Eevil\u2066x\nline2\tend"
	sanitized := "\uFFFD[31mred\uFFFD[0m\uFFFD\uFFFD\uFFFD31m\uFFFDevil\uFFFDx\nline2\tend"

	rec := doRequest(app, http.MethodPost, "/api/messages", []byte(rawContent),
		map[string]string{"Content-Type": "text/plain; charset=utf-8"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %q", rec.Code, rec.Body.String())
	}
	msg := decodeMessage(t, rec.Body.Bytes())
	if msg.Content != rawContent {
		t.Errorf("stored content = %q, want original control characters preserved", msg.Content)
	}

	rec = doRequest(app, http.MethodGet, "/raw", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /raw status = %d", rec.Code)
	}
	wantRaw := fmt.Sprintf("[%d] %s\n%s\n\n", msg.ID, msg.CreatedAt, sanitized)
	if rec.Body.String() != wantRaw {
		t.Errorf("/raw sanitization mismatch\ngot:  %q\nwant: %q", rec.Body.String(), wantRaw)
	}
	for _, forbidden := range []string{"\x1b", "\x07", "\b", "\u009b", "\u202e", "\u2066"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Errorf("/raw still contains dangerous rune %q", forbidden)
		}
	}

	rec = doRequest(app, http.MethodGet, "/raw?format=content", nil, nil)
	if rec.Body.String() != sanitized+"\n\n" {
		t.Errorf("/raw?format=content = %q, want %q", rec.Body.String(), sanitized+"\n\n")
	}
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != sanitized {
		t.Errorf("/latest = %d %q, want sanitized %q", rec.Code, rec.Body.String(), sanitized)
	}

	// JSON 保留原始内容，但按 JSON 规范转义控制字符，不输出裸 ESC 字节。
	rec = doRequest(app, http.MethodGet, "/api/messages", nil, nil)
	if bytes.Contains(rec.Body.Bytes(), []byte{0x1b}) {
		t.Error("/api/messages contains a raw ESC byte")
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`\u001b`)) {
		t.Errorf("/api/messages should JSON-escape ESC, body = %q", rec.Body.String())
	}
	msgs := decodeMessages(t, rec.Body.Bytes())
	if len(msgs) != 1 || msgs[0].Content != rawContent {
		t.Errorf("JSON content did not preserve original control characters: %#v", msgs)
	}
}

func TestSanitizeForTerminal(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"plain 中文 😀", "plain 中文 😀"},
		{"a\nb\tc", "a\nb\tc"},
		{"\x00\x01\x1b\x7f\x85\u009b", "\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD"},
		{"\u202e\u202a\u2066\u2069\u061c", "\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD"},
		{"a\u200db\uFE0F", "a\u200db\uFE0F"}, // ZWJ 与变体选择符是 Emoji 序列的一部分，应保留
		{"\uFFFD", "\uFFFD"},
		{string([]byte{0xff, 'a'}), "\uFFFDa"},
	}
	for _, tc := range cases {
		if got := sanitizeForTerminal(tc.in); got != tc.want {
			t.Errorf("sanitizeForTerminal(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLatestEndpoints(t *testing.T) {
	app, store, _ := newTestApp(t, nil)

	rec := doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("empty /latest = %d %q, want 204 empty", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/latest", nil, nil)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("empty /api/messages/latest = %d %q, want 204 empty", rec.Code, rec.Body.String())
	}

	first, err := store.CreateMessage(t.Context(), "第一条\n内容", "小明")
	if err != nil {
		t.Fatalf("create first: %v", err)
	}
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != first.Content {
		t.Errorf("/latest = %d %q, want %q", rec.Code, rec.Body.String(), first.Content)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("/latest Content-Type = %q", got)
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/latest", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("/api/messages/latest = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got != first {
		t.Errorf("/api/messages/latest = %+v, want %+v", got, first)
	}

	second, _ := store.CreateMessage(t.Context(), "服务器维护通知", "")
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Body.String() != second.Content {
		t.Errorf("/latest after second = %q, want %q", rec.Body.String(), second.Content)
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/latest", nil, nil)
	if got := decodeMessage(t, rec.Body.Bytes()); got != second {
		t.Errorf("/api/messages/latest after second = %+v", got)
	}

	if _, err := store.DeleteMessage(t.Context(), second.ID); err != nil {
		t.Fatalf("delete latest: %v", err)
	}
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Body.String() != first.Content {
		t.Errorf("/latest after delete = %q, want %q", rec.Body.String(), first.Content)
	}

	// 正文末尾的换行属于内容本身，不应被额外添加或裁剪。
	third, _ := store.CreateMessage(t.Context(), "尾部换行\n", "")
	rec = doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Body.String() != third.Content {
		t.Errorf("/latest = %q, want exact %q", rec.Body.String(), third.Content)
	}
}

func TestEmptyBoardEndpoints(t *testing.T) {
	app, _, _ := newTestApp(t, nil)

	rec := doRequest(app, http.MethodGet, "/raw", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("empty /raw = %d %q, want 200 empty", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("empty /raw Content-Type = %q", got)
	}
	rec = doRequest(app, http.MethodGet, "/api/messages", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "[]\n" {
		t.Errorf("empty /api/messages = %d %q, want 200 []", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, http.MethodGet, "/api/count", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"count\":0}\n" {
		t.Errorf("empty count = %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "No messages yet.") {
		t.Errorf("empty index = %d, body lacks empty notice", rec.Code)
	}
}

func TestJSONAPIEndpointsAndRouting(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	seedMessages(t, store, 10)

	queryCases := []struct {
		target string
		want   []int64
	}{
		{"/api/messages", sequentialIDs(1, 10, 1)},
		{"/api/messages?limit=3", sequentialIDs(8, 10, 1)},
		{"/api/messages?after=4&limit=3", sequentialIDs(5, 7, 1)},
		{"/api/messages?order=asc&limit=3", sequentialIDs(1, 3, 1)},
		{"/api/messages?order=desc", sequentialIDs(10, 1, -1)},
		{"/api/messages?order=desc&limit=2", sequentialIDs(10, 9, -1)},
		{"/api/messages?after=3&limit=2&order=desc", sequentialIDs(10, 9, -1)},
		{"/api/messages?after=8", sequentialIDs(9, 10, 1)},
		{"/api/messages?after=99", []int64{}},
		{"/api/messages?after=0&limit=2", sequentialIDs(1, 2, 1)},
		{"/api/messages?limit=9223372036854775807", sequentialIDs(1, 10, 1)},
	}
	for _, tc := range queryCases {
		rec := doRequest(app, http.MethodGet, tc.target, nil, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, body = %q", tc.target, rec.Code, rec.Body.String())
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q", tc.target, got)
		}
		msgs := decodeMessages(t, rec.Body.Bytes())
		assertIDs(t, messageIDs(msgs), tc.want)
		for _, m := range msgs {
			if m.CreatedAt != "2026-01-01T00:00:00Z" || m.Content == "" {
				t.Errorf("GET %s message fields = %+v", tc.target, m)
			}
		}
	}

	for _, target := range []string{
		"/api/messages?limit=0", "/api/messages?limit=-1", "/api/messages?limit=x",
		"/api/messages?after=-1", "/api/messages?after=x",
		"/api/messages?order=sideways", "/api/messages?order=desc&after=",
	} {
		rec := doRequest(app, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", target, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q, want JSON error", target, got)
		}
		decodeAPIError(t, rec.Body.Bytes())
	}

	rec := doRequest(app, http.MethodGet, "/api/messages/5", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/messages/5 status = %d", rec.Code)
	}
	if got := decodeMessage(t, rec.Body.Bytes()); got.ID != 5 || got.Content != "seed-5" {
		t.Errorf("GET /api/messages/5 = %+v", got)
	}

	for _, tc := range []struct {
		target string
		status int
	}{
		{"/api/messages/999", 404},
		{"/api/messages/abc", 400},
		{"/api/messages/0", 400},
		{"/api/messages/-2", 400},
		{"/api/messages/5/extra", 404},
		{"/api", 404},
		{"/api/", 404},
		{"/api/unknown", 404},
		{"/api/unknown/deep", 404},
	} {
		rec := doRequest(app, http.MethodGet, tc.target, nil, nil)
		if rec.Code != tc.status {
			t.Errorf("GET %s status = %d, want %d", tc.target, rec.Code, tc.status)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q, want JSON", tc.target, got)
		}
		decodeAPIError(t, rec.Body.Bytes())
	}

	methodCases := []struct {
		method    string
		target    string
		wantAllow string
	}{
		{http.MethodPut, "/api/messages", "GET, POST"},
		{http.MethodDelete, "/api/messages", "GET, POST"},
		{http.MethodPost, "/api/count", "GET"},
		{http.MethodPut, "/api/messages/latest", "GET"},
		{http.MethodPut, "/api/messages/5", "GET, DELETE"},
		{http.MethodPost, "/api/messages/5", "GET, DELETE"},
		{http.MethodPatch, "/api/messages/5", "GET, DELETE"},
		{http.MethodOptions, "/api/messages", "GET, POST"},
	}
	for _, tc := range methodCases {
		rec := doRequest(app, tc.method, tc.target, nil, nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s status = %d, want 405", tc.method, tc.target, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Errorf("%s %s Content-Type = %q, want JSON", tc.method, tc.target, got)
		}
		if allow := rec.Header().Get("Allow"); allow != tc.wantAllow {
			t.Errorf("%s %s Allow = %q, want %q", tc.method, tc.target, allow, tc.wantAllow)
		}
		decodeAPIError(t, rec.Body.Bytes())
	}

	rec = doRequest(app, http.MethodGet, "/api/count", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"count\":10}\n" {
		t.Errorf("count = %d %q", rec.Code, rec.Body.String())
	}
}

func TestAPIListStreamsMultipleBatches(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	seedMessages(t, store, 300)

	check := func(target string, want []int64) {
		t.Helper()
		rec := doRequest(app, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", target, rec.Code)
		}
		body := rec.Body.Bytes()
		if len(body) < 3 || body[0] != '[' || !bytes.HasSuffix(body, []byte("]\n")) {
			t.Fatalf("GET %s is not a JSON array: %q", target, truncateForLog(body, 100))
		}
		msgs := decodeMessages(t, body)
		assertIDs(t, messageIDs(msgs), want)
	}

	check("/api/messages", sequentialIDs(1, 300, 1))
	check("/api/messages?order=desc&limit=260", sequentialIDs(300, 41, -1))
	check("/api/messages?after=50&limit=200", sequentialIDs(51, 250, 1))
	check("/api/messages?limit=150", sequentialIDs(151, 300, 1))
}
