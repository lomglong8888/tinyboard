package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func copyFileForTest(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

func TestBackupDatabaseAndRestore(t *testing.T) {
	ctx := context.Background()
	srcPath := testDBPath(t)
	store := openTestStore(t, srcPath)
	created := make([]Message, 0, 3)
	for i, content := range []string{"第一条\n多行", "第二条 😀", "third message"} {
		author := "小明"
		if i == 1 {
			author = ""
		}
		msg, err := store.CreateMessage(ctx, content, author)
		if err != nil {
			t.Fatalf("create seed message: %v", err)
		}
		created = append(created, msg)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close source: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "backups", "backup.db")
	if err := BackupDatabase(ctx, srcPath, outPath); err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}

	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	// Windows 不使用 Unix 权限位，os.Stat 报告的 0666 无法反映实际 ACL。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("backup permissions = %o, want 600", info.Mode().Perm())
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(outPath), ".tinyboard-backup-*"))
	if err != nil || len(leftovers) != 0 {
		t.Errorf("temporary backup files left behind: %v (err=%v)", leftovers, err)
	}
	if err := verifyBackup(ctx, outPath); err != nil {
		t.Errorf("verifyBackup on published backup: %v", err)
	}
	originalBackupBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}

	// 第二次备份到同一路径必须失败，并且不得覆盖已有备份。
	if err := BackupDatabase(ctx, srcPath, outPath); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second backup to same output error = %v, want already exists", err)
	}
	afterBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("re-read backup: %v", err)
	}
	if !bytes.Equal(originalBackupBytes, afterBytes) {
		t.Fatal("existing backup was overwritten")
	}

	// 恢复演练：把备份复制到新的数据路径后按普通数据库打开。
	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	copyFileForTest(t, outPath, restoredPath)
	restored := openTestStore(t, restoredPath)
	defer restored.Close()

	if count, err := restored.CountMessages(ctx); err != nil || count != 3 {
		t.Fatalf("restored count = %d, %v; want 3", count, err)
	}
	for _, want := range created {
		got, err := restored.GetMessage(ctx, want.ID)
		if err != nil {
			t.Fatalf("restored GetMessage(%d): %v", want.ID, err)
		}
		if got != want {
			t.Errorf("restored message %d = %+v, want %+v", want.ID, got, want)
		}
	}
	// AUTOINCREMENT 序列包含在备份中，恢复后不会复用 ID。
	next, err := restored.CreateMessage(ctx, "after restore", "恢复测试")
	if err != nil {
		t.Fatalf("create after restore: %v", err)
	}
	if next.ID != 4 {
		t.Errorf("ID after restore = %d, want 4", next.ID)
	}
}

func TestBackupDatabaseRejectsInvalidTargets(t *testing.T) {
	ctx := context.Background()
	srcPath := testDBPath(t)
	store := openTestStore(t, srcPath)
	if _, err := store.CreateMessage(ctx, "hello", ""); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if err := BackupDatabase(ctx, srcPath, srcPath); err == nil || !strings.Contains(err.Error(), "differ") {
		t.Errorf("backup onto source error = %v, want path-differs error", err)
	}
	if err := BackupDatabase(ctx, filepath.Join(t.TempDir(), "missing.db"), filepath.Join(t.TempDir(), "out.db")); err == nil {
		t.Error("backup of missing source should fail")
	}

	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	corruptData := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte("broken-"), 50)...)
	if err := os.WriteFile(corruptPath, corruptData, 0o600); err != nil {
		t.Fatalf("write corrupt source: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "out.db")
	if err := BackupDatabase(ctx, corruptPath, outPath); err == nil {
		t.Error("backup of corrupt source should fail")
	}
	if _, err := os.Stat(outPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failed backup left output file behind (stat err=%v)", err)
	}
	after, err := os.ReadFile(corruptPath)
	if err != nil || !bytes.Equal(after, corruptData) {
		t.Error("corrupt source database was modified by backup attempt")
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(outPath), ".tinyboard-backup-*"))
	if len(leftovers) != 0 {
		t.Errorf("failed backup left temporary files: %v", leftovers)
	}
}

func TestBackupUnderConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	srcPath := testDBPath(t)
	store := openTestStore(t, srcPath)
	const initial = 20
	const concurrent = 60
	seedMessages(t, store, initial)

	started := make(chan struct{})
	writerErr := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= concurrent; i++ {
			if _, err := store.CreateMessage(ctx, fmt.Sprintf("concurrent-%d", i), "并发作者"); err != nil {
				writerErr <- err
				return
			}
			if i == 10 {
				close(started)
			}
		}
	}()

	select {
	case <-started:
	case err := <-writerErr:
		t.Fatalf("writer failed before backup: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not make progress")
	}

	outPath := filepath.Join(t.TempDir(), "online-backup.db")
	backupErr := BackupDatabase(ctx, srcPath, outPath)
	wg.Wait()
	select {
	case err := <-writerErr:
		t.Fatalf("writer failed during backup: %v", err)
	default:
	}
	if backupErr != nil {
		t.Fatalf("online BackupDatabase: %v", backupErr)
	}

	total, err := store.CountMessages(ctx)
	if err != nil {
		t.Fatalf("final count: %v", err)
	}
	if total != initial+concurrent {
		t.Fatalf("source count = %d, want %d", total, initial+concurrent)
	}
	original := make(map[int64]Message)
	if err := store.StreamMessages(ctx, ListQuery{}, func(batch []Message) error {
		for _, m := range batch {
			original[m.ID] = m
		}
		return nil
	}); err != nil {
		t.Fatalf("stream source: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close source: %v", err)
	}

	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	copyFileForTest(t, outPath, restoredPath)
	restored := openTestStore(t, restoredPath)
	defer restored.Close()

	var backupMessages []Message
	if err := restored.StreamMessages(ctx, ListQuery{}, func(batch []Message) error {
		backupMessages = append(backupMessages, batch...)
		return nil
	}); err != nil {
		t.Fatalf("stream backup: %v", err)
	}
	if len(backupMessages) < initial+10 || len(backupMessages) > initial+concurrent {
		t.Errorf("backup count = %d, want between %d and %d", len(backupMessages), initial+10, initial+concurrent)
	}
	for i, m := range backupMessages {
		if i > 0 && m.ID <= backupMessages[i-1].ID {
			t.Errorf("backup messages not strictly ascending at index %d: %d after %d", i, m.ID, backupMessages[i-1].ID)
		}
		want, ok := original[m.ID]
		if !ok || want != m {
			t.Errorf("backup message %+v does not match committed source row %+v", m, want)
		}
	}
}
