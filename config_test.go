package main

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func envLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(envLookup(nil))
	if err != nil {
		t.Fatalf("loadConfig defaults: %v", err)
	}
	if cfg.Addr != "127.0.0.1:8080" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
	if cfg.DBPath != "./data/board.db" {
		t.Errorf("DBPath = %q", cfg.DBPath)
	}
	if cfg.Title != "TinyBoard" {
		t.Errorf("Title = %q", cfg.Title)
	}
	if cfg.MaxLength != 2000 || cfg.PageSize != 50 {
		t.Errorf("MaxLength/PageSize = %d/%d", cfg.MaxLength, cfg.PageSize)
	}
	if cfg.RateLimit != 10*time.Second {
		t.Errorf("RateLimit = %v", cfg.RateLimit)
	}
	if cfg.ReadRateLimit != 20 || cfg.ReadBurst != 40 {
		t.Errorf("ReadRateLimit/ReadBurst = %v/%d", cfg.ReadRateLimit, cfg.ReadBurst)
	}
	if cfg.AdminToken != "" || len(cfg.TrustedProxies) != 0 {
		t.Errorf("optional fields should default empty")
	}
	if cfg.LogLevel != slog.LevelInfo || cfg.ReadOnly {
		t.Errorf("LogLevel/ReadOnly = %v/%v", cfg.LogLevel, cfg.ReadOnly)
	}
	if !cfg.CSRFProtection {
		t.Error("CSRFProtection should default to true")
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	env := map[string]string{
		"BOARD_ADDR":              "0.0.0.0:9090",
		"BOARD_DB":                "/var/lib/tinyboard/board.db",
		"BOARD_TITLE":             "  测试公告板  ",
		"BOARD_MAX_LENGTH":        "5000",
		"BOARD_PAGE_SIZE":         "25",
		"BOARD_RATE_LIMIT":        "500ms",
		"BOARD_READ_RATE_LIMIT":   "600/m",
		"BOARD_ADMIN_TOKEN":       "s3cret-token",
		"BOARD_TRUSTED_PROXIES":   "127.0.0.1/32, 10.0.0.0/8, ::1, 2001:db8::/32",
		"BOARD_LOG_LEVEL":         "DEBUG",
		"BOARD_READ_ONLY":         "true",
		"BOARD_CSRF_PROTECTION":   "false",
		"BOARD_IGNORED_UNRELATED": "ignored",
	}
	cfg, err := loadConfig(envLookup(env))
	if err != nil {
		t.Fatalf("loadConfig overrides: %v", err)
	}
	if cfg.Addr != "0.0.0.0:9090" || cfg.DBPath != "/var/lib/tinyboard/board.db" {
		t.Errorf("Addr/DBPath = %q/%q", cfg.Addr, cfg.DBPath)
	}
	if cfg.Title != "测试公告板" {
		t.Errorf("Title = %q", cfg.Title)
	}
	if cfg.MaxLength != 5000 || cfg.PageSize != 25 {
		t.Errorf("MaxLength/PageSize = %d/%d", cfg.MaxLength, cfg.PageSize)
	}
	if cfg.RateLimit != 500*time.Millisecond {
		t.Errorf("RateLimit = %v", cfg.RateLimit)
	}
	if cfg.ReadRateLimit != 10 || cfg.ReadBurst != 20 {
		t.Errorf("ReadRateLimit/ReadBurst = %v/%d", cfg.ReadRateLimit, cfg.ReadBurst)
	}
	if cfg.AdminToken != "s3cret-token" {
		t.Errorf("AdminToken mismatch")
	}
	wantPrefixes := []string{"127.0.0.1/32", "10.0.0.0/8", "::1/128", "2001:db8::/32"}
	if len(cfg.TrustedProxies) != len(wantPrefixes) {
		t.Fatalf("TrustedProxies = %v", cfg.TrustedProxies)
	}
	for i, want := range wantPrefixes {
		if cfg.TrustedProxies[i].String() != want {
			t.Errorf("TrustedProxies[%d] = %s, want %s", i, cfg.TrustedProxies[i], want)
		}
	}
	if cfg.LogLevel != slog.LevelDebug || !cfg.ReadOnly {
		t.Errorf("LogLevel/ReadOnly = %v/%v", cfg.LogLevel, cfg.ReadOnly)
	}
	if cfg.CSRFProtection {
		t.Error("CSRFProtection override should be false")
	}
}

func TestLoadConfigDisablesRateLimits(t *testing.T) {
	cfg, err := loadConfig(envLookup(map[string]string{
		"BOARD_RATE_LIMIT":      "0",
		"BOARD_READ_RATE_LIMIT": "0",
	}))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.RateLimit != 0 || cfg.ReadRateLimit != 0 || cfg.ReadBurst != 0 {
		t.Errorf("expected disabled limits, got write=%v read=%v burst=%d", cfg.RateLimit, cfg.ReadRateLimit, cfg.ReadBurst)
	}
	cfg, err = loadConfig(envLookup(map[string]string{"BOARD_READ_RATE_LIMIT": "off"}))
	if err != nil || cfg.ReadRateLimit != 0 {
		t.Errorf("off should disable read limit: cfg=%v err=%v", cfg.ReadRateLimit, err)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"empty addr", map[string]string{"BOARD_ADDR": " "}, "BOARD_ADDR"},
		{"empty db", map[string]string{"BOARD_DB": ""}, "BOARD_DB"},
		{"memory db", map[string]string{"BOARD_DB": ":memory:"}, "filesystem path"},
		{"uri db", map[string]string{"BOARD_DB": "file:test.db"}, "filesystem path"},
		{"empty title", map[string]string{"BOARD_TITLE": "  "}, "BOARD_TITLE"},
		{"long title", map[string]string{"BOARD_TITLE": strings.Repeat("长", 201)}, "at most 200"},
		{"max length zero", map[string]string{"BOARD_MAX_LENGTH": "0"}, "BOARD_MAX_LENGTH"},
		{"max length huge", map[string]string{"BOARD_MAX_LENGTH": "100001"}, "BOARD_MAX_LENGTH"},
		{"max length bad", map[string]string{"BOARD_MAX_LENGTH": "abc"}, "BOARD_MAX_LENGTH"},
		{"max length empty", map[string]string{"BOARD_MAX_LENGTH": ""}, "BOARD_MAX_LENGTH"},
		{"page size zero", map[string]string{"BOARD_PAGE_SIZE": "0"}, "BOARD_PAGE_SIZE"},
		{"page size huge", map[string]string{"BOARD_PAGE_SIZE": "501"}, "BOARD_PAGE_SIZE"},
		{"page size bad", map[string]string{"BOARD_PAGE_SIZE": "x"}, "BOARD_PAGE_SIZE"},
		{"rate negative", map[string]string{"BOARD_RATE_LIMIT": "-1s"}, "BOARD_RATE_LIMIT"},
		{"rate bad", map[string]string{"BOARD_RATE_LIMIT": "soon"}, "BOARD_RATE_LIMIT"},
		{"read rate bad unit", map[string]string{"BOARD_READ_RATE_LIMIT": "20/h"}, "BOARD_READ_RATE_LIMIT"},
		{"read rate zero count", map[string]string{"BOARD_READ_RATE_LIMIT": "0/s"}, "BOARD_READ_RATE_LIMIT"},
		{"read rate huge", map[string]string{"BOARD_READ_RATE_LIMIT": "1001/s"}, "BOARD_READ_RATE_LIMIT"},
		{"read rate no unit", map[string]string{"BOARD_READ_RATE_LIMIT": "20"}, "BOARD_READ_RATE_LIMIT"},
		{"read rate nan", map[string]string{"BOARD_READ_RATE_LIMIT": "NaN/s"}, "BOARD_READ_RATE_LIMIT"},
		{"log level", map[string]string{"BOARD_LOG_LEVEL": "verbose"}, "BOARD_LOG_LEVEL"},
		{"read only", map[string]string{"BOARD_READ_ONLY": "maybe"}, "BOARD_READ_ONLY"},
		{"csrf protection", map[string]string{"BOARD_CSRF_PROTECTION": "maybe"}, "BOARD_CSRF_PROTECTION"},
		{"admin token space", map[string]string{"BOARD_ADMIN_TOKEN": "a b"}, "BOARD_ADMIN_TOKEN"},
		{"admin token newline", map[string]string{"BOARD_ADMIN_TOKEN": "a\nb"}, "BOARD_ADMIN_TOKEN"},
		{"proxy bad", map[string]string{"BOARD_TRUSTED_PROXIES": "not-an-ip"}, "BOARD_TRUSTED_PROXIES"},
		{"proxy bad cidr", map[string]string{"BOARD_TRUSTED_PROXIES": "10.0.0.0/33"}, "BOARD_TRUSTED_PROXIES"},
		{"proxy only commas", map[string]string{"BOARD_TRUSTED_PROXIES": " , "}, "BOARD_TRUSTED_PROXIES"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadConfig(envLookup(tc.env))
			if err == nil {
				t.Fatalf("expected error for %v", tc.env)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestParseTrustedProxiesSpecialForms(t *testing.T) {
	prefixes, err := parseTrustedProxies("::ffff:127.0.0.1, ::ffff:10.0.0.0/104, 2001:db8::1/64, 192.0.2.10")
	if err != nil {
		t.Fatalf("parseTrustedProxies: %v", err)
	}
	want := []string{"127.0.0.1/32", "10.0.0.0/8", "2001:db8::/64", "192.0.2.10/32"}
	if len(prefixes) != len(want) {
		t.Fatalf("got %v", prefixes)
	}
	for i := range want {
		if prefixes[i].String() != want[i] {
			t.Errorf("prefix[%d] = %s, want %s", i, prefixes[i], want[i])
		}
	}
	if prefixes, err := parseTrustedProxies(""); err != nil || prefixes != nil {
		t.Errorf("empty proxies should yield nil, got %v err=%v", prefixes, err)
	}
}

func TestParseLogLevel(t *testing.T) {
	for raw, want := range map[string]slog.Level{
		"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "warn": slog.LevelWarn,
		"warning": slog.LevelWarn, "error": slog.LevelError, " Error ": slog.LevelError,
	} {
		got, err := parseLogLevel(raw)
		if err != nil || got != want {
			t.Errorf("parseLogLevel(%q) = %v, %v; want %v", raw, got, err, want)
		}
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want int
	}{
		{-time.Second, 1},
		{0, 1},
		{time.Millisecond, 1},
		{time.Second, 1},
		{1001 * time.Millisecond, 2},
		{9500 * time.Millisecond, 10},
		{10 * time.Second, 10},
	}
	for _, tc := range cases {
		if got := retryAfterSeconds(tc.in); got != tc.want {
			t.Errorf("retryAfterSeconds(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
