package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillPageAndMarkdown(t *testing.T) {
	app, _, _ := newTestApp(t, func(cfg *Config) { cfg.Title = "TinyBoard" })

	// 首页提供 /skill 入口。
	rec := doRequest(app, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `href="/skill"`) {
		t.Fatalf("index missing /skill link: status=%d", rec.Code)
	}

	// /skill 页面渲染嵌入的 Skill 原文，并做 HTML 转义。
	rec = doRequest(app, http.MethodGet, "/skill", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /skill status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("GET /skill Content-Type = %q", got)
	}
	for _, want := range []string{
		`lang="en"`, `href="/static/style.css?v=` + version + `"`, `href="/"`, `href="/skill.md"`,
		`class="content skill"`, "TinyBoard API Skill", "name: tinyboard-api", "GET /api/messages",
		"id &gt; X", "Do not use for TinyBoard source development",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /skill missing %q", want)
		}
	}
	for _, forbidden := range []string{"<script", "javascript:", "onclick="} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Errorf("GET /skill contains forbidden %q", forbidden)
		}
	}

	// /skill.md 返回原始 Markdown，与嵌入内容一致。
	rec = doRequest(app, http.MethodGet, "/skill.md", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /skill.md status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/markdown; charset=utf-8" {
		t.Errorf("GET /skill.md Content-Type = %q", got)
	}
	embedded, err := assets.ReadFile("skill/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded skill: %v", err)
	}
	if !bytes.Equal(rec.Body.Bytes(), embedded) {
		t.Error("/skill.md body does not match embedded skill/SKILL.md")
	}
	if !strings.Contains(string(embedded), "name: tinyboard-api") {
		t.Error("embedded skill missing frontmatter name")
	}
	if strings.Contains(string(embedded), "BEGIN RSA PRIVATE KEY") || strings.Contains(string(embedded), "BEGIN OPENSSH PRIVATE KEY") {
		t.Error("embedded skill must not contain private key material")
	}
}

func TestEmbeddedSkillMatchesProjectSkill(t *testing.T) {
	embedded, err := assets.ReadFile("skill/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded skill: %v", err)
	}
	project, err := os.ReadFile(filepath.Join(".trae", "skills", "tinyboard-api", "SKILL.md"))
	if err != nil {
		t.Fatalf("read project skill: %v", err)
	}
	if !bytes.Equal(embedded, project) {
		t.Fatal("skill/SKILL.md is out of sync with .trae/skills/tinyboard-api/SKILL.md; run make sync-skill")
	}
}

func TestSkillTemplateConstraints(t *testing.T) {
	htmlBytes, err := assets.ReadFile("templates/skill.html")
	if err != nil {
		t.Fatalf("read skill template: %v", err)
	}
	html := string(htmlBytes)
	for _, want := range []string{`lang="en"`, `name="viewport"`, `href="/static/style.css?v={{.AssetVersion}}"`, `href="/skill.md"`, `{{.Skill}}`} {
		if !strings.Contains(html, want) {
			t.Errorf("skill template missing %q", want)
		}
	}
	for _, forbidden := range []string{"<script", "javascript:", "http://", "https://", "onclick="} {
		if strings.Contains(strings.ToLower(html), forbidden) {
			t.Errorf("skill template contains forbidden %q", forbidden)
		}
	}
}
