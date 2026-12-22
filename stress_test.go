package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentStress 是可选的压力测试，默认跳过。
// 运行方式: TINYBOARD_STRESS=1 go test -run TestConcurrentStress -count=1 -v .
func TestConcurrentStress(t *testing.T) {
	if os.Getenv("TINYBOARD_STRESS") == "" {
		t.Skip("set TINYBOARD_STRESS=1 to run the concurrent stress test")
	}

	const (
		writers    = 32
		perWriter  = 8
		readers    = 16
		iterations = 25
		totalMsgs  = writers * perWriter
	)

	app, store, _ := newTestApp(t, nil)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	transport := &http.Transport{
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 256,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	defer transport.CloseIdleConnections()

	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	goroutinesBefore := runtime.NumGoroutine()

	var readOps atomic.Int64
	ids := make(chan int64, totalMsgs)
	errCh := make(chan error, writers+readers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	startTime := time.Now()

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for i := 0; i < perWriter; i++ {
				content := fmt.Sprintf("压测留言 writer=%d seq=%d 中文 😀\n第二行", w, i)
				req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/messages", strings.NewReader(content))
				if err != nil {
					errCh <- err
					return
				}
				req.Header.Set("Content-Type", "text/plain; charset=utf-8")
				resp, err := client.Do(req)
				if err != nil {
					errCh <- fmt.Errorf("writer %d request %d: %w", w, i, err)
					return
				}
				body, readErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if readErr != nil {
					errCh <- readErr
					return
				}
				if resp.StatusCode != http.StatusCreated {
					errCh <- fmt.Errorf("writer %d status=%d body=%s", w, resp.StatusCode, body)
					return
				}
				var msg Message
				if err := json.Unmarshal(body, &msg); err != nil {
					errCh <- fmt.Errorf("writer %d decode: %w", w, err)
					return
				}
				ids <- msg.ID
			}
		}(w)
	}

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			<-start
			for i := 0; i < iterations; i++ {
				paths := []string{
					"/latest",
					"/api/count",
					"/?page=1",
				}
				if i%5 == 0 {
					paths = append(paths, "/raw", "/api/messages?limit=50")
				}
				for _, path := range paths {
					resp, err := client.Get(ts.URL + path)
					if err != nil {
						errCh <- fmt.Errorf("reader %d GET %s: %w", r, path, err)
						return
					}
					_, readErr := io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if readErr != nil {
						errCh <- fmt.Errorf("reader %d read %s: %w", r, path, readErr)
						return
					}
					readOps.Add(1)
					valid := resp.StatusCode == http.StatusOK ||
						(path == "/latest" && resp.StatusCode == http.StatusNoContent)
					if !valid {
						errCh <- fmt.Errorf("reader %d GET %s status=%d", r, path, resp.StatusCode)
						return
					}
				}
			}
		}(r)
	}

	close(start)
	wg.Wait()
	elapsed := time.Since(startTime)
	close(ids)
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if t.Failed() {
		return
	}

	seen := make(map[int64]bool, totalMsgs)
	for id := range ids {
		if id <= 0 || id > totalMsgs {
			t.Errorf("unexpected message ID %d", id)
		}
		if seen[id] {
			t.Errorf("duplicate message ID %d", id)
		}
		seen[id] = true
	}
	if len(seen) != totalMsgs {
		t.Errorf("got %d distinct IDs, want %d", len(seen), totalMsgs)
	}

	resp, err := client.Get(ts.URL + "/api/count")
	if err != nil {
		t.Fatalf("final count request: %v", err)
	}
	var countBody struct {
		Count int64 `json:"count"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&countBody)
	_ = resp.Body.Close()
	if decodeErr != nil || countBody.Count != totalMsgs {
		t.Fatalf("final count = %d, err=%v; want %d", countBody.Count, decodeErr, totalMsgs)
	}

	resp, err = client.Get(ts.URL + "/raw")
	if err != nil {
		t.Fatalf("final raw request: %v", err)
	}
	rawBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read final raw: %v", err)
	}
	raw := string(rawBytes)
	if strings.Count(raw, "\n\n[")+1 != totalMsgs {
		t.Errorf("raw contains %d message blocks, want %d", strings.Count(raw, "\n\n[")+1, totalMsgs)
	}

	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	ts.Close()
	transport.CloseIdleConnections()
	time.Sleep(50 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	t.Logf("stress summary: writes=%d read_requests=%d elapsed=%s write_rate=%.1f/s",
		totalMsgs, readOps.Load(), elapsed.Round(time.Millisecond), float64(totalMsgs)/elapsed.Seconds())
	t.Logf("memory: heap_before=%dKiB heap_after=%dKiB heap_sys=%dKiB sys=%dKiB",
		memBefore.HeapAlloc/1024, memAfter.HeapAlloc/1024, memAfter.HeapSys/1024, memAfter.Sys/1024)
	t.Logf("goroutines: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	if memAfter.HeapAlloc > 64<<20 {
		t.Errorf("heap grew to %d bytes after stress test", memAfter.HeapAlloc)
	}
	if goroutinesAfter > goroutinesBefore+32 {
		t.Errorf("goroutines grew from %d to %d", goroutinesBefore, goroutinesAfter)
	}
	_ = store
}
