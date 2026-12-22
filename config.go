package main

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultAddr          = "127.0.0.1:8080"
	defaultDBPath        = "./data/board.db"
	defaultTitle         = "TinyBoard"
	defaultMaxLength     = 2000
	defaultPageSize      = 50
	defaultRateLimit     = 10 * time.Second
	defaultReadRateLimit = "20/s"
	defaultLogLevel      = "info"

	maxAllowedLength = 100000
	maxPageSize      = 500
	maxReadRate      = 1000.0 // 每秒最多 1000 次读取，防止异常配置
)

// Config 是 TinyBoard 的全部运行配置，来源于环境变量。
type Config struct {
	Addr           string
	DBPath         string
	Title          string
	MaxLength      int
	PageSize       int
	RateLimit      time.Duration // 写入间隔；0 表示关闭写入限流
	ReadRateLimit  float64       // 每秒读取请求数；0 表示关闭读取限流
	ReadBurst      int
	AdminToken     string
	TrustedProxies []netip.Prefix
	LogLevel       slog.Level
	ReadOnly       bool
	CSRFProtection bool // 默认开启；关闭后跳过 Origin/Referer/Sec-Fetch-Site 校验
}

// LoadConfig 从进程环境变量加载配置。
func LoadConfig() (Config, error) {
	return loadConfig(os.LookupEnv)
}

func loadConfig(lookup func(string) (string, bool)) (Config, error) {
	cfg := Config{
		Addr:           defaultAddr,
		DBPath:         defaultDBPath,
		Title:          defaultTitle,
		MaxLength:      defaultMaxLength,
		PageSize:       defaultPageSize,
		RateLimit:      defaultRateLimit,
		CSRFProtection: true,
	}

	var err error
	if cfg.Addr, err = envRequired(lookup, "BOARD_ADDR", defaultAddr); err != nil {
		return Config{}, err
	}
	if cfg.DBPath, err = envRequired(lookup, "BOARD_DB", defaultDBPath); err != nil {
		return Config{}, err
	}
	if cfg.Title, err = envRequired(lookup, "BOARD_TITLE", defaultTitle); err != nil {
		return Config{}, err
	}

	v, err := envValue(lookup, "BOARD_MAX_LENGTH", strconv.Itoa(defaultMaxLength))
	if err != nil {
		return Config{}, err
	}
	if cfg.MaxLength, err = strconv.Atoi(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_MAX_LENGTH must be an integer between 1 and %d, got %q", maxAllowedLength, v)
	}

	v, err = envValue(lookup, "BOARD_PAGE_SIZE", strconv.Itoa(defaultPageSize))
	if err != nil {
		return Config{}, err
	}
	if cfg.PageSize, err = strconv.Atoi(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_PAGE_SIZE must be an integer between 1 and %d, got %q", maxPageSize, v)
	}

	v, err = envValue(lookup, "BOARD_RATE_LIMIT", defaultRateLimit.String())
	if err != nil {
		return Config{}, err
	}
	if cfg.RateLimit, err = time.ParseDuration(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_RATE_LIMIT must be a non-negative duration such as 10s or 0, got %q", v)
	}

	v, err = envValue(lookup, "BOARD_READ_RATE_LIMIT", defaultReadRateLimit)
	if err != nil {
		return Config{}, err
	}
	if cfg.ReadRateLimit, cfg.ReadBurst, err = parseReadRateLimit(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_READ_RATE_LIMIT: %w", err)
	}

	// 管理 Token 不做 Trim，包含空白字符属于配置错误。
	if raw, ok := lookup("BOARD_ADMIN_TOKEN"); ok {
		cfg.AdminToken = raw
	}

	v, err = envRequired(lookup, "BOARD_TRUSTED_PROXIES", "")
	if err != nil {
		return Config{}, err
	}
	if cfg.TrustedProxies, err = parseTrustedProxies(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_TRUSTED_PROXIES: %w", err)
	}

	v, err = envRequired(lookup, "BOARD_LOG_LEVEL", defaultLogLevel)
	if err != nil {
		return Config{}, err
	}
	if cfg.LogLevel, err = parseLogLevel(v); err != nil {
		return Config{}, err
	}

	v, err = envRequired(lookup, "BOARD_READ_ONLY", "false")
	if err != nil {
		return Config{}, err
	}
	if cfg.ReadOnly, err = strconv.ParseBool(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_READ_ONLY must be true or false, got %q", v)
	}

	v, err = envRequired(lookup, "BOARD_CSRF_PROTECTION", "true")
	if err != nil {
		return Config{}, err
	}
	if cfg.CSRFProtection, err = strconv.ParseBool(v); err != nil {
		return Config{}, fmt.Errorf("BOARD_CSRF_PROTECTION must be true or false, got %q", v)
	}

	if err := validateConfig(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validateConfig(cfg *Config) error {
	if strings.TrimSpace(cfg.Addr) == "" {
		return errors.New("BOARD_ADDR must not be empty")
	}
	if strings.TrimSpace(cfg.DBPath) == "" {
		return errors.New("BOARD_DB must not be empty")
	}
	if cfg.DBPath == ":memory:" || strings.HasPrefix(cfg.DBPath, "file:") {
		return errors.New("BOARD_DB must be a filesystem path, not an in-memory or URI database")
	}
	if strings.TrimSpace(cfg.Title) == "" {
		return errors.New("BOARD_TITLE must not be empty")
	}
	if len([]rune(cfg.Title)) > 200 {
		return errors.New("BOARD_TITLE must be at most 200 characters")
	}
	if cfg.MaxLength < 1 || cfg.MaxLength > maxAllowedLength {
		return fmt.Errorf("BOARD_MAX_LENGTH must be between 1 and %d", maxAllowedLength)
	}
	if cfg.PageSize < 1 || cfg.PageSize > maxPageSize {
		return fmt.Errorf("BOARD_PAGE_SIZE must be between 1 and %d", maxPageSize)
	}
	if cfg.RateLimit < 0 {
		return errors.New("BOARD_RATE_LIMIT must not be negative")
	}
	if cfg.ReadRateLimit < 0 || math.IsNaN(cfg.ReadRateLimit) || math.IsInf(cfg.ReadRateLimit, 0) || cfg.ReadRateLimit > maxReadRate {
		return fmt.Errorf("BOARD_READ_RATE_LIMIT must be between 0 and %g/s", maxReadRate)
	}
	if cfg.ReadRateLimit > 0 && cfg.ReadBurst < 1 {
		return errors.New("read rate limit burst must be at least 1")
	}
	if cfg.AdminToken != "" {
		for _, r := range cfg.AdminToken {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return errors.New("BOARD_ADMIN_TOKEN must not contain whitespace or control characters")
			}
		}
	}
	for _, p := range cfg.TrustedProxies {
		if !p.IsValid() {
			return errors.New("BOARD_TRUSTED_PROXIES contains an invalid prefix")
		}
	}
	return nil
}

// envValue 读取环境变量；显式设置为空字符串时返回配置错误，避免静默回退默认值。
func envValue(lookup func(string) (string, bool), key, fallback string) (string, error) {
	raw, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", fmt.Errorf("%s must not be empty (unset it to use the default %q)", key, fallback)
	}
	return v, nil
}

// envRequired 读取环境变量并去除首尾空白；未设置时返回默认值，允许显式空值。
func envRequired(lookup func(string) (string, bool), key, fallback string) (string, error) {
	raw, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	return strings.TrimSpace(raw), nil
}

// parseReadRateLimit 解析 "20/s" 或 "600/m" 形式的读取限流，或 "0" 表示关闭。
func parseReadRateLimit(raw string) (ratePerSecond float64, burst int, err error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "0" || s == "off" {
		return 0, 0, nil
	}
	countStr, unit, ok := strings.Cut(s, "/")
	if !ok {
		return 0, 0, fmt.Errorf("must look like 20/s or 600/m (or 0 to disable), got %q", raw)
	}
	count, err := strconv.ParseFloat(strings.TrimSpace(countStr), 64)
	if err != nil || math.IsNaN(count) || math.IsInf(count, 0) || count <= 0 {
		return 0, 0, fmt.Errorf("rate must be a positive number, got %q", raw)
	}
	switch strings.TrimSpace(unit) {
	case "s":
	case "m":
		count /= 60
	default:
		return 0, 0, fmt.Errorf("unit must be s or m, got %q", raw)
	}
	if count > maxReadRate {
		return 0, 0, fmt.Errorf("rate must not exceed %g/s", maxReadRate)
	}
	// 允许约 2 秒的突发量，最少 1 个令牌，避免浏览器短时间并发请求被误伤。
	burstFloat := math.Ceil(count * 2)
	if burstFloat < 1 {
		burstFloat = 1
	}
	return count, int(burstFloat), nil
}

// parseTrustedProxies 解析逗号分隔的 IP 或 CIDR 列表，支持 IPv4 与 IPv6。
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q", item)
			}
			if p.Addr().Is4In6() {
				addr := p.Addr().Unmap()
				bits := p.Bits() - 96
				if bits < 0 {
					return nil, fmt.Errorf("invalid CIDR %q", item)
				}
				p = netip.PrefixFrom(addr, bits)
			}
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("invalid IP address %q", item)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	if len(out) == 0 {
		return nil, errors.New("no valid IP address or CIDR found")
	}
	return out, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("BOARD_LOG_LEVEL must be debug, info, warn or error, got %q", raw)
	}
}
