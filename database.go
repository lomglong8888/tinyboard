package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	dbMaxOpenConns = 8
	dbBusyTimeout  = 5000 // 毫秒
)

// migrations 按顺序保存数据库迁移脚本，索引 0 对应用户版本 0 -> 1。
var migrations = []string{
	`CREATE TABLE messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		content TEXT NOT NULL CHECK (length(content) > 0),
		created_at TEXT NOT NULL
	);`,
	`ALTER TABLE messages ADD COLUMN author TEXT NOT NULL DEFAULT '';`,
}

// Message 是对外暴露的留言结构，CreatedAt 使用 UTC RFC3339 字符串。
// Author 为空表示匿名留言，此时 JSON 中省略 author 字段以保持匿名留言格式兼容。
type Message struct {
	ID        int64  `json:"id"`
	Content   string `json:"content"`
	Author    string `json:"author,omitempty"`
	CreatedAt string `json:"created_at"`
}

// ErrNotFound 表示指定留言不存在。
var ErrNotFound = errors.New("message not found")

// ListQuery 描述留言查询。零值表示按 ID 升序返回全部留言。
type ListQuery struct {
	After  int64 // 仅返回 ID 大于 After 的留言
	Limit  int64 // 0 表示不限制
	Desc   bool  // 按 ID 降序
	Latest bool  // 仅在 Limit>0、After 未指定且未指定排序时使用：取最新 Limit 条并升序返回

	maxID int64
}

// Store 封装 SQLite 数据库访问。写入通过容量为 1 的信号量串行化，读取可并发。
type Store struct {
	db       *sql.DB
	writeSem chan struct{}
}

// sqliteFileURI 生成跨平台的 SQLite file URI。
// Windows 绝对路径以盘符开头，需要补前导斜杠，否则会被解析为 file:C:/... 并报 invalid uri authority。
func sqliteFileURI(path string, query url.Values) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash, RawQuery: query.Encode()}).String()
}

// sqliteDSN 生成应用连接使用的 file URI，所有连接都会应用相同的 PRAGMA。
func sqliteDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve database path: %w", err)
	}
	q := url.Values{}
	q.Set("_busy_timeout", fmt.Sprintf("%d", dbBusyTimeout))
	q.Set("_journal_mode", "WAL")
	q.Set("_synchronous", "FULL")
	q.Set("_foreign_keys", "ON")
	q.Set("_txlock", "immediate")
	return sqliteFileURI(abs, q), nil
}

// OpenStore 打开或初始化数据库。失败时不会删除或覆盖任何已有文件。
func OpenStore(ctx context.Context, path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if fi, statErr := os.Stat(abs); statErr == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("database path %q is a directory", path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat database: %w", statErr)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsn, err := sqliteDSN(abs)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(dbMaxOpenConns)
	db.SetMaxIdleConns(dbMaxOpenConns)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(5 * time.Minute)

	ok := false
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()

	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return nil, fmt.Errorf("read journal mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return nil, fmt.Errorf("database journal mode is %q, want wal", mode)
	}
	if err := migrate(ctx, db); err != nil {
		return nil, err
	}

	ok = true
	return &Store{db: db, writeSem: make(chan struct{}, 1)}, nil
}

// migrate 使用 PRAGMA user_version 管理结构版本，并在写事务中原子地应用迁移。
func migrate(ctx context.Context, db *sql.DB) error {
	for {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()

		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		if version < 0 {
			return fmt.Errorf("invalid database schema version %d", version)
		}
		if version > len(migrations) {
			return fmt.Errorf("database schema version %d is newer than supported version %d", version, len(migrations))
		}
		if version == len(migrations) {
			if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
				return fmt.Errorf("finish schema check: %w", err)
			}
			committed = true
			return nil
		}
		if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
			return fmt.Errorf("apply migration to version %d: %w", version+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
			return fmt.Errorf("set schema version %d: %w", version+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration to version %d: %w", version+1, err)
		}
		committed = true
	}
}

// Close 关闭底层连接池。
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) acquireWrite(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.writeSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) releaseWrite() {
	<-s.writeSem
}

// CreateMessage 在事务提交成功后才返回新留言。author 为空表示匿名留言。
func (s *Store) CreateMessage(ctx context.Context, content, author string) (Message, error) {
	if err := s.acquireWrite(ctx); err != nil {
		return Message{}, err
	}
	defer s.releaseWrite()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, fmt.Errorf("begin create transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	createdAt := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages (content, author, created_at) VALUES (?, ?, ?)`, content, author, createdAt)
	if err != nil {
		return Message{}, fmt.Errorf("insert message: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, fmt.Errorf("read inserted id: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Message{}, fmt.Errorf("commit message: %w", err)
	}
	return Message{ID: id, Content: content, Author: author, CreatedAt: createdAt}, nil
}

// DeleteMessage 删除指定留言并返回是否真的删除了记录。ID 不会被后续留言复用。
func (s *Store) DeleteMessage(ctx context.Context, id int64) (bool, error) {
	if err := s.acquireWrite(ctx); err != nil {
		return false, err
	}
	defer s.releaseWrite()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin delete transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete message: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read deleted row count: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit delete: %w", err)
	}
	return affected > 0, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMessage(row rowScanner) (Message, error) {
	var m Message
	if err := row.Scan(&m.ID, &m.Content, &m.Author, &m.CreatedAt); err != nil {
		return Message{}, err
	}
	return m, nil
}

// GetMessage 按 ID 读取单条留言。
func (s *Store) GetMessage(ctx context.Context, id int64) (Message, error) {
	m, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT id, content, author, created_at FROM messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("get message: %w", err)
	}
	return m, nil
}

// GetLatest 返回最新一条留言。
func (s *Store) GetLatest(ctx context.Context) (Message, error) {
	m, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT id, content, author, created_at FROM messages ORDER BY id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("get latest message: %w", err)
	}
	return m, nil
}

// CountMessages 返回留言总数。
func (s *Store) CountMessages(ctx context.Context) (int64, error) {
	var count int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count messages: %w", err)
	}
	return count, nil
}

// ListPage 按 ID 从新到旧返回一页留言，用于浏览器页面。
func (s *Store) ListPage(ctx context.Context, limit, offset int64) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, content, author, created_at FROM messages ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list page: %w", err)
	}
	defer rows.Close()

	msgs := make([]Message, 0, limit)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan page message: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate page: %w", err)
	}
	return msgs, nil
}

// StreamMessages 以 keyset 分批读取留言，每批最多 128 条。
// 每批查询结束后立即释放 rows，避免慢客户端长时间持有读快照阻塞 WAL 检查点。
// 回调收到的切片仅在本次调用期间有效。
func (s *Store) StreamMessages(ctx context.Context, q ListQuery, fn func([]Message) error) error {
	if q.After < 0 {
		return errors.New("invalid negative after")
	}
	if q.Limit < 0 {
		return errors.New("invalid negative limit")
	}
	if q.Latest {
		if q.Limit == 0 || q.After != 0 || q.Desc {
			return errors.New("invalid latest query")
		}
		var cutoff, maxID int64
		err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE((SELECT id FROM messages ORDER BY id DESC LIMIT 1 OFFSET ?), 0), COALESCE((SELECT MAX(id) FROM messages), 0)`,
			q.Limit-1,
		).Scan(&cutoff, &maxID)
		if err != nil {
			return fmt.Errorf("resolve latest window: %w", err)
		}
		if cutoff > 0 {
			q.After = cutoff - 1
		} else {
			q.After = 0
		}
		q.maxID = maxID
		q.Latest = false
	}

	const batchLimit int64 = 128
	remaining := q.Limit
	lastID := q.After
	hasLast := false

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		size := batchLimit
		if remaining > 0 && remaining < size {
			size = remaining
		}

		var (
			rows *sql.Rows
			err  error
		)
		switch {
		case q.Desc && hasLast:
			rows, err = s.db.QueryContext(ctx,
				`SELECT id, content, author, created_at FROM messages WHERE id > ? AND id < ? ORDER BY id DESC LIMIT ?`,
				q.After, lastID, size)
		case q.Desc:
			rows, err = s.db.QueryContext(ctx,
				`SELECT id, content, author, created_at FROM messages WHERE id > ? ORDER BY id DESC LIMIT ?`,
				q.After, size)
		case q.maxID > 0:
			rows, err = s.db.QueryContext(ctx,
				`SELECT id, content, author, created_at FROM messages WHERE id > ? AND id <= ? ORDER BY id ASC LIMIT ?`,
				lastID, q.maxID, size)
		default:
			rows, err = s.db.QueryContext(ctx,
				`SELECT id, content, author, created_at FROM messages WHERE id > ? ORDER BY id ASC LIMIT ?`,
				lastID, size)
		}
		if err != nil {
			return fmt.Errorf("query message batch: %w", err)
		}

		batch := make([]Message, 0, int(size))
		for rows.Next() {
			m, scanErr := scanMessage(rows)
			if scanErr != nil {
				_ = rows.Close()
				return fmt.Errorf("scan message batch: %w", scanErr)
			}
			batch = append(batch, m)
		}
		iterErr := rows.Err()
		closeErr := rows.Close()
		if iterErr != nil {
			return fmt.Errorf("iterate message batch: %w", iterErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close message batch: %w", closeErr)
		}
		if len(batch) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(batch); err != nil {
			return err
		}

		lastID = batch[len(batch)-1].ID
		hasLast = true
		if remaining > 0 {
			remaining -= int64(len(batch))
			if remaining <= 0 {
				return nil
			}
		}
		if len(batch) < int(size) {
			return nil
		}
	}
}

// Ready 检查数据库是否可以执行查询。
func (s *Store) Ready(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

// sqlitePrimaryCode 提取 SQLite 主错误码；非 SQLite 错误返回 0。
func sqlitePrimaryCode(err error) int {
	var coder interface{ Code() int }
	if errors.As(err, &coder) {
		return coder.Code() & 0xff
	}
	return 0
}

// dbHTTPStatus 将存储层错误映射为对客户端安全的状态码。
// BUSY/LOCKED/READONLY/IOERR/FULL/CANTOPEN 属于暂时不可用或存储故障，返回 503。
func dbHTTPStatus(err error) int {
	switch sqlitePrimaryCode(err) {
	case 5, 6, 8, 10, 13, 14: // BUSY, LOCKED, READONLY, IOERR, FULL, CANTOPEN
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
