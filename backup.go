package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
)

// BackupDatabase 使用 SQLite 的 VACUUM INTO 在一致性快照上创建在线备份。
// 备份先写入同目录临时文件并执行完整性检查，再以不覆盖目标的方式原子发布。
// 它可以在服务运行、持续写入时安全执行，不需要停止服务，也不能用直接复制主库文件代替。
func BackupDatabase(ctx context.Context, dbPath, output string) error {
	absSrc, err := filepath.Abs(dbPath)
	if err != nil {
		return fmt.Errorf("resolve source database path: %w", err)
	}
	srcInfo, err := os.Stat(absSrc)
	if err != nil {
		return fmt.Errorf("source database: %w", err)
	}
	if srcInfo.IsDir() {
		return fmt.Errorf("source database path %q is a directory", dbPath)
	}

	absOut, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	if filepath.Clean(absOut) == filepath.Clean(absSrc) {
		return errors.New("output path must differ from source database")
	}
	if _, err := os.Stat(absOut); err == nil {
		return fmt.Errorf("output file already exists: %s", absOut)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check output path: %w", err)
	}

	outDir := filepath.Dir(absOut)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	// VACUUM INTO 要求目标文件不存在，因此先申请临时文件名再立即删除。
	tmpFile, err := os.CreateTemp(outDir, ".tinyboard-backup-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary backup name: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temporary backup file: %w", err)
	}
	if err := os.Remove(tmpPath); err != nil {
		return fmt.Errorf("prepare temporary backup path: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmpPath)
		}
	}()

	// 源库使用独立的最小 DSN：只读快照由 VACUUM INTO 自身保证，不额外修改源库日志模式。
	srcQuery := url.Values{}
	srcQuery.Set("_busy_timeout", "10000")
	srcDSN := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absSrc), RawQuery: srcQuery.Encode()}).String()
	srcDB, err := sql.Open("sqlite", srcDSN)
	if err != nil {
		return fmt.Errorf("open source database: %w", err)
	}
	srcDB.SetMaxOpenConns(1)
	srcDB.SetMaxIdleConns(1)
	if err := srcDB.PingContext(ctx); err != nil {
		_ = srcDB.Close()
		return fmt.Errorf("ping source database: %w", err)
	}
	if _, err := srcDB.ExecContext(ctx, `VACUUM INTO ?`, tmpPath); err != nil {
		_ = srcDB.Close()
		return fmt.Errorf("vacuum into backup: %w", err)
	}
	if err := srcDB.Close(); err != nil {
		return fmt.Errorf("close source database after backup: %w", err)
	}

	if err := verifyBackup(ctx, tmpPath); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("set backup permissions: %w", err)
	}
	if err := syncFile(tmpPath); err != nil {
		return fmt.Errorf("sync backup file: %w", err)
	}

	// 硬链接在同目录内原子发布，且目标已存在时不会覆盖。
	if err := os.Link(tmpPath, absOut); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("output file already exists: %s", absOut)
		}
		return fmt.Errorf("publish backup: %w", err)
	}
	published = true
	_ = os.Remove(tmpPath)

	dirFile, err := os.Open(outDir)
	if err != nil {
		return fmt.Errorf("open backup directory for sync: %w", err)
	}
	syncErr := dirFile.Sync()
	closeErr := dirFile.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) {
		return fmt.Errorf("backup written but directory sync failed: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close backup directory: %w", closeErr)
	}
	return nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// verifyBackup 以只读且不可变方式打开备份，检查完整性、结构版本与 messages 表可读性。
func verifyBackup(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve backup path: %w", err)
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	q.Set("_busy_timeout", "5000")
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: q.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open backup for verification: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("backup integrity_check: %w", err)
	}
	checked := false
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read integrity_check result: %w", err)
		}
		if result != "ok" {
			_ = rows.Close()
			return fmt.Errorf("backup integrity check failed: %s", result)
		}
		checked = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate integrity_check: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close integrity_check: %w", err)
	}
	if !checked {
		return errors.New("backup integrity check returned no result")
	}

	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read backup schema version: %w", err)
	}
	if version < 1 || version > len(migrations) {
		return fmt.Errorf("unexpected backup schema version %d", version)
	}
	var count int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&count); err != nil {
		return fmt.Errorf("verify backup messages table: %w", err)
	}
	return nil
}
