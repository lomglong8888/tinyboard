package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowserFormPRGStoredXSSAndSQLInjection(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	formCT := "application/x-www-form-urlencoded"

	xss := `<script>alert("xss")</script>` + "\n" + `<img src=x onerror=alert(1)> & "quoted"`
	form := url.Values{"content": {xss}}
	rec := doRequestWith(app, http.MethodPost, "/messages", []byte(form.Encode()),
		map[string]string{"Content-Type": formCT, "Origin": "http://example.com"}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /messages status = %d, body = %q", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if location != "/?page=1#m-1" {
		t.Errorf("PRG Location = %q, want /?page=1#m-1", location)
	}

	// 跟随重定向后的页面：脚本与标签必须被 HTML 转义。
	// 浏览器不会把 Location 中的 #fragment 发给服务器，这里同样只请求路径与查询串。
	pageURL, _, _ := strings.Cut(location, "#")
	rec = doRequest(app, http.MethodGet, pageURL, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", pageURL, rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("index Content-Type = %q", got)
	}
	body := rec.Body.String()
	if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(body, "<img") {
		// 页面只允许加载本地的 KaTeX 与数学渲染脚本，留言中的原始 HTML 必须被 Markdown 渲染器丢弃。
		body = strings.ReplaceAll(body, `<script src="/static/katex/katex.min.js" defer></script>`, "")
		body = strings.ReplaceAll(body, `<script src="/static/math.js?v=`+version+`" defer></script>`, "")
		if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(body, "<img") {
			t.Error("index page contains unescaped script/img tag (stored XSS)")
		}
	}
	for _, want := range []string{
		"raw HTML omitted", "&amp;", "quoted",
		`href="/raw"`, `href="/api/messages"`, `action="/messages"`, `method="post"`,
		`name="content"`, `name="author"`, `type="submit"`, `id="m-1"`, "#1", "Anonymous", "<title>TinyBoard</title>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index page missing %q", want)
		}
	}

	// /raw 把 Markdown 转成可读纯文本：原始 HTML 被丢弃，只保留可读文字，Content-Type 为 text/plain 且 nosniff。
	rec = doRequest(app, http.MethodGet, "/raw", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("/raw = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("/raw missing nosniff")
	}
	rawBody := rec.Body.String()
	for _, forbidden := range []string{"<script", "<img", "onerror="} {
		if strings.Contains(strings.ToLower(rawBody), forbidden) {
			t.Errorf("/raw contains raw HTML %q: %q", forbidden, rawBody)
		}
	}
	if !strings.Contains(rawBody, `& "quoted"`) {
		t.Errorf("/raw missing readable plain text content: %q", rawBody)
	}

	// JSON 接口返回转义后的合法 JSON，解码后仍是原始字符串。
	rec = doRequest(app, http.MethodGet, "/api/messages", nil, nil)
	msgs := decodeMessages(t, rec.Body.Bytes())
	if len(msgs) != 1 || msgs[0].Content != xss {
		t.Errorf("JSON content = %#v, want original xss text", msgs)
	}

	// 空白表单：返回校验错误，不写入数据库。
	rec = doRequestWith(app, http.MethodPost, "/messages", []byte(url.Values{"content": {" \n\t "}}.Encode()),
		map[string]string{"Content-Type": formCT}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "content must not be empty or whitespace-only") {
		t.Errorf("blank form = %d %q", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("count after blank form = %d, want 1", count)
	}

	// SQL 注入输入按普通文本保存，不执行、不破坏表结构。
	sqli := "'); DROP TABLE messages; --"
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte(sqli),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("sql injection submission status = %d, body = %q", rec.Code, rec.Body.String())
	}
	injected := decodeMessage(t, rec.Body.Bytes())
	if injected.Content != sqli {
		t.Errorf("sql injection content = %q, want %q", injected.Content, sqli)
	}
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte(`" OR 1=1 --`),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("second sql injection submission status = %d", rec.Code)
	}
	if count, err := store.CountMessages(t.Context()); err != nil || count != 3 {
		t.Errorf("count after SQLi inputs = %d, %v; want 3 and intact table", count, err)
	}
}

func TestIndexPagination(t *testing.T) {
	app, store, _ := newTestApp(t, func(cfg *Config) { cfg.PageSize = 2 })
	seedMessages(t, store, 5)

	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Index(body, "seed-5") > strings.Index(body, "seed-4") {
		t.Error("page 1 should list newest message (seed-5) before seed-4")
	}
	for _, want := range []string{"seed-5", "seed-4", "#5", "#4", `href="/?page=2"`, "5 total", "Page 1"} {
		if !strings.Contains(body, want) {
			t.Errorf("page 1 missing %q", want)
		}
	}
	for _, absent := range []string{"seed-3", `href="/?page=0"`, `href="/?page=3"`} {
		if strings.Contains(body, absent) {
			t.Errorf("page 1 should not contain %q", absent)
		}
	}

	rec = doRequest(app, http.MethodGet, "/?page=2", nil, nil)
	body = rec.Body.String()
	for _, want := range []string{"seed-3", "seed-2", `href="/?page=1"`, `href="/?page=3"`, "Page 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("page 2 missing %q", want)
		}
	}
	for _, absent := range []string{"seed-5", "seed-4", "seed-1"} {
		if strings.Contains(body, absent) {
			t.Errorf("page 2 should not contain %q", absent)
		}
	}

	rec = doRequest(app, http.MethodGet, "/?page=3", nil, nil)
	body = rec.Body.String()
	for _, want := range []string{"seed-1", `href="/?page=2"`, `<span class="disabled">Next →</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("page 3 missing %q", want)
		}
	}
	if strings.Contains(body, `href="/?page=4"`) {
		t.Error("last page must not link to a next page")
	}

	// 超出范围的页码：空状态与指向最后一页的上一页链接。
	rec = doRequest(app, http.MethodGet, "/?page=4", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("out-of-range page status = %d", rec.Code)
	}
	body = rec.Body.String()
	if !strings.Contains(body, "No messages on this page.") || !strings.Contains(body, `href="/?page=3"`) {
		t.Errorf("out-of-range page missing empty notice or clamped prev link")
	}
	if strings.Contains(body, `href="/?page=5"`) {
		t.Error("out-of-range page must not link to page 5")
	}

	for _, target := range []string{"/?page=0", "/?page=-1", "/?page=abc", "/?page=1.5"} {
		rec = doRequest(app, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", target, rec.Code)
		}
	}
}

func TestAdminDeleteAuthorization(t *testing.T) {
	const token = "super-secret-token"
	app, store, _ := newTestApp(t, func(cfg *Config) { cfg.AdminToken = token })
	seedMessages(t, store, 2)

	rec := doRequest(app, http.MethodDelete, "/api/messages/1", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("delete without auth status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "Bearer") {
		t.Errorf("WWW-Authenticate = %q", got)
	}
	if got := decodeAPIError(t, rec.Body.Bytes()); got != "unauthorized" {
		t.Errorf("error = %q", got)
	}

	badHeaders := []string{
		"Bearer wrong",
		"Basic " + token,
		"Bearer",
		"Bearer " + token + " extra",
		"bearer",
		"Bearer wrong-" + token,
	}
	for _, header := range badHeaders {
		rec = doRequest(app, http.MethodDelete, "/api/messages/1", nil, map[string]string{"Authorization": header})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q status = %d, want 401", header, rec.Code)
		}
		decodeAPIError(t, rec.Body.Bytes())
	}
	if count, _ := store.CountMessages(t.Context()); count != 2 {
		t.Fatalf("unauthorized deletes changed count to %d", count)
	}

	// Scheme 大小写不敏感，Token 使用恒定时间比较。
	rec = doRequest(app, http.MethodDelete, "/api/messages/1", nil,
		map[string]string{"Authorization": "bearer " + token})
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("authorized delete = %d %q, want 204 empty", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("count after delete = %d, want 1", count)
	}
	rec = doRequest(app, http.MethodGet, "/api/messages/1", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET deleted message status = %d, want 404", rec.Code)
	}

	auth := map[string]string{"Authorization": "Bearer " + token}
	rec = doRequest(app, http.MethodDelete, "/api/messages/1", nil, auth)
	if rec.Code != http.StatusNotFound {
		t.Errorf("delete missing message status = %d, want 404", rec.Code)
	}
	decodeAPIError(t, rec.Body.Bytes())

	for _, target := range []string{"/api/messages/abc", "/api/messages/0"} {
		rec = doRequest(app, http.MethodDelete, target, nil, auth)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s status = %d, want 400", target, rec.Code)
		}
	}

	rec = doRequest(app, http.MethodDelete, "/api/messages/2", nil, auth)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete second message status = %d", rec.Code)
	}
	// 删除后新留言不得复用已删除的 ID。
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte("after delete"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create after delete status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if msg := decodeMessage(t, rec.Body.Bytes()); msg.ID != 3 {
		t.Errorf("new message ID = %d, want 3 (no reuse)", msg.ID)
	}

	// 未配置 Token 时删除接口完全禁用，即使携带 Authorization 也返回 404。
	app2, store2, _ := newTestApp(t, nil)
	seedMessages(t, store2, 1)
	for _, header := range []string{"", "Bearer anything"} {
		headers := map[string]string{}
		if header != "" {
			headers["Authorization"] = header
		}
		rec = doRequest(app2, http.MethodDelete, "/api/messages/1", nil, headers)
		if rec.Code != http.StatusNotFound {
			t.Errorf("disabled delete with header %q status = %d, want 404", header, rec.Code)
		}
		decodeAPIError(t, rec.Body.Bytes())
	}
	if count, _ := store2.CountMessages(t.Context()); count != 1 {
		t.Errorf("disabled delete changed count to %d", count)
	}
}

func TestAdminWebDeleteForm(t *testing.T) {
	const token = "web-admin-secret"
	app, store, _ := newTestApp(t, func(cfg *Config) { cfg.AdminToken = token })
	seedMessages(t, store, 3)
	formCT := "application/x-www-form-urlencoded"

	// 主页面只增加“管理”入口，不直接显示管理表单或删除按钮。
	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `href="/admin"`) {
		t.Fatalf("index missing admin link: status=%d", rec.Code)
	}
	if strings.Contains(body, `action="/admin/delete"`) || strings.Contains(body, `name="token"`) {
		t.Error("public index must not render admin delete form")
	}

	rec = doRequest(app, http.MethodGet, "/admin", nil, nil)
	body = rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("GET /admin Content-Type = %q", got)
	}
	for _, want := range []string{
		`id="admin-form"`, `action="/admin/delete"`, `type="password"`, `name="token"`,
		`form="admin-form"`, `name="id" value="1"`, `href="/"`, "Anonymous",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /admin missing %q", want)
		}
	}
	if strings.Contains(body, token) {
		t.Error("GET /admin must never contain the configured admin token")
	}

	postForm := func(values url.Values, origin string) *httptest.ResponseRecorder {
		headers := map[string]string{"Content-Type": formCT}
		if origin != "" {
			headers["Origin"] = origin
		}
		return doRequestWith(app, http.MethodPost, "/admin/delete", []byte(values.Encode()), headers, nil)
	}

	// 错误 Token、缺少 Token、跨站提交均被拒绝且不删除留言。
	rec = postForm(url.Values{"token": {"wrong"}, "id": {"1"}}, "http://example.com")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "invalid admin token") {
		t.Errorf("wrong token = %d %q", rec.Code, rec.Body.String())
	}
	rec = postForm(url.Values{"id": {"1"}}, "")
	if rec.Code != http.StatusForbidden {
		t.Errorf("missing token = %d, want 403", rec.Code)
	}
	rec = postForm(url.Values{"token": {token}, "id": {"1"}}, "http://evil.example")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "cross-site request rejected") {
		t.Errorf("cross-site admin delete = %d %q", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 3 {
		t.Fatalf("rejected admin deletes changed count to %d", count)
	}

	// 正确 Token 删除成功，303 返回管理页。
	rec = postForm(url.Values{"token": {token}, "id": {"2"}, "page": {"1"}}, "http://example.com")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("valid admin delete = %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if count, _ := store.CountMessages(t.Context()); count != 2 {
		t.Errorf("count after admin delete = %d, want 2", count)
	}
	if _, err := store.GetMessage(t.Context(), 2); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted message 2 still exists: %v", err)
	}

	// 页码会被带回管理页；非法编号返回 400，不存在返回 404。
	rec = postForm(url.Values{"token": {token}, "id": {"1"}, "page": {"2"}}, "http://example.com")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin?page=2" {
		t.Errorf("paged admin delete = %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec = postForm(url.Values{"token": {token}, "id": {"abc"}, "page": {"1"}}, "http://example.com")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid id status = %d, want 400", rec.Code)
	}
	rec = postForm(url.Values{"token": {token}, "id": {"999"}, "page": {"1"}}, "http://example.com")
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing id status = %d, want 404", rec.Code)
	}

	// 管理页分页链接保持在 /admin；删除后 ID 不复用。
	rec = doRequest(app, http.MethodGet, "/admin?page=2", nil, nil)
	body = rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `href="/admin?page=1"`) || strings.Contains(body, `href="/?page=`) {
		t.Errorf("admin pager links wrong: status=%d body=%q", rec.Code, truncateForLog([]byte(body), 500))
	}
	rec = doRequest(app, http.MethodPost, "/api/messages", []byte("after web delete"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create after admin delete = %d %q", rec.Code, rec.Body.String())
	}
	if msg := decodeMessage(t, rec.Body.Bytes()); msg.ID != 4 {
		t.Errorf("new message ID = %d, want 4 (no reuse)", msg.ID)
	}
}

func TestAdminWebDisabledWithoutToken(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	seedMessages(t, store, 1)

	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	if body := rec.Body.String(); strings.Contains(body, `href="/admin"`) || strings.Contains(body, `action="/admin/delete"`) {
		t.Error("index must not expose admin UI when admin token is unset")
	}
	rec = doRequest(app, http.MethodGet, "/admin", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /admin without token status = %d, want 404", rec.Code)
	}
	rec = doRequest(app, http.MethodPost, "/admin/delete",
		[]byte(url.Values{"token": {"anything"}, "id": {"1"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST /admin/delete without configured token status = %d, want 404", rec.Code)
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("disabled web delete changed count to %d", count)
	}
}

func TestReadOnlyMode(t *testing.T) {
	cfg := baseTestConfig(t)
	cfg.AdminToken = "token"
	store := openTestStore(t, cfg.DBPath)
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.CreateMessage(t.Context(), "锁定前写入的留言", "管理员"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	cfg.ReadOnly = true
	app, err := NewApp(cfg, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Read-only mode") || !strings.Contains(body, "锁定前写入的留言") || !strings.Contains(body, "Author: 管理员") {
		t.Errorf("read-only index = %d, missing notice, message or author", rec.Code)
	}
	if strings.Contains(body, "<form") || strings.Contains(body, "<textarea") {
		t.Error("read-only page must not render submission form")
	}
	if rec := doRequest(app, http.MethodGet, "/raw", nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "锁定前写入的留言") {
		t.Errorf("read-only /raw = %d", rec.Code)
	}
	if rec := doRequest(app, http.MethodGet, "/api/count", nil, nil); rec.Body.String() != "{\"count\":1}\n" {
		t.Errorf("read-only count = %q", rec.Body.String())
	}

	rec = doRequest(app, http.MethodPost, "/api/messages", []byte("blocked"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("read-only API submit status = %d, want 403", rec.Code)
	}
	if got := decodeAPIError(t, rec.Body.Bytes()); got != "board is read-only" {
		t.Errorf("read-only API error = %q", got)
	}

	rec = doRequest(app, http.MethodPost, "/messages", []byte(url.Values{"content": {"blocked"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "board is read-only") {
		t.Errorf("read-only form submit = %d %q", rec.Code, rec.Body.String())
	}

	rec = doRequest(app, http.MethodDelete, "/api/messages/1", nil,
		map[string]string{"Authorization": "Bearer token"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("read-only delete status = %d, want 403", rec.Code)
	}
	rec = doRequest(app, http.MethodDelete, "/api/messages/1", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("read-only delete without auth status = %d, want 401", rec.Code)
	}

	// 只读模式下管理页面隐藏删除表单与按钮，表单删除也被拒绝。
	rec = doRequest(app, http.MethodGet, "/admin", nil, nil)
	adminBody := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(adminBody, "Read-only mode") || !strings.Contains(adminBody, "messages cannot be deleted") {
		t.Errorf("read-only admin page = %d, missing read-only notice", rec.Code)
	}
	if strings.Contains(adminBody, `action="/admin/delete"`) || strings.Contains(adminBody, `name="token"`) || strings.Contains(adminBody, `class="delete"`) {
		t.Error("read-only admin page must not render delete controls")
	}
	rec = doRequestWith(app, http.MethodPost, "/admin/delete",
		[]byte(url.Values{"token": {"token"}, "id": {"1"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "board is read-only") {
		t.Errorf("read-only admin form delete = %d %q, want 403", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("read-only mode changed count to %d", count)
	}
}

func TestCSRFProtection(t *testing.T) {
	app, store, _ := newTestApp(t, nil)

	cases := []struct {
		name    string
		headers map[string]string
		host    string
		allow   bool
	}{
		{"cross-site origin", map[string]string{"Origin": "https://evil.example"}, "", false},
		{"null origin", map[string]string{"Origin": "null"}, "", false},
		{"null origin same-origin fetch metadata", map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}, "", true},
		{"null origin same-site fetch metadata", map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-site"}, "", false},
		{"origin with path", map[string]string{"Origin": "https://example.com/path"}, "", false},
		{"origin lookalike", map[string]string{"Origin": "https://example.com.evil.example"}, "", false},
		{"cross-site referer", map[string]string{"Referer": "https://evil.example/page"}, "", false},
		{"sec-fetch cross-site", map[string]string{"Sec-Fetch-Site": "cross-site"}, "", false},
		{"cross-site wins over origin", map[string]string{"Origin": "http://example.com", "Sec-Fetch-Site": "cross-site"}, "", false},
		{"non-default port mismatch", map[string]string{"Origin": "http://example.com:8080"}, "", false},
		{"same origin http", map[string]string{"Origin": "http://example.com"}, "", true},
		{"same origin https behind proxy", map[string]string{"Origin": "https://example.com"}, "", true},
		{"default https port", map[string]string{"Origin": "https://example.com:443"}, "", true},
		{"default http port", map[string]string{"Origin": "http://example.com:80"}, "", true},
		{"same origin referer", map[string]string{"Referer": "http://example.com/some/page?x=1"}, "", true},
		{"same-origin fetch metadata", map[string]string{"Sec-Fetch-Site": "same-origin"}, "", true},
		{"custom host and port match", map[string]string{"Origin": "http://board.example:8080"}, "board.example:8080", true},
		{"custom host and port mismatch", map[string]string{"Origin": "http://board.example:9090"}, "board.example:8080", false},
		{"curl no origin or referer", map[string]string{}, "", true},
	}
	allowed := 0
	for i, tc := range cases {
		headers := map[string]string{"Content-Type": "text/plain"}
		for k, v := range tc.headers {
			headers[k] = v
		}
		body := []byte(fmt.Sprintf("csrf-case-%d", i))
		rec := doRequestWith(app, http.MethodPost, "/api/messages", body, headers, func(req *http.Request) {
			if tc.host != "" {
				req.Host = tc.host
			}
		})
		if tc.allow {
			allowed++
			if rec.Code != http.StatusCreated {
				t.Errorf("%s: status = %d, want 201; body = %q", tc.name, rec.Code, rec.Body.String())
			}
		} else {
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d, want 403; body = %q", tc.name, rec.Code, rec.Body.String())
			} else if got := decodeAPIError(t, rec.Body.Bytes()); got != "cross-site request rejected" {
				t.Errorf("%s: error = %q", tc.name, got)
			}
		}
	}
	if count, _ := store.CountMessages(t.Context()); int(count) != allowed {
		t.Errorf("stored count = %d, want %d allowed submissions", count, allowed)
	}

	// 浏览器表单入口同样拒绝跨站提交。
	rec := doRequestWith(app, http.MethodPost, "/messages",
		[]byte(url.Values{"content": {"csrf form"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://evil.example"}, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "cross-site request rejected") {
		t.Errorf("cross-site form = %d %q", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); int(count) != allowed {
		t.Errorf("cross-site form changed count to %d", count)
	}
}

func TestCSRFProtectionDisabledByConfig(t *testing.T) {
	const token = "token"
	app, store, _ := newTestApp(t, func(cfg *Config) {
		cfg.CSRFProtection = false
		cfg.AdminToken = token
	})

	// 关闭跨站校验后，带跨站 Origin/Sec-Fetch-Site 的 API 和网页提交均可通过。
	rec := doRequestWith(app, http.MethodPost, "/api/messages", []byte("csrf disabled api"),
		map[string]string{
			"Content-Type":   "text/plain",
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
		}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("API with CSRF disabled = %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequestWith(app, http.MethodPost, "/messages",
		[]byte(url.Values{"content": {"csrf disabled form"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
		}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("form with CSRF disabled = %d %q", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 2 {
		t.Fatalf("count with CSRF disabled = %d, want 2", count)
	}

	// 关闭 CSRF 不会绕过管理员 Token 校验。
	rec = doRequestWith(app, http.MethodPost, "/admin/delete",
		[]byte(url.Values{"token": {"wrong"}, "id": {"1"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
		}, nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "invalid admin token") {
		t.Fatalf("admin wrong token with CSRF disabled = %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequestWith(app, http.MethodPost, "/admin/delete",
		[]byte(url.Values{"token": {token}, "id": {"1"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
		}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("admin delete with CSRF disabled = %d %q", rec.Code, rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("count after admin delete = %d, want 1", count)
	}
}

func TestBrowserFormWithNullOriginSameOriginFetchMetadata(t *testing.T) {
	app, store, _ := newTestApp(t, nil)

	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("GET / Referrer-Policy = %q, want same-origin", got)
	}

	// 浏览器在严格 Referrer 策略下同源表单 POST 可能发送 Origin: null + Sec-Fetch-Site: same-origin。
	rec = doRequestWith(app, http.MethodPost, "/messages",
		[]byte(url.Values{"content": {"browser form with null origin"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "null",
			"Sec-Fetch-Site": "same-origin",
			"Sec-Fetch-Mode": "navigate",
			"Sec-Fetch-Dest": "document",
			"Sec-Fetch-User": "?1",
		}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?page=1#m-1" {
		t.Fatalf("browser form POST = %d Location=%q body=%q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("stored count = %d, want 1", count)
	}
}

func postTextFrom(app *App, remoteAddr, body string, extra map[string]string) *httptest.ResponseRecorder {
	headers := map[string]string{"Content-Type": "text/plain"}
	for k, v := range extra {
		headers[k] = v
	}
	return doRequestWith(app, http.MethodPost, "/api/messages", []byte(body), headers, func(req *http.Request) {
		req.RemoteAddr = remoteAddr
	})
}

func requireRetryAfter(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	raw := rec.Header().Get("Retry-After")
	if raw == "" {
		t.Fatal("429 response missing Retry-After header")
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs < 1 {
		t.Errorf("Retry-After = %q, want integer >= 1", raw)
	}
}

func TestWriteRateLimit(t *testing.T) {
	app, store, _ := newTestApp(t, func(cfg *Config) { cfg.RateLimit = 100 * time.Millisecond })

	rec := postTextFrom(app, "192.0.2.1:1000", "one", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first submit status = %d, body = %q", rec.Code, rec.Body.String())
	}
	rec = postTextFrom(app, "192.0.2.1:1001", "two", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second submit status = %d, want 429", rec.Code)
	}
	requireRetryAfter(t, rec)
	if got := decodeAPIError(t, rec.Body.Bytes()); got != "rate limit exceeded" {
		t.Errorf("429 error = %q", got)
	}
	if count, _ := store.CountMessages(t.Context()); count != 1 {
		t.Errorf("count after limited submit = %d, want 1", count)
	}

	// 浏览器表单入口共用同一写入限流器。
	rec = doRequestWith(app, http.MethodPost, "/messages",
		[]byte(url.Values{"content": {"form limited"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, func(req *http.Request) {
			req.RemoteAddr = "192.0.2.1:1002"
		})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "rate limit exceeded") {
		t.Errorf("limited form = %d %q", rec.Code, rec.Body.String())
	}
	requireRetryAfter(t, rec)

	// 其他 IP 不受影响。
	rec = postTextFrom(app, "192.0.2.2:2000", "other ip", nil)
	if rec.Code != http.StatusCreated {
		t.Errorf("other IP status = %d, want 201", rec.Code)
	}
	if count, _ := store.CountMessages(t.Context()); count != 2 {
		t.Fatalf("count after other IP = %d, want 2", count)
	}

	// 等待一个间隔后恢复。
	time.Sleep(130 * time.Millisecond)
	rec = postTextFrom(app, "192.0.2.1:1003", "after wait", nil)
	if rec.Code != http.StatusCreated {
		t.Errorf("submit after interval status = %d, want 201", rec.Code)
	}
	if count, _ := store.CountMessages(t.Context()); count != 3 {
		t.Errorf("count after wait = %d, want 3", count)
	}
}

func TestWriteRateLimitTrustedProxyHandling(t *testing.T) {
	trusted, err := parseTrustedProxies("192.0.2.0/24")
	if err != nil {
		t.Fatalf("parse trusted proxies: %v", err)
	}
	app, store, _ := newTestApp(t, func(cfg *Config) {
		cfg.RateLimit = 10 * time.Second
		cfg.TrustedProxies = trusted
	})

	proxyPost := func(remote, xff, body string) *httptest.ResponseRecorder {
		var extra map[string]string
		if xff != "" {
			extra = map[string]string{"X-Forwarded-For": xff}
		}
		return postTextFrom(app, remote, body, extra)
	}

	steps := []struct {
		name     string
		remote   string
		xff      string
		wantCode int
	}{
		{"client 1 first", "192.0.2.10:4000", "198.51.100.1", 201},
		{"client 1 second", "192.0.2.10:4001", "198.51.100.1", 429},
		{"client 2 first", "192.0.2.10:4002", "198.51.100.2", 201},
		{"spoofed left entry ignored", "192.0.2.10:4003", "203.0.113.9, 198.51.100.1", 429},
		{"malformed xff falls back to peer", "192.0.2.10:4004", "garbage", 201},
		{"malformed xff again", "192.0.2.10:4005", "garbage", 429},
		{"skip trusted hop", "192.0.2.10:4006", "198.51.100.3, 192.0.2.20", 201},
		{"skip trusted hop with spoof", "192.0.2.10:4007", "203.0.113.9, 198.51.100.3, 192.0.2.20", 429},
		{"untrusted peer ignores xff", "198.51.100.55:5000", "198.51.100.1", 201},
		{"untrusted peer ignores other xff", "198.51.100.55:5001", "198.51.100.99", 429},
	}
	for _, step := range steps {
		rec := proxyPost(step.remote, step.xff, step.name)
		if rec.Code != step.wantCode {
			t.Errorf("%s: status = %d, want %d; body = %q", step.name, rec.Code, step.wantCode, rec.Body.String())
		}
		if rec.Code == http.StatusTooManyRequests {
			requireRetryAfter(t, rec)
		}
	}
	if count, _ := store.CountMessages(t.Context()); count != 5 {
		t.Errorf("count = %d, want 5 allowed submissions", count)
	}
}

func TestReadRateLimitIsIndependent(t *testing.T) {
	app, _, _ := newTestApp(t, func(cfg *Config) {
		cfg.RateLimit = 10 * time.Second
		cfg.ReadRateLimit = 0.001 // 极慢补充，确保测试期间令牌不会恢复
		cfg.ReadBurst = 1
	})

	// 第一次读取消耗唯一令牌。
	if rec := doRequest(app, http.MethodGet, "/latest", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("first /latest = %d, want 204", rec.Code)
	}
	rec := doRequest(app, http.MethodGet, "/latest", nil, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second /latest = %d, want 429", rec.Code)
	}
	requireRetryAfter(t, rec)
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("read-limited /latest Content-Type = %q", got)
	}

	rec = doRequest(app, http.MethodGet, "/api/count", nil, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("read-limited /api/count = %d, want 429", rec.Code)
	}
	requireRetryAfter(t, rec)
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("read-limited API Content-Type = %q, want JSON", got)
	}
	decodeAPIError(t, rec.Body.Bytes())

	// 运维接口与静态资源不受读取限流影响。
	for _, target := range []string{"/healthz", "/readyz", "/static/style.css"} {
		if rec := doRequest(app, http.MethodGet, target, nil, nil); rec.Code != http.StatusOK {
			t.Errorf("%s should bypass read limit, status = %d", target, rec.Code)
		}
	}

	// 写入限流器独立：同一 IP 仍可完成第一次提交，随后才触发写入限流。
	rec = postTextFrom(app, "192.0.2.1:1234", "write one", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first write after read limit = %d, want 201; body = %q", rec.Code, rec.Body.String())
	}
	rec = postTextFrom(app, "192.0.2.1:1235", "write two", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second write = %d, want 429", rec.Code)
	}
	requireRetryAfter(t, rec)
}

func TestRateLimitsCanBeDisabled(t *testing.T) {
	app, _, cfg := newTestApp(t, nil)
	if cfg.RateLimit != 0 || cfg.ReadRateLimit != 0 {
		t.Fatal("test config should disable rate limits")
	}
	for i := 0; i < 4; i++ {
		rec := postTextFrom(app, "192.0.2.1:1234", fmt.Sprintf("msg-%d", i), nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("submit %d status = %d, want 201", i, rec.Code)
		}
		if rec := doRequest(app, http.MethodGet, "/raw", nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("read %d status = %d, want 200", i, rec.Code)
		}
	}
}

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	checks := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	for name, want := range checks {
		if got := h.Get(name); got != want {
			t.Errorf("header %s = %q, want %q", name, got, want)
		}
	}
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "img-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy = %q", csp)
	}
	if got := h.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("CORS header should not be set by default, got %q", got)
	}
}

func TestSecurityHeadersHealthReadyAndRecovery(t *testing.T) {
	app, _, _ := newTestApp(t, nil)

	rec := doRequest(app, http.MethodGet, "/healthz", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("/healthz = %d %q", rec.Code, rec.Body.String())
	}
	assertSecurityHeaders(t, rec.Header())
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/healthz Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	rec = doRequest(app, http.MethodGet, "/readyz", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("/readyz = %d %q", rec.Code, rec.Body.String())
	}
	assertSecurityHeaders(t, rec.Header())

	rec = doRequest(app, http.MethodGet, "/static/style.css", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Errorf("stylesheet = %d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	assertSecurityHeaders(t, rec.Header())

	rec = doRequest(app, http.MethodGet, "/does-not-exist", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown path status = %d, want 404", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())

	// 数据库关闭后 /readyz 返回 503，/healthz 仍为 200；接口不泄漏内部错误信息。
	cfg := baseTestConfig(t)
	store := openTestStore(t, cfg.DBPath)
	closedApp, err := NewApp(cfg, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	rec = doRequest(closedApp, http.MethodGet, "/readyz", nil, nil)
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "not ready\n" {
		t.Errorf("closed DB /readyz = %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(closedApp, http.MethodGet, "/healthz", nil, nil)
	if rec.Code != http.StatusOK {
		t.Errorf("closed DB /healthz = %d, want 200", rec.Code)
	}
	rec = doRequest(closedApp, http.MethodGet, "/api/count", nil, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("closed DB /api/count = %d, want 500", rec.Code)
	}
	if got := strings.ToLower(rec.Body.String()); strings.Contains(got, "closed") || strings.Contains(got, "sql") || strings.Contains(got, "/") {
		t.Errorf("internal error leaked to client: %q", rec.Body.String())
	}
	decodeAPIError(t, rec.Body.Bytes())

	// 数据库不可写时必须返回错误，不能假装发布成功。
	rec = doRequest(closedApp, http.MethodPost, "/api/messages", []byte("must not succeed"),
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("closed DB POST status = %d, want 500 (must not return 201)", rec.Code)
	}
	if got := decodeAPIError(t, rec.Body.Bytes()); got != "internal server error" {
		t.Errorf("closed DB POST error = %q", got)
	}

	// panic recovery：日志记录 panic，客户端只看到通用 500 与安全头。
	var logBuf bytes.Buffer
	logger := newLogger(slog.LevelDebug, &logBuf)
	bare := &App{logger: logger}
	panicking := bare.wrapMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom-secret-detail")
	}))
	rec = httptest.NewRecorder()
	panicking.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "internal server error\n" {
		t.Errorf("panic response = %d %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "boom-secret-detail") {
		t.Error("panic detail leaked to client")
	}
	assertSecurityHeaders(t, rec.Header())
	if logs := logBuf.String(); !strings.Contains(logs, "panic recovered") || !strings.Contains(logs, "boom-secret-detail") {
		t.Errorf("panic was not logged with detail: %q", logs)
	}

	// 已写出响应后 panic：中止连接（ErrAbortHandler），避免把截断内容当成完整响应。
	late := bare.wrapMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial")
		panic("late-panic")
	}))
	rec = httptest.NewRecorder()
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		late.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/late", nil))
	}()
	if recovered != http.ErrAbortHandler {
		t.Errorf("panic after headers recovered as %v, want http.ErrAbortHandler", recovered)
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "partial" {
		t.Errorf("late panic partial response = %d %q", rec.Code, rec.Body.String())
	}
}

func TestLoggingDoesNotLeakSensitiveData(t *testing.T) {
	var logBuf bytes.Buffer
	cfg := baseTestConfig(t)
	const adminToken = "ADMIN_SECRET_TOKEN_123"
	const secretBody = "PRIVATE_MESSAGE_BODY_98765"
	cfg.AdminToken = adminToken
	store := openTestStore(t, cfg.DBPath)
	t.Cleanup(func() { _ = store.Close() })
	app, err := NewApp(cfg, store, newLogger(slog.LevelDebug, &logBuf))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	const remoteIP = "203.0.113.77"
	rec := doRequestWith(app, http.MethodPost, "/api/messages", []byte(secretBody),
		map[string]string{"Content-Type": "text/plain"}, func(req *http.Request) {
			req.RemoteAddr = remoteIP + ":4567"
		})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %q", rec.Code, rec.Body.String())
	}
	rec = doRequestWith(app, http.MethodDelete, "/api/messages/999", nil,
		map[string]string{"Authorization": "Bearer " + adminToken}, func(req *http.Request) {
			req.RemoteAddr = remoteIP + ":4568"
		})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d", rec.Code)
	}
	rec = doRequest(app, http.MethodGet, "/healthz", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}

	logs := logBuf.String()
	for _, forbidden := range []string{secretBody, adminToken, remoteIP} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("logs leaked %q:\n%s", forbidden, logs)
		}
	}
	for _, required := range []string{"time=", "level=INFO", "msg=request", "path=/api/messages", "status=201", "level=DEBUG", "path=/healthz"} {
		if !strings.Contains(logs, required) {
			t.Errorf("logs missing %q:\n%s", required, logs)
		}
	}
}

func TestCanceledRequestDoesNotCreateMessage(t *testing.T) {
	app, store, _ := newTestApp(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader("canceled api"))
	req.Header.Set("Content-Type", "text/plain")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)

	formBody := url.Values{"content": {"canceled form"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/messages", strings.NewReader(formBody))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(ctx)
	rec = httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)

	if count, err := store.CountMessages(context.Background()); err != nil || count != 0 {
		t.Errorf("canceled requests created %d messages (err=%v), want 0", count, err)
	}
}

func TestFaviconAssets(t *testing.T) {
	app, _, _ := newTestApp(t, nil)
	cases := []struct {
		path        string
		contentType string
		marker      string
	}{
		{"/static/favicon.svg", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"`},
		{"/favicon.ico", "image/x-icon", "\x00\x00\x01\x00"},
	}
	for _, tc := range cases {
		rec := doRequest(app, http.MethodGet, tc.path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.contentType {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.path, got, tc.contentType)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=3600" {
			t.Errorf("GET %s Cache-Control = %q", tc.path, got)
		}
		if len(rec.Body.Bytes()) == 0 || !strings.Contains(rec.Body.String(), tc.marker) {
			t.Errorf("GET %s body missing expected icon marker", tc.path)
		}
	}
	for _, name := range []string{"templates/index.html", "templates/skill.html"} {
		data, err := assets.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, want := range []string{
			`<link rel="icon" href="/favicon.ico" sizes="any">`,
			`<link rel="icon" type="image/svg+xml" href="/static/favicon.svg">`,
		} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
	}
}

func TestEmbeddedAssetsSizeAndConstraints(t *testing.T) {
	htmlBytes, err := assets.ReadFile("templates/index.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	cssBytes, err := assets.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read css: %v", err)
	}
	total := len(htmlBytes) + len(cssBytes)
	t.Logf("embedded assets: index.html=%d bytes, style.css=%d bytes, total=%d bytes", len(htmlBytes), len(cssBytes), total)
	if total >= 15*1024 {
		t.Errorf("embedded HTML+CSS = %d bytes, want < 15KB", total)
	}

	html := string(htmlBytes)
	for _, want := range []string{
		`lang="en"`, `name="viewport"`, `href="/static/style.css?v={{.AssetVersion}}"`, `action="/messages"`, `method="post"`,
		`name="content"`, `name="author"`, `href="/raw"`, `href="/api/messages"`, `href="/skill"`, `type="submit"`,
		`action="/admin/delete"`, `href="/admin"`, `href="/static/katex/katex.min.css"`, `href="/static/highlight.css?v={{.AssetVersion}}"`,
		`src="/static/katex/katex.min.js" defer`, `src="/static/math.js?v={{.AssetVersion}}" defer`, `{{markdown .Content}}`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("template missing %q", want)
		}
	}
	for _, forbidden := range []string{"<script>", "javascript:", "http://", "https://", "onclick=", "cdn"} {
		if strings.Contains(strings.ToLower(html), forbidden) {
			t.Errorf("template contains forbidden %q", forbidden)
		}
	}

	css := string(cssBytes)
	for _, want := range []string{"prefers-color-scheme: dark", "max-width: 760px", "overflow-wrap: anywhere", "#ffffff", "#111111", ".markdown pre", ".math-display", ".math-inline"} {
		if !strings.Contains(css, want) {
			t.Errorf("stylesheet missing %q", want)
		}
	}
	for _, forbidden := range []string{"@import", "url(", "gradient", "animation", "transition", "box-shadow", "text-shadow", "http://", "https://"} {
		if strings.Contains(strings.ToLower(css), forbidden) {
			t.Errorf("stylesheet contains forbidden %q", forbidden)
		}
	}
}
