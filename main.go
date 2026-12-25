package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// version 可在构建时通过 -ldflags "-X main.version=x.y.z" 覆盖。
var version = "1.1.0"

const (
	startupTimeout  = 10 * time.Second
	shutdownTimeout = 15 * time.Second
	backupTimeout   = 30 * time.Minute
)

const usageTemplate = `TinyBoard %s — 极简匿名留言板

用法:
  tinyboard                        启动 HTTP 服务
  tinyboard backup --output FILE   在线备份 SQLite 数据库（服务运行时可安全执行）
  tinyboard --version              显示版本
  tinyboard --help                 显示帮助

配置（环境变量，未设置时使用默认值）:
  BOARD_ADDR=127.0.0.1:8080        监听地址
  BOARD_DB=./data/board.db         数据库文件路径
  BOARD_TITLE=TinyBoard            页面标题
  BOARD_MAX_LENGTH=2000            每条留言最大 Unicode 字符数
  BOARD_PAGE_SIZE=50               浏览器页面每页留言数
  BOARD_RATE_LIMIT=10s             每个 IP 的提交间隔，0 关闭
  BOARD_READ_RATE_LIMIT=20/s       每个 IP 的读取速率（如 20/s、600/m），0 关闭
  BOARD_ADMIN_TOKEN=               管理 Token；留空则禁用删除接口
  BOARD_TRUSTED_PROXIES=           可信反向代理 IP/CIDR，逗号分隔
  BOARD_LOG_LEVEL=info             debug、info、warn 或 error
  BOARD_READ_ONLY=false            true 时进入只读模式
  BOARD_CSRF_PROTECTION=true       false 时关闭跨站来源校验（默认开启，不建议关闭）

示例:
  ./tinyboard
  BOARD_ADDR=127.0.0.1:8080 BOARD_DB=./data/board.db ./tinyboard
  BOARD_DB=./data/board.db ./tinyboard backup --output backup.db
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runServer(stderr)
	}
	switch args[0] {
	case "--help", "-h", "help":
		printUsage(stdout)
		return 0
	case "--version":
		fmt.Fprintf(stdout, "tinyboard %s\n", version)
		return 0
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	default:
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, "tinyboard: unknown flag %q\n\n", args[0])
		} else {
			fmt.Fprintf(stderr, "tinyboard: unknown command %q\n\n", args[0])
		}
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, usageTemplate, version)
}

func newLogger(level slog.Level, w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}

func runServer(stderr io.Writer) int {
	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintf(stderr, "tinyboard: configuration error: %v\n", err)
		return 2
	}
	logger := newLogger(cfg.LogLevel, stderr)

	openCtx, cancelOpen := context.WithTimeout(context.Background(), startupTimeout)
	store, err := OpenStore(openCtx, cfg.DBPath)
	cancelOpen()
	if err != nil {
		logger.Error("database initialization failed", "error", err)
		return 1
	}
	defer func() {
		if err := store.Close(); err != nil {
			logger.Error("database close failed", "error", err)
		}
	}()

	app, err := NewApp(cfg, store, logger)
	if err != nil {
		logger.Error("application initialization failed", "error", err)
		return 1
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		logger.Error("listen failed", "addr", cfg.Addr, "error", err)
		return 1
	}

	srv := &http.Server{
		Handler:           app.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		// 不设置全局 WriteTimeout，避免正常的大文件流式下载被过短固定超时中断；
		// 每个请求由中间件设置 30s 写超时，/raw 与 /api/messages 流式接口每批数据前重置为 60s。
		WriteTimeout:   0,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 16 << 10,
		ErrorLog:       slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	logger.Info("tinyboard started",
		"version", version,
		"addr", ln.Addr().String(),
		"db", cfg.DBPath,
		"title", cfg.Title,
		"read_only", cfg.ReadOnly,
		"rate_limit", cfg.RateLimit.String(),
		"csrf_protection", cfg.CSRFProtection,
		"admin_delete", cfg.AdminToken != "",
	)

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			return 1
		}
	case <-sigCtx.Done():
		logger.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		shutdownErr := srv.Shutdown(shutdownCtx)
		cancel()
		if shutdownErr != nil {
			logger.Error("graceful shutdown incomplete", "error", shutdownErr)
			_ = srv.Close()
		}
		<-serveErr
		logger.Info("server stopped")
	}
	return 0
}

func runBackup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tinyboard backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	output := fs.String("output", "", "备份输出文件路径")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "用法: tinyboard backup --output <file>")
		fmt.Fprintln(fs.Output(), "源数据库路径由环境变量 BOARD_DB 指定（默认 ./data/board.db）。")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "tinyboard: backup does not accept positional arguments: %q\n", fs.Args())
		return 2
	}
	if strings.TrimSpace(*output) == "" {
		fmt.Fprintln(stderr, "tinyboard: backup requires --output <file>")
		fs.Usage()
		return 2
	}

	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintf(stderr, "tinyboard: configuration error: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()

	if err := BackupDatabase(ctx, cfg.DBPath, *output); err != nil {
		fmt.Fprintf(stderr, "tinyboard: backup failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "备份完成: %s\n", *output)
	return 0
}
