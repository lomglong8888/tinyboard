package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenBucketWriteInterval(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := NewTokenBucketLimiter(0.1, 1, 100) // 每 10 秒 1 次

	allowed, retry := limiter.allowAt("192.0.2.1", now)
	if !allowed || retry != 0 {
		t.Fatalf("first request = %v, %v; want allowed", allowed, retry)
	}
	allowed, retry = limiter.allowAt("192.0.2.1", now.Add(time.Second))
	if allowed {
		t.Fatal("second request within interval should be denied")
	}
	if retry < 8999*time.Millisecond || retry > 9001*time.Millisecond {
		t.Errorf("retry = %v, want about 9s", retry)
	}
	if got := retryAfterSeconds(retry); got != 9 {
		t.Errorf("Retry-After seconds = %d, want 9", got)
	}

	// 其他 IP 互不影响。
	if allowed, _ := limiter.allowAt("192.0.2.2", now.Add(time.Second)); !allowed {
		t.Error("different key should have an independent bucket")
	}

	// 到期后重新允许。
	if allowed, _ := limiter.allowAt("192.0.2.1", now.Add(10*time.Second)); !allowed {
		t.Error("request after full interval should be allowed")
	}
	// 突发为 1：即使空闲很久也只积累 1 个令牌。
	if allowed, _ := limiter.allowAt("192.0.2.1", now.Add(100*time.Second)); !allowed {
		t.Error("first request after long idle should be allowed")
	}
	if allowed, _ := limiter.allowAt("192.0.2.1", now.Add(100*time.Second)); allowed {
		t.Error("burst must stay at 1 for write limiter")
	}
}

func TestTokenBucketReadBurst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := NewTokenBucketLimiter(10, 20, 100) // 10/s，突发 20

	for i := 0; i < 20; i++ {
		if allowed, retry := limiter.allowAt("198.51.100.7", now); !allowed {
			t.Fatalf("request %d within burst denied, retry=%v", i+1, retry)
		}
	}
	allowed, retry := limiter.allowAt("198.51.100.7", now)
	if allowed {
		t.Fatal("21st immediate request should be denied")
	}
	if retry < 99*time.Millisecond || retry > 101*time.Millisecond {
		t.Errorf("retry = %v, want about 100ms", retry)
	}
	if allowed, _ := limiter.allowAt("198.51.100.7", now.Add(100*time.Millisecond)); !allowed {
		t.Error("request after refill should be allowed")
	}
}

func TestTokenBucketNilLimiter(t *testing.T) {
	var limiter *TokenBucketLimiter
	if allowed, retry := limiter.Allow("any"); !allowed || retry != 0 {
		t.Errorf("nil limiter should allow: %v %v", allowed, retry)
	}
	if limiter.entryCount() != 0 {
		t.Error("nil limiter entryCount should be 0")
	}
	limiter.cleanup(time.Now())
	if NewTokenBucketLimiter(0, 1, 10) != nil || NewTokenBucketLimiter(1, 0, 10) != nil {
		t.Error("invalid parameters should produce nil limiter")
	}
}

func TestTokenBucketCleanupExpired(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := NewTokenBucketLimiter(1, 1, 100)
	limiter.allowAt("a", now)
	limiter.allowAt("b", now)
	if limiter.entryCount() != 2 {
		t.Fatalf("entries = %d, want 2", limiter.entryCount())
	}
	limiter.cleanup(now.Add(500 * time.Millisecond))
	if limiter.entryCount() != 2 {
		t.Errorf("entries at 0.5s = %d, want 2 (not yet refilled)", limiter.entryCount())
	}
	limiter.cleanup(now.Add(time.Second))
	if limiter.entryCount() != 0 {
		t.Errorf("entries at 1s = %d, want 0", limiter.entryCount())
	}

	// 部分消耗的桶在回满后同样应被清理。
	partial := NewTokenBucketLimiter(1, 10, 100)
	partial.allowAt("p", now)
	partial.cleanup(now.Add(500 * time.Millisecond))
	if partial.entryCount() != 1 {
		t.Error("partially refilled bucket must not be removed")
	}
	partial.cleanup(now.Add(time.Second))
	if partial.entryCount() != 0 {
		t.Error("full bucket should be removed")
	}
}

func TestTokenBucketAutomaticPeriodicCleanup(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := NewTokenBucketLimiter(1, 1, 100)
	limiter.cleanupEvery = 2 * time.Second
	limiter.allowAt("old", now)
	limiter.allowAt("new", now.Add(2*time.Second))
	if limiter.entryCount() != 1 {
		t.Fatalf("entries after periodic cleanup = %d, want 1", limiter.entryCount())
	}
	if _, ok := limiter.buckets["old"]; ok {
		t.Error("expired key should have been removed by periodic cleanup")
	}
	limiter.allowAt("old", now.Add(2*time.Second))
	if limiter.entryCount() != 2 {
		t.Errorf("entries after re-adding old = %d, want 2", limiter.entryCount())
	}
}

func TestTokenBucketMaxEntries(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := NewTokenBucketLimiter(1, 1, 2)
	if allowed, _ := limiter.allowAt("a", now); !allowed {
		t.Fatal("a should be allowed")
	}
	if allowed, _ := limiter.allowAt("b", now); !allowed {
		t.Fatal("b should be allowed")
	}
	allowed, retry := limiter.allowAt("c", now)
	if allowed || retry != time.Second {
		t.Fatalf("c should be denied at capacity: allowed=%v retry=%v", allowed, retry)
	}
	if limiter.entryCount() != 2 {
		t.Fatalf("entries = %d, want 2", limiter.entryCount())
	}
	// 已有 key 仍可正常判定。
	if allowed, _ := limiter.allowAt("a", now.Add(2*time.Second)); !allowed {
		t.Error("existing key should still be usable at capacity after refill")
	}
	// 过期条目被清理后，新 key 可以进入。
	if allowed, _ := limiter.allowAt("c", now.Add(4*time.Second)); !allowed {
		t.Error("new key should be allowed after expired entries are cleaned")
	}
	if limiter.entryCount() > 2 {
		t.Errorf("entries = %d, must not exceed maxEntries", limiter.entryCount())
	}
}

func TestTokenBucketConcurrent(t *testing.T) {
	limiter := NewTokenBucketLimiter(0.0001, 3, 1000)
	var allowedCount atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			key := "client-" + string(rune('a'+g%8))
			for i := 0; i < 200; i++ {
				if allowed, _ := limiter.Allow(key); allowed {
					allowedCount.Add(1)
				}
				if limiter.entryCount() > 1000 {
					t.Errorf("entry count exceeded limit: %d", limiter.entryCount())
					return
				}
			}
		}(g)
	}
	wg.Wait()
	// 8 个 key，每个突发 3 个，测试时间很短，补充量可忽略。
	if got := allowedCount.Load(); got < 8 || got > 8*3+2 {
		t.Errorf("allowed count = %d, want about 24", got)
	}
}
