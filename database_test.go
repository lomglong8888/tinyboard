package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatalf("OpenStore(%q): %v", path, err)
	}
	return store
}

func testDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "data", "board.db")
}

func rawSQLiteDSN(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
}

func seedMessages(t *testing.T, store *Store, n int) {
	t.Helper()
	tx, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := 1; i <= n; i++ {
		if _, err := tx.Exec(`INSERT INTO messages (content, created_at) VALUES (?, ?)`,
			fmt.Sprintf("seed-%d", i), "2026-01-01T00:00:00Z"); err != nil {
			t.Fatalf("seed insert %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed: %v", err)
	}
}

func streamIDs(t *testing.T, store *Store, q ListQuery) []int64 {
	t.Helper()
	ids := []int64{}
	err := store.StreamMessages(context.Background(), q, func(batch []Message) error {
		for _, m := range batch {
			ids = append(ids, m.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamMessages(%+v): %v", q, err)
	}
	return ids
}

func sequentialIDs(from, to int64, step int64) []int64 {
	ids := []int64{}
	for i := from; ; i += step {
		if step > 0 && i > to {
			break
		}
		if step < 0 && i < to {
			break
		}
		ids = append(ids, i)
	}
	return ids
}

func assertIDs(t *testing.T, got, want []int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids length = %d, want %d\ngot:  %v\nwant: %v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids[%d] = %d, want %d\ngot:  %v\nwant: %v", i, got[i], want[i], got, want)
		}
	}
}

func TestOpenStoreAndPragmasOnEveryConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "board.db")
	store := openTestStore(t, path)
	defer store.Close()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file was not created: %v", err)
	}

	ctx := context.Background()
	conns := make([]*sql.Conn, 0, 3)
	for i := 0; i < 3; i++ {
		conn, err := store.db.Conn(ctx)
		if err != nil {
			t.Fatalf("get connection %d: %v", i, err)
		}
		conns = append(conns, conn)
	}
	defer func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}()
	for i, conn := range conns {
		var mode string
		var synchronous, busyTimeout, foreignKeys, userVersion int
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
			t.Fatalf("conn %d journal_mode: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
			t.Fatalf("conn %d synchronous: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVersion); err != nil {
			t.Fatalf("conn %d user_version: %v", i, err)
		}
		if mode != "wal" {
			t.Errorf("conn %d journal_mode = %q, want wal", i, mode)
		}
		if synchronous != 2 {
			t.Errorf("conn %d synchronous = %d, want 2 (FULL)", i, synchronous)
		}
		if busyTimeout != dbBusyTimeout {
			t.Errorf("conn %d busy_timeout = %d, want %d", i, busyTimeout, dbBusyTimeout)
		}
		if foreignKeys != 1 {
			t.Errorf("conn %d foreign_keys = %d, want 1", i, foreignKeys)
		}
		if userVersion != len(migrations) {
			t.Errorf("conn %d user_version = %d, want %d", i, userVersion, len(migrations))
		}
	}

	var count int64
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&count); err != nil {
		t.Fatalf("messages table missing: %v", err)
	}
	if count != 0 {
		t.Errorf("initial count = %d, want 0", count)
	}
}

func TestMigrationPreservesLegacyDataAndRejectsNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", rawSQLiteDSN(t, path))
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE legacy (value TEXT); INSERT INTO legacy VALUES ('keep-me')`); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	store := openTestStore(t, path)
	var legacyValue string
	if err := store.db.QueryRow(`SELECT value FROM legacy`).Scan(&legacyValue); err != nil {
		t.Fatalf("query legacy data: %v", err)
	}
	if legacyValue != "keep-me" {
		t.Errorf("legacy value = %q", legacyValue)
	}
	var version int
	if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("user_version = %d, want %d", version, len(migrations))
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close migrated store: %v", err)
	}

	// 模拟更新版本程序写过的数据库，旧程序必须拒绝打开且不修改文件。
	raw, err = sql.Open("sqlite", rawSQLiteDSN(t, path))
	if err != nil {
		t.Fatalf("open raw again: %v", err)
	}
	if _, err := raw.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations)+1)); err != nil {
		t.Fatalf("bump user_version: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw again: %v", err)
	}

	_, err = OpenStore(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("OpenStore newer schema error = %v, want newer-than-supported", err)
	}
	raw, err = sql.Open("sqlite", rawSQLiteDSN(t, path))
	if err != nil {
		t.Fatalf("reopen raw after rejected migration: %v", err)
	}
	defer raw.Close()
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read version after rejection: %v", err)
	}
	if version != len(migrations)+1 {
		t.Errorf("user_version changed to %d after rejected open", version)
	}
}

func TestMigrationV1ToV2PreservesAuthorDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.db")
	raw, err := sql.Open("sqlite", rawSQLiteDSN(t, path))
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := raw.Exec(migrations[0]); err != nil {
		t.Fatalf("create v1 schema: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO messages (content, created_at) VALUES ('v1 留言', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert v1 message: %v", err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatalf("set v1 version: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	store := openTestStore(t, path)
	defer store.Close()
	ctx := context.Background()
	got, err := store.GetMessage(ctx, 1)
	if err != nil {
		t.Fatalf("GetMessage v1 row: %v", err)
	}
	if got.Content != "v1 留言" || got.Author != "" || got.CreatedAt != "2026-01-01T00:00:00Z" {
		t.Errorf("migrated v1 row = %+v", got)
	}
	var version int
	if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("user_version = %d, want %d", version, len(migrations))
	}
	next, err := store.CreateMessage(ctx, "v2 带作者", "作者")
	if err != nil || next.ID != 2 || next.Author != "作者" {
		t.Errorf("create after v1->v2 migration = %+v, %v", next, err)
	}
}

func TestOpenStoreCorruptFileUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.db")
	original := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte("not-a-real-database-"), 40)...)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	_, err := OpenStore(context.Background(), path)
	if err == nil {
		t.Fatal("OpenStore should fail on corrupt database")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("corrupt file was removed: %v", readErr)
	}
	if !bytes.Equal(original, after) {
		t.Fatal("corrupt database file was modified by OpenStore")
	}

	if _, err := OpenStore(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("OpenStore on directory error = %v", err)
	}
}

func TestCreateGetDeleteAndNoIDReuse(t *testing.T) {
	store := openTestStore(t, testDBPath(t))
	defer store.Close()
	ctx := context.Background()

	first, err := store.CreateMessage(ctx, "第一条", "小明")
	if err != nil {
		t.Fatalf("create first: %v", err)
	}
	if first.ID != 1 {
		t.Errorf("first ID = %d, want 1", first.ID)
	}
	if first.Content != "第一条" || first.Author != "小明" {
		t.Errorf("first message = %+v", first)
	}
	created, err := time.Parse(time.RFC3339, first.CreatedAt)
	if err != nil {
		t.Fatalf("created_at %q is not RFC3339: %v", first.CreatedAt, err)
	}
	if _, offset := created.Zone(); offset != 0 {
		t.Errorf("created_at offset = %d, want UTC", offset)
	}
	if time.Since(created) > time.Minute || time.Until(created) > time.Minute {
		t.Errorf("created_at %q is far from now", first.CreatedAt)
	}

	second, _ := store.CreateMessage(ctx, "second", "")
	third, _ := store.CreateMessage(ctx, "third", "张三")
	if second.ID != 2 || third.ID != 3 {
		t.Errorf("IDs = %d,%d, want 2,3", second.ID, third.ID)
	}

	got, err := store.GetMessage(ctx, 2)
	if err != nil || got != second {
		t.Errorf("GetMessage(2) = %+v, %v; want %+v", got, err, second)
	}
	if _, err := store.GetMessage(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMessage(999) error = %v, want ErrNotFound", err)
	}
	latest, err := store.GetLatest(ctx)
	if err != nil || latest != third {
		t.Errorf("GetLatest = %+v, %v; want %+v", latest, err, third)
	}
	if count, err := store.CountMessages(ctx); err != nil || count != 3 {
		t.Errorf("Count = %d, %v; want 3", count, err)
	}

	deleted, err := store.DeleteMessage(ctx, 3)
	if err != nil || !deleted {
		t.Errorf("delete 3 = %v, %v; want true", deleted, err)
	}
	deleted, err = store.DeleteMessage(ctx, 3)
	if err != nil || deleted {
		t.Errorf("delete 3 again = %v, %v; want false", deleted, err)
	}
	if _, err := store.GetMessage(ctx, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted message still readable: %v", err)
	}

	fourth, err := store.CreateMessage(ctx, "fourth", "Alice")
	if err != nil {
		t.Fatalf("create fourth: %v", err)
	}
	if fourth.ID != 4 {
		t.Errorf("ID after delete = %d, want 4 (deleted IDs must not be reused)", fourth.ID)
	}
	if _, err := store.DeleteMessage(ctx, fourth.ID); err != nil {
		t.Fatalf("delete fourth: %v", err)
	}
	fifth, _ := store.CreateMessage(ctx, "fifth", "")
	if fifth.ID != 5 {
		t.Errorf("ID after second delete = %d, want 5", fifth.ID)
	}
	if count, _ := store.CountMessages(ctx); count != 3 {
		t.Errorf("count after deletes = %d, want 3", count)
	}

	if err := store.Ready(ctx); err != nil {
		t.Errorf("Ready: %v", err)
	}
}

func TestPersistenceAcrossRestart(t *testing.T) {
	path := testDBPath(t)
	store := openTestStore(t, path)
	ctx := context.Background()
	first, err := store.CreateMessage(ctx, "重启前写入\n第二行 🚀", "重启测试者")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store = openTestStore(t, path)
	got, err := store.GetMessage(ctx, first.ID)
	if err != nil {
		t.Fatalf("get after restart: %v", err)
	}
	if got != first {
		t.Errorf("message after restart = %+v, want %+v", got, first)
	}
	second, err := store.CreateMessage(ctx, "重启后写入", "")
	if err != nil {
		t.Fatalf("create after restart: %v", err)
	}
	if second.ID != 2 {
		t.Errorf("ID after restart = %d, want 2", second.ID)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}

	store = openTestStore(t, path)
	defer store.Close()
	if count, err := store.CountMessages(ctx); err != nil || count != 2 {
		t.Errorf("count after second restart = %d, %v; want 2", count, err)
	}
}

func TestListPageAndStreamQuerySemantics(t *testing.T) {
	store := openTestStore(t, testDBPath(t))
	defer store.Close()
	ctx := context.Background()
	seedMessages(t, store, 10)

	page, err := store.ListPage(ctx, 3, 0)
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if len(page) != 3 || page[0].ID != 10 || page[1].ID != 9 || page[2].ID != 8 {
		t.Errorf("ListPage first = %+v", page)
	}
	page, _ = store.ListPage(ctx, 3, 3)
	if len(page) != 3 || page[0].ID != 7 || page[2].ID != 5 {
		t.Errorf("ListPage second = %+v", page)
	}
	page, _ = store.ListPage(ctx, 3, 100)
	if len(page) != 0 {
		t.Errorf("ListPage out of range = %+v", page)
	}

	assertIDs(t, streamIDs(t, store, ListQuery{}), sequentialIDs(1, 10, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 4}), sequentialIDs(5, 10, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 4, Limit: 3}), sequentialIDs(5, 7, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{Limit: 3, Latest: true}), sequentialIDs(8, 10, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{Limit: 100, Latest: true}), sequentialIDs(1, 10, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{Limit: 3, Desc: true}), sequentialIDs(10, 8, -1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 3, Limit: 2, Desc: true}), sequentialIDs(10, 9, -1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 8, Limit: 5, Desc: true}), sequentialIDs(10, 9, -1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 100}), []int64{})
	assertIDs(t, streamIDs(t, store, ListQuery{Limit: 3}), sequentialIDs(1, 3, 1))

	if err := store.StreamMessages(ctx, ListQuery{After: -1}, func([]Message) error { return nil }); err == nil {
		t.Error("negative after should fail")
	}
	if err := store.StreamMessages(ctx, ListQuery{Limit: -1}, func([]Message) error { return nil }); err == nil {
		t.Error("negative limit should fail")
	}
	if err := store.StreamMessages(ctx, ListQuery{Limit: 1, Latest: true, Desc: true}, func([]Message) error { return nil }); err == nil {
		t.Error("latest+desc should fail")
	}
}

func TestStreamMessagesAcrossMultipleBatches(t *testing.T) {
	store := openTestStore(t, testDBPath(t))
	defer store.Close()
	seedMessages(t, store, 300)

	assertIDs(t, streamIDs(t, store, ListQuery{}), sequentialIDs(1, 300, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{Desc: true}), sequentialIDs(300, 1, -1))
	assertIDs(t, streamIDs(t, store, ListQuery{Limit: 150, Latest: true}), sequentialIDs(151, 300, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 100, Limit: 150}), sequentialIDs(101, 250, 1))
	assertIDs(t, streamIDs(t, store, ListQuery{After: 50, Limit: 250, Desc: true}), sequentialIDs(300, 51, -1))

	// 回调返回错误时必须停止后续批次。
	sentinel := errors.New("stop")
	calls := 0
	err := store.StreamMessages(context.Background(), ListQuery{}, func(batch []Message) error {
		calls++
		if len(batch) != 128 {
			t.Errorf("first batch length = %d, want 128", len(batch))
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Errorf("callback error = %v, want sentinel", err)
	}
	if calls != 1 {
		t.Errorf("callback calls = %d, want 1", calls)
	}
}

func TestConcurrentWritesAndReads(t *testing.T) {
	store := openTestStore(t, testDBPath(t))
	defer store.Close()

	const writers = 8
	const perWriter = 10
	const readers = 6
	start := make(chan struct{})
	errCh := make(chan error, 256)
	var wg sync.WaitGroup

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for i := 0; i < perWriter; i++ {
				content := fmt.Sprintf("writer-%d-msg-%d", w, i)
				if _, err := store.CreateMessage(context.Background(), content, fmt.Sprintf("writer-%d", w)); err != nil {
					errCh <- fmt.Errorf("writer %d msg %d: %w", w, i, err)
					return
				}
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			<-start
			for i := 0; i < 25; i++ {
				if _, err := store.CountMessages(context.Background()); err != nil {
					errCh <- fmt.Errorf("reader %d count: %w", r, err)
					return
				}
				if _, err := store.GetLatest(context.Background()); err != nil && !errors.Is(err, ErrNotFound) {
					errCh <- fmt.Errorf("reader %d latest: %w", r, err)
					return
				}
				if _, err := store.ListPage(context.Background(), 10, 0); err != nil {
					errCh <- fmt.Errorf("reader %d list: %w", r, err)
					return
				}
				err := store.StreamMessages(context.Background(), ListQuery{Limit: 5, Latest: true}, func(batch []Message) error {
					if len(batch) == 0 {
						return errors.New("empty batch passed to callback")
					}
					return nil
				})
				if err != nil {
					errCh <- fmt.Errorf("reader %d stream: %w", r, err)
					return
				}
			}
		}(r)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}

	count, err := store.CountMessages(context.Background())
	if err != nil {
		t.Fatalf("final count: %v", err)
	}
	want := int64(writers * perWriter)
	if count != want {
		t.Errorf("final count = %d, want %d (messages lost)", count, want)
	}
	ids := streamIDs(t, store, ListQuery{})
	assertIDs(t, ids, sequentialIDs(1, want, 1))
}

func TestRequestCancellationStopsWork(t *testing.T) {
	store := openTestStore(t, testDBPath(t))
	defer store.Close()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.CreateMessage(canceled, "should-not-exist", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("CreateMessage canceled error = %v, want context.Canceled", err)
	}
	if deleted, err := store.DeleteMessage(canceled, 1); !errors.Is(err, context.Canceled) || deleted {
		t.Errorf("DeleteMessage canceled = %v, %v; want context.Canceled", deleted, err)
	}
	if count, err := store.CountMessages(context.Background()); err != nil || count != 0 {
		t.Errorf("count after canceled create = %d, %v; want 0", count, err)
	}

	seedMessages(t, store, 300)
	ctx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()
	batches, received := 0, 0
	err := store.StreamMessages(ctx, ListQuery{}, func(batch []Message) error {
		batches++
		received += len(batch)
		cancelStream()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("StreamMessages canceled error = %v, want context.Canceled", err)
	}
	if batches != 1 || received != 128 {
		t.Errorf("after cancel: batches=%d received=%d, want 1/128", batches, received)
	}
}

func TestDBErrorStatusMapping(t *testing.T) {
	cases := []struct {
		code int
		want int
	}{
		{5, http.StatusServiceUnavailable},
		{6, http.StatusServiceUnavailable},
		{8, http.StatusServiceUnavailable},
		{10, http.StatusServiceUnavailable},
		{13, http.StatusServiceUnavailable},
		{14, http.StatusServiceUnavailable},
		{517, http.StatusServiceUnavailable},
		{1, http.StatusInternalServerError},
		{11, http.StatusInternalServerError},
		{19, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		err := fmt.Errorf("wrapped: %w", testCodedError{tc.code})
		if got := dbHTTPStatus(err); got != tc.want {
			t.Errorf("dbHTTPStatus(code=%d) = %d, want %d", tc.code, got, tc.want)
		}
	}
	if got := dbHTTPStatus(errors.New("plain")); got != http.StatusInternalServerError {
		t.Errorf("dbHTTPStatus(plain) = %d, want 500", got)
	}
}

type testCodedError struct{ code int }

func (e testCodedError) Error() string { return fmt.Sprintf("sqlite error %d", e.code) }
func (e testCodedError) Code() int     { return e.code }
