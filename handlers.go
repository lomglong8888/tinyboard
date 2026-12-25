package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed templates/index.html templates/skill.html static/style.css static/math.js static/admin.js static/favicon.svg static/favicon.ico static/katex skill/SKILL.md
var assets embed.FS

const (
	normalWriteTimeout = 30 * time.Second
	streamWriteTimeout = 60 * time.Second
	readyTimeout       = 2 * time.Second
	maxAuthorLength    = 50
)

// App 持有 HTTP 处理器所需的依赖与限流器。
type App struct {
	cfg          Config
	store        *Store
	logger       *slog.Logger
	tmpl         *template.Template
	markdown     *markdownRenderer
	styleCSS     []byte
	highlightCSS []byte
	mathJS       []byte
	adminJS      []byte
	katexFS      fs.FS
	faviconSVG   []byte
	faviconICO   []byte
	skillMD      []byte
	writeLimiter *TokenBucketLimiter
	readLimiter  *TokenBucketLimiter
	handler      http.Handler
}

// NewApp 解析嵌入的模板与静态资源，并构建路由。
func NewApp(cfg Config, store *Store, logger *slog.Logger) (*App, error) {
	if store == nil {
		return nil, errors.New("store must not be nil")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	md := newMarkdownRenderer()
	funcs := template.FuncMap{
		"markdown": func(s string) template.HTML { return md.Render(s) },
	}
	tmpl, err := template.New("tinyboard").Funcs(funcs).ParseFS(assets, "templates/index.html", "templates/skill.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	styleCSS, err := assets.ReadFile("static/style.css")
	if err != nil {
		return nil, fmt.Errorf("read embedded stylesheet: %w", err)
	}
	highlightCSS, err := buildHighlightCSS()
	if err != nil {
		return nil, fmt.Errorf("build syntax highlight stylesheet: %w", err)
	}
	mathJS, err := assets.ReadFile("static/math.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded math script: %w", err)
	}
	adminJS, err := assets.ReadFile("static/admin.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded admin script: %w", err)
	}
	katexFS, err := fs.Sub(assets, "static/katex")
	if err != nil {
		return nil, fmt.Errorf("open embedded KaTeX assets: %w", err)
	}
	faviconSVG, err := assets.ReadFile("static/favicon.svg")
	if err != nil {
		return nil, fmt.Errorf("read embedded SVG favicon: %w", err)
	}
	faviconICO, err := assets.ReadFile("static/favicon.ico")
	if err != nil {
		return nil, fmt.Errorf("read embedded ICO favicon: %w", err)
	}
	skillMD, err := assets.ReadFile("skill/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("read embedded skill document: %w", err)
	}

	a := &App{
		cfg:          cfg,
		store:        store,
		logger:       logger,
		tmpl:         tmpl,
		markdown:     md,
		styleCSS:     styleCSS,
		highlightCSS: highlightCSS,
		mathJS:       mathJS,
		adminJS:      adminJS,
		katexFS:      katexFS,
		faviconSVG:   faviconSVG,
		faviconICO:   faviconICO,
		skillMD:      skillMD,
	}
	if cfg.RateLimit > 0 {
		a.writeLimiter = NewTokenBucketLimiter(1/cfg.RateLimit.Seconds(), 1, maxLimiterEntries)
	}
	if cfg.ReadRateLimit > 0 {
		burst := cfg.ReadBurst
		if burst < 1 {
			burst = 1
		}
		a.readLimiter = NewTokenBucketLimiter(cfg.ReadRateLimit, burst, maxLimiterEntries)
	}
	a.handler = a.wrapMiddleware(a.buildMux())
	return a, nil
}

// Handler 返回带中间件的完整 HTTP 处理器。
func (a *App) Handler() http.Handler {
	return a.handler
}

func (a *App) buildMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.withReadLimit(a.handleIndex))
	mux.HandleFunc("POST /messages", a.handlePostForm)
	mux.HandleFunc("GET /admin", a.withReadLimit(a.handleAdmin))
	mux.HandleFunc("POST /admin/delete", a.handleAdminDelete)
	mux.HandleFunc("GET /raw", a.withReadLimit(a.handleRaw))
	mux.HandleFunc("GET /latest", a.withReadLimit(a.handleLatest))
	mux.HandleFunc("GET /skill", a.withReadLimit(a.handleSkill))
	mux.HandleFunc("GET /skill.md", a.withReadLimit(a.handleSkillMarkdown))

	mux.HandleFunc("GET /api/messages", a.withReadLimit(a.handleAPIList))
	mux.HandleFunc("POST /api/messages", a.handleAPICreate)
	mux.HandleFunc("GET /api/messages/latest", a.withReadLimit(a.handleAPILatest))
	mux.HandleFunc("GET /api/messages/{id}", a.withReadLimit(a.handleAPIGet))
	mux.HandleFunc("DELETE /api/messages/{id}", a.handleAPIDelete)
	mux.HandleFunc("GET /api/count", a.withReadLimit(a.handleAPICount))
	mux.HandleFunc("/api", a.handleAPIUnmatched)
	mux.HandleFunc("/api/", a.handleAPIUnmatched)

	mux.HandleFunc("GET /healthz", a.handleHealthz)
	mux.HandleFunc("GET /readyz", a.handleReadyz)
	mux.HandleFunc("GET /static/style.css", a.handleStyle)
	mux.HandleFunc("GET /static/highlight.css", a.handleHighlightCSS)
	mux.HandleFunc("GET /static/math.js", a.handleMathJS)
	mux.HandleFunc("GET /static/admin.js", a.handleAdminJS)
	mux.HandleFunc("GET /static/katex/{path...}", a.handleKatexAsset)
	mux.HandleFunc("GET /static/favicon.svg", a.handleFaviconSVG)
	mux.HandleFunc("GET /favicon.ico", a.handleFaviconICO)
	return mux
}

// withReadLimit 为读取接口应用独立的读取限流策略。
func (a *App) withReadLimit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.readLimiter != nil {
			allowed, retry := a.readLimiter.Allow(a.clientIP(r))
			if !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retry)))
				if strings.HasPrefix(r.URL.Path, "/api/") {
					writeAPIError(w, http.StatusTooManyRequests, "rate limit exceeded")
				} else {
					http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				}
				return
			}
		}
		next(w, r)
	}
}

// admitWrite 是所有留言提交入口共用的只读检查、跨站检查与写入限流逻辑。
func (a *App) admitWrite(w http.ResponseWriter, r *http.Request, api bool) bool {
	reject := func(status int, message string) {
		if api {
			writeAPIError(w, status, message)
		} else {
			http.Error(w, message, status)
		}
	}
	if a.cfg.ReadOnly {
		reject(http.StatusForbidden, "board is read-only")
		return false
	}
	if a.cfg.CSRFProtection && isCrossSiteRequest(r) {
		reject(http.StatusForbidden, "cross-site request rejected")
		return false
	}
	if a.writeLimiter != nil {
		allowed, retry := a.writeLimiter.Allow(a.clientIP(r))
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retry)))
			reject(http.StatusTooManyRequests, "rate limit exceeded")
			return false
		}
	}
	return true
}

type apiErrorBody struct {
	Error string `json:"error"`
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiErrorBody{Error: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

func (a *App) writeDBError(w http.ResponseWriter, r *http.Request, err error, op string, api bool) {
	if r.Context().Err() != nil {
		return
	}
	status := dbHTTPStatus(err)
	a.logger.Error("database operation failed", "op", op, "error", err, "status", status)
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
		if api {
			writeAPIError(w, status, "storage temporarily unavailable")
		} else {
			http.Error(w, "storage temporarily unavailable", status)
		}
		return
	}
	if api {
		writeAPIError(w, status, "internal server error")
	} else {
		http.Error(w, "internal server error", status)
	}
}

type contentError struct {
	message string
}

func (e *contentError) Error() string { return e.message }

// validateContent 统一校验所有入口的留言内容，返回规范化后的文本。
func validateContent(raw string, maxLength int) (string, *contentError) {
	if !utf8.ValidString(raw) {
		return "", &contentError{message: "content must be valid UTF-8"}
	}
	content := strings.ReplaceAll(raw, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if strings.ContainsRune(content, '\x00') {
		return "", &contentError{message: "content must not contain NUL characters"}
	}
	if strings.TrimSpace(content) == "" {
		return "", &contentError{message: "content must not be empty or whitespace-only"}
	}
	if utf8.RuneCountInString(content) > maxLength {
		return "", &contentError{message: fmt.Sprintf("content exceeds maximum length of %d characters", maxLength)}
	}
	return content, nil
}

// validateAuthor 校验可选发帖人名称：去除首尾空白，空值表示匿名；
// 限制为单行纯文本，拒绝控制字符、双向控制符和超长名称。
func validateAuthor(raw string) (string, *contentError) {
	if !utf8.ValidString(raw) {
		return "", &contentError{message: "author must be valid UTF-8"}
	}
	author := strings.TrimSpace(raw)
	if author == "" {
		return "", nil
	}
	if utf8.RuneCountInString(author) > maxAuthorLength {
		return "", &contentError{message: fmt.Sprintf("author exceeds maximum length of %d characters", maxAuthorLength)}
	}
	for _, r := range author {
		if unicode.IsControl(r) || isBidiControl(r) {
			return "", &contentError{message: "author must be single-line without control characters"}
		}
	}
	return author, nil
}

func (a *App) maxBodyBytes() int64 {
	limit := int64(a.cfg.MaxLength)*16 + 1024
	if limit < 64<<10 {
		limit = 64 << 10
	}
	return limit
}

// ---------- 浏览器页面 ----------

type indexData struct {
	Title           string
	Messages        []Message
	Page            int64
	TotalPages      int64
	Total           int64
	PrevPage        int64
	NextPage        int64
	ShowPager       bool
	MaxLength       int
	MaxAuthorLength int
	ReadOnly        bool
	AdminEnabled    bool
	AdminMode       bool
	AssetVersion    string
}

func parsePageParam(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 1, nil
	}
	page, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || page < 1 {
		return 0, errors.New("page must be a positive integer")
	}
	return page, nil
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	a.renderIndex(w, r, false)
}

func (a *App) handleAdmin(w http.ResponseWriter, r *http.Request) {
	// 未配置管理 Token 时不暴露管理页面。
	if a.cfg.AdminToken == "" {
		http.NotFound(w, r)
		return
	}
	a.renderIndex(w, r, true)
}

func (a *App) renderIndex(w http.ResponseWriter, r *http.Request, adminMode bool) {
	page, err := parsePageParam(r.URL.Query().Get("page"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	total, err := a.store.CountMessages(ctx)
	if err != nil {
		a.writeDBError(w, r, err, "count messages for index", false)
		return
	}
	totalPages := int64(0)
	if total > 0 {
		totalPages = (total + int64(a.cfg.PageSize) - 1) / int64(a.cfg.PageSize)
	}

	msgs := []Message{}
	if totalPages > 0 && page <= totalPages {
		offset := (page - 1) * int64(a.cfg.PageSize)
		msgs, err = a.store.ListPage(ctx, int64(a.cfg.PageSize), offset)
		if err != nil {
			a.writeDBError(w, r, err, "list page", false)
			return
		}
	}

	var prevPage, nextPage int64
	if page > 1 {
		prevPage = page - 1
		if totalPages > 0 && prevPage > totalPages {
			prevPage = totalPages
		}
		if prevPage < 1 {
			prevPage = 1
		}
	}
	if page < totalPages {
		nextPage = page + 1
	}

	data := indexData{
		Title:           a.cfg.Title,
		Messages:        msgs,
		Page:            page,
		TotalPages:      totalPages,
		Total:           total,
		PrevPage:        prevPage,
		NextPage:        nextPage,
		ShowPager:       totalPages > 1 || page > 1,
		MaxLength:       a.cfg.MaxLength,
		MaxAuthorLength: maxAuthorLength,
		ReadOnly:        a.cfg.ReadOnly,
		AdminEnabled:    a.cfg.AdminToken != "",
		AdminMode:       adminMode,
		AssetVersion:    version,
	}

	var buf bytes.Buffer
	if err := a.tmpl.ExecuteTemplate(&buf, "index.html", data); err != nil {
		a.logger.Error("render index template failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(buf.Bytes()); err != nil {
		a.logger.Debug("write index response failed", "error", err)
	}
}

func (a *App) handlePostForm(w http.ResponseWriter, r *http.Request) {
	if !a.admitWrite(w, r, false) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.maxBodyBytes())
	if err := r.ParseForm(); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}
	content, cerr := validateContent(r.PostForm.Get("content"), a.cfg.MaxLength)
	if cerr != nil {
		http.Error(w, cerr.message, http.StatusBadRequest)
		return
	}
	author, aerr := validateAuthor(r.PostForm.Get("author"))
	if aerr != nil {
		http.Error(w, aerr.message, http.StatusBadRequest)
		return
	}
	msg, err := a.store.CreateMessage(r.Context(), content, author)
	if err != nil {
		a.writeDBError(w, r, err, "create message from form", false)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/?page=1#m-%d", msg.ID), http.StatusSeeOther)
}

// ---------- 纯文本接口 ----------

type listParams struct {
	query  ListQuery
	format string
}

func parseListParams(values url.Values, allowFormat bool) (listParams, error) {
	var p listParams
	hasLimit := false
	hasAfter := false

	if _, ok := values["limit"]; ok {
		raw := strings.TrimSpace(values.Get("limit"))
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return listParams{}, errors.New("limit must be a positive integer")
		}
		p.query.Limit = n
		hasLimit = true
	}
	if _, ok := values["after"]; ok {
		raw := strings.TrimSpace(values.Get("after"))
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return listParams{}, errors.New("after must be a non-negative integer")
		}
		p.query.After = n
		hasAfter = true
	}

	order := strings.ToLower(strings.TrimSpace(values.Get("order")))
	switch order {
	case "":
		// 默认升序；带 limit 且未指定 after/order 时取最新 limit 条并升序返回。
		if hasLimit && !hasAfter {
			p.query.Latest = true
		}
	case "asc":
		// 显式 asc：从头开始取前 limit 条。
	case "desc":
		p.query.Desc = true
	default:
		return listParams{}, errors.New("order must be asc or desc")
	}

	if allowFormat {
		format := strings.ToLower(strings.TrimSpace(values.Get("format")))
		switch format {
		case "":
		case "content":
			p.format = "content"
		default:
			return listParams{}, errors.New("format must be content")
		}
	}
	return p, nil
}

// sanitizeForTerminal 处理可能影响终端显示的控制字符：
// 保留换行与制表符，其余 C0/C1 控制字符以及双向文本控制符替换为 U+FFFD。
func sanitizeForTerminal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == utf8.RuneError:
			b.WriteRune(utf8.RuneError)
		case unicode.IsControl(r) || isBidiControl(r):
			b.WriteRune('\uFFFD')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isBidiControl(r rune) bool {
	switch r {
	case 0x061C, 0x200E, 0x200F, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E,
		0x2066, 0x2067, 0x2068, 0x2069:
		return true
	}
	return false
}

func touchStreamDeadline(rc *http.ResponseController) {
	// 若底层连接不支持设置写超时（例如测试用 ResponseRecorder），后续 Write 会处理错误。
	if err := rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return
	}
}

func flushStream(rc *http.ResponseController) error {
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

type writeError struct {
	err error
}

func (e *writeError) Error() string { return "write response: " + e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

func (a *App) handleRaw(w http.ResponseWriter, r *http.Request) {
	params, err := parseListParams(r.URL.Query(), true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	contentOnly := params.format == "content"
	rc := http.NewResponseController(w)
	started := false

	streamErr := a.store.StreamMessages(r.Context(), params.query, func(batch []Message) error {
		var b strings.Builder
		for _, m := range batch {
			if contentOnly {
				b.WriteString(sanitizeForTerminal(m.Content))
			} else {
				b.WriteByte('[')
				b.WriteString(strconv.FormatInt(m.ID, 10))
				b.WriteString("] ")
				b.WriteString(m.CreatedAt)
				if m.Author != "" {
					b.WriteString(" Author: ")
					b.WriteString(sanitizeForTerminal(m.Author))
				}
				b.WriteByte('\n')
				b.WriteString(sanitizeForTerminal(m.Content))
			}
			b.WriteString("\n\n")
		}
		if !started {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			touchStreamDeadline(rc)
			w.WriteHeader(http.StatusOK)
			started = true
		}
		touchStreamDeadline(rc)
		if _, err := io.WriteString(w, b.String()); err != nil {
			return &writeError{err: err}
		}
		if err := flushStream(rc); err != nil {
			return &writeError{err: err}
		}
		return nil
	})

	if streamErr == nil {
		if !started {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			touchStreamDeadline(rc)
			w.WriteHeader(http.StatusOK)
		}
		return
	}
	if r.Context().Err() != nil {
		return
	}
	var we *writeError
	if errors.As(streamErr, &we) {
		if started {
			panic(http.ErrAbortHandler)
		}
		a.logger.Warn("raw response write failed", "error", we.err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if !started {
		a.writeDBError(w, r, streamErr, "stream raw messages", false)
		return
	}
	a.logger.Error("stream raw failed after headers", "error", streamErr)
	panic(http.ErrAbortHandler)
}

func (a *App) handleLatest(w http.ResponseWriter, r *http.Request) {
	msg, err := a.store.GetLatest(r.Context())
	if errors.Is(err, ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		a.writeDBError(w, r, err, "get latest message", false)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(w, sanitizeForTerminal(msg.Content)); err != nil {
		a.logger.Debug("write latest response failed", "error", err)
	}
}

// ---------- JSON API ----------

type apiInputError struct {
	status int
	msg    string
}

func (e *apiInputError) Error() string { return e.msg }

func readLimitedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, *apiInputError) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, &apiInputError{status: http.StatusRequestEntityTooLarge, msg: "request body too large"}
		}
		return nil, &apiInputError{status: http.StatusBadRequest, msg: "could not read request body"}
	}
	return body, nil
}

type createInput struct {
	Content string
	Author  string
}

func (a *App) validateForAPI(rawContent, rawAuthor string) (createInput, *apiInputError) {
	content, cerr := validateContent(rawContent, a.cfg.MaxLength)
	if cerr != nil {
		return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: cerr.message}
	}
	author, aerr := validateAuthor(rawAuthor)
	if aerr != nil {
		return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: aerr.message}
	}
	return createInput{Content: content, Author: author}, nil
}

// readAPIContent 支持 text/plain、application/json 与 urlencoded 表单三种请求格式。
func (a *App) readAPIContent(w http.ResponseWriter, r *http.Request) (createInput, *apiInputError) {
	contentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	if contentType == "" {
		return createInput{}, &apiInputError{status: http.StatusUnsupportedMediaType, msg: "Content-Type header is required"}
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return createInput{}, &apiInputError{status: http.StatusUnsupportedMediaType, msg: "unsupported media type"}
	}

	switch strings.ToLower(mediaType) {
	case "text/plain":
		body, inputErr := readLimitedBody(w, r, a.maxBodyBytes())
		if inputErr != nil {
			return createInput{}, inputErr
		}
		return a.validateForAPI(string(body), "")

	case "application/json":
		body, inputErr := readLimitedBody(w, r, a.maxBodyBytes())
		if inputErr != nil {
			return createInput{}, inputErr
		}
		if !utf8.Valid(body) {
			return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: "invalid UTF-8 in JSON body"}
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		var payload struct {
			Content string `json:"content"`
			Author  string `json:"author"`
		}
		if err := dec.Decode(&payload); err != nil {
			return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: "invalid JSON body"}
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: "invalid JSON body"}
		}
		return a.validateForAPI(payload.Content, payload.Author)

	case "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(w, r.Body, a.maxBodyBytes())
		if err := r.ParseForm(); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return createInput{}, &apiInputError{status: http.StatusRequestEntityTooLarge, msg: "request body too large"}
			}
			return createInput{}, &apiInputError{status: http.StatusBadRequest, msg: "invalid form body"}
		}
		return a.validateForAPI(r.PostForm.Get("content"), r.PostForm.Get("author"))

	default:
		return createInput{}, &apiInputError{status: http.StatusUnsupportedMediaType, msg: "unsupported media type"}
	}
}

func (a *App) handleAPICreate(w http.ResponseWriter, r *http.Request) {
	if !a.admitWrite(w, r, true) {
		return
	}
	input, inputErr := a.readAPIContent(w, r)
	if inputErr != nil {
		if r.Context().Err() != nil {
			return
		}
		writeAPIError(w, inputErr.status, inputErr.msg)
		return
	}
	msg, err := a.store.CreateMessage(r.Context(), input.Content, input.Author)
	if err != nil {
		a.writeDBError(w, r, err, "create message via api", true)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/messages/%d", msg.ID))
	if err := writeJSON(w, http.StatusCreated, msg); err != nil {
		a.logger.Debug("write created message response failed", "error", err)
	}
}

func (a *App) handleAPIList(w http.ResponseWriter, r *http.Request) {
	params, err := parseListParams(r.URL.Query(), false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	rc := http.NewResponseController(w)
	started := false
	first := true

	streamErr := a.store.StreamMessages(r.Context(), params.query, func(batch []Message) error {
		var buf bytes.Buffer
		if !started {
			buf.WriteByte('[')
		}
		for _, m := range batch {
			if !first {
				buf.WriteByte(',')
			}
			encoded, merr := json.Marshal(m)
			if merr != nil {
				return fmt.Errorf("encode message: %w", merr)
			}
			buf.Write(encoded)
			first = false
		}
		if !started {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			touchStreamDeadline(rc)
			w.WriteHeader(http.StatusOK)
			started = true
		}
		touchStreamDeadline(rc)
		if _, werr := w.Write(buf.Bytes()); werr != nil {
			return &writeError{err: werr}
		}
		if ferr := flushStream(rc); ferr != nil {
			return &writeError{err: ferr}
		}
		return nil
	})

	if streamErr == nil {
		touchStreamDeadline(rc)
		if !started {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if _, werr := io.WriteString(w, "[]\n"); werr != nil {
				a.logger.Debug("write empty json list failed", "error", werr)
			}
			return
		}
		if _, werr := io.WriteString(w, "]\n"); werr != nil {
			if r.Context().Err() == nil {
				panic(http.ErrAbortHandler)
			}
			return
		}
		if ferr := flushStream(rc); ferr != nil && r.Context().Err() == nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	if r.Context().Err() != nil {
		return
	}
	var we *writeError
	if errors.As(streamErr, &we) {
		if started {
			panic(http.ErrAbortHandler)
		}
		a.logger.Warn("api list response write failed", "error", we.err)
		writeAPIError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !started {
		a.writeDBError(w, r, streamErr, "stream messages for api", true)
		return
	}
	a.logger.Error("stream api list failed after headers", "error", streamErr)
	panic(http.ErrAbortHandler)
}

func (a *App) handleAPILatest(w http.ResponseWriter, r *http.Request) {
	msg, err := a.store.GetLatest(r.Context())
	if errors.Is(err, ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		a.writeDBError(w, r, err, "get latest message for api", true)
		return
	}
	if err := writeJSON(w, http.StatusOK, msg); err != nil {
		a.logger.Debug("write latest json response failed", "error", err)
	}
}

func parseMessageID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (a *App) handleAPIGet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMessageID(r.PathValue("id"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	msg, err := a.store.GetMessage(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "message not found")
		return
	}
	if err != nil {
		a.writeDBError(w, r, err, "get message by id", true)
		return
	}
	if err := writeJSON(w, http.StatusOK, msg); err != nil {
		a.logger.Debug("write message json response failed", "error", err)
	}
}

func (a *App) handleAPICount(w http.ResponseWriter, r *http.Request) {
	count, err := a.store.CountMessages(r.Context())
	if err != nil {
		a.writeDBError(w, r, err, "count messages for api", true)
		return
	}
	if err := writeJSON(w, http.StatusOK, struct {
		Count int64 `json:"count"`
	}{Count: count}); err != nil {
		a.logger.Debug("write count response failed", "error", err)
	}
}

// adminTokenMatches 使用恒定时间比较校验管理 Token，避免长度和内容时序泄漏。
// 未配置 Token 或提交空 Token 时始终返回 false。
func (a *App) adminTokenMatches(token string) bool {
	if a.cfg.AdminToken == "" || token == "" {
		return false
	}
	expected := sha256.Sum256([]byte(a.cfg.AdminToken))
	actual := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(expected[:], actual[:]) == 1
}

// adminAuthorized 从 Authorization: Bearer <token> 中提取并校验管理 Token。
func (a *App) adminAuthorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return false
	}
	return a.adminTokenMatches(token)
}

// handleAdminDelete 处理网页管理页的删帖表单，鉴权后使用 Post/Redirect/Get 返回管理页。
func (a *App) handleAdminDelete(w http.ResponseWriter, r *http.Request) {
	if a.cfg.AdminToken == "" {
		http.NotFound(w, r)
		return
	}
	if a.cfg.CSRFProtection && isCrossSiteRequest(r) {
		http.Error(w, "cross-site request rejected", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}
	if !a.adminTokenMatches(r.PostForm.Get("token")) {
		http.Error(w, "invalid admin token", http.StatusForbidden)
		return
	}
	if a.cfg.ReadOnly {
		http.Error(w, "board is read-only", http.StatusForbidden)
		return
	}
	id, ok := parseMessageID(r.PostForm.Get("id"))
	if !ok {
		http.Error(w, "invalid message id", http.StatusBadRequest)
		return
	}
	page, err := parsePageParam(r.PostForm.Get("page"))
	if err != nil {
		page = 1
	}
	deleted, err := a.store.DeleteMessage(r.Context(), id)
	if err != nil {
		a.writeDBError(w, r, err, "delete message from admin form", false)
		return
	}
	if !deleted {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	location := "/admin"
	if page > 1 {
		location = fmt.Sprintf("/admin?page=%d", page)
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

func (a *App) handleAPIDelete(w http.ResponseWriter, r *http.Request) {
	// 未配置管理 Token 时彻底禁用删除接口。
	if a.cfg.AdminToken == "" {
		writeAPIError(w, http.StatusNotFound, "not found")
		return
	}
	if !a.adminAuthorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="tinyboard"`)
		writeAPIError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if a.cfg.ReadOnly {
		writeAPIError(w, http.StatusForbidden, "board is read-only")
		return
	}
	id, ok := parseMessageID(r.PathValue("id"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	deleted, err := a.store.DeleteMessage(r.Context(), id)
	if err != nil {
		a.writeDBError(w, r, err, "delete message", true)
		return
	}
	if !deleted {
		writeAPIError(w, http.StatusNotFound, "message not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAPIUnmatched 保证所有 /api 路径（包括未知路径与方法不匹配）都返回 JSON 错误。
func (a *App) handleAPIUnmatched(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	allow := ""
	switch {
	case path == "/api/messages":
		allow = "GET, POST"
	case path == "/api/messages/latest", path == "/api/count":
		allow = "GET"
	case strings.HasPrefix(path, "/api/messages/"):
		rest := strings.TrimPrefix(path, "/api/messages/")
		if rest != "" && !strings.Contains(rest, "/") {
			allow = "GET, DELETE"
		}
	}
	if allow == "" {
		writeAPIError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Allow", allow)
	writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// ---------- Skill 页面 ----------

type skillData struct {
	Title        string
	Skill        string
	AssetVersion string
}

func (a *App) handleSkill(w http.ResponseWriter, _ *http.Request) {
	var buf bytes.Buffer
	data := skillData{Title: a.cfg.Title, Skill: string(a.skillMD), AssetVersion: version}
	if err := a.tmpl.ExecuteTemplate(&buf, "skill.html", data); err != nil {
		a.logger.Error("render skill template failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(buf.Bytes()); err != nil {
		a.logger.Debug("write skill response failed", "error", err)
	}
}

func (a *App) handleSkillMarkdown(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.skillMD); err != nil {
		a.logger.Debug("write skill markdown failed", "error", err)
	}
}

// ---------- 运维与静态资源 ----------

func (a *App) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

func (a *App) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
	defer cancel()
	if err := a.store.Ready(ctx); err != nil {
		a.logger.Warn("readiness check failed", "error", err)
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

func (a *App) handleStyle(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.styleCSS); err != nil {
		a.logger.Debug("write stylesheet failed", "error", err)
	}
}

func (a *App) handleHighlightCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.highlightCSS); err != nil {
		a.logger.Debug("write highlight stylesheet failed", "error", err)
	}
}

func (a *App) handleMathJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.mathJS); err != nil {
		a.logger.Debug("write math script failed", "error", err)
	}
}

func (a *App) handleAdminJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.adminJS); err != nil {
		a.logger.Debug("write admin script failed", "error", err)
	}
}

func (a *App) handleKatexAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	if name == "" || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	var contentType string
	switch strings.ToLower(path.Ext(name)) {
	case ".js":
		contentType = "text/javascript; charset=utf-8"
	case ".css":
		contentType = "text/css; charset=utf-8"
	case ".woff2":
		contentType = "font/woff2"
	case ".woff":
		contentType = "font/woff"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(a.katexFS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		a.logger.Debug("write KaTeX asset failed", "error", err, "asset", name)
	}
}

func (a *App) handleFaviconSVG(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.faviconSVG); err != nil {
		a.logger.Debug("write SVG favicon failed", "error", err)
	}
}

func (a *App) handleFaviconICO(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(a.faviconICO); err != nil {
		a.logger.Debug("write ICO favicon failed", "error", err)
	}
}
