package main

import (
	"math"
	"sync"
	"time"
)

// TokenBucketLimiter 是按 key（通常是客户端 IP）隔离的内存令牌桶限流器。
// 写入限流使用 burst=1 的桶，等价于“每个间隔只允许一次”；
// 读取限流使用较大的桶以允许正常的突发访问。
type TokenBucketLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*bucket
	rate         float64 // 每秒补充的令牌数
	burst        float64
	maxEntries   int
	cleanupEvery time.Duration
	lastCleanup  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

const maxLimiterEntries = 100000

// NewTokenBucketLimiter 创建限流器；rate<=0 或 burst<1 时返回 nil（表示关闭限流）。
func NewTokenBucketLimiter(rate float64, burst, maxEntries int) *TokenBucketLimiter {
	if rate <= 0 || burst < 1 {
		return nil
	}
	if maxEntries <= 0 {
		maxEntries = maxLimiterEntries
	}
	return &TokenBucketLimiter{
		buckets:      make(map[string]*bucket),
		rate:         rate,
		burst:        float64(burst),
		maxEntries:   maxEntries,
		cleanupEvery: time.Minute,
	}
}

// Allow 判断当前请求是否被允许；被拒绝时返回建议的重试等待时间。
func (l *TokenBucketLimiter) Allow(key string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	return l.allowAt(key, time.Now())
}

// allowAt 使用指定时间，便于测试令牌补充、过期清理与重试时间。
func (l *TokenBucketLimiter) allowAt(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastCleanup.IsZero() {
		l.lastCleanup = now
	}
	if now.Sub(l.lastCleanup) >= l.cleanupEvery {
		l.cleanupLocked(now)
		l.lastCleanup = now
	}

	b, ok := l.buckets[key]
	if !ok {
		// 达到条目上限时先清理过期条目；仍然满则拒绝新 key，保证内存有界。
		if len(l.buckets) >= l.maxEntries {
			l.cleanupLocked(now)
			if len(l.buckets) >= l.maxEntries {
				return false, time.Second
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}

	needSeconds := (1 - b.tokens) / l.rate
	if needSeconds >= math.MaxInt64/float64(time.Second) {
		return false, time.Duration(math.MaxInt64)
	}
	retry := time.Duration(math.Ceil(needSeconds * float64(time.Second)))
	if retry < time.Millisecond {
		retry = time.Millisecond
	}
	return false, retry
}

// cleanup 清理已完全回满（等价于不存在）的桶。
func (l *TokenBucketLimiter) cleanup(now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cleanupLocked(now)
	l.lastCleanup = now
}

func (l *TokenBucketLimiter) cleanupLocked(now time.Time) {
	for key, b := range l.buckets {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed <= 0 {
			continue
		}
		if b.tokens+elapsed*l.rate >= l.burst {
			delete(l.buckets, key)
		}
	}
}

func (l *TokenBucketLimiter) entryCount() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// retryAfterSeconds 把等待时间向上取整为秒，最小为 1，用于 Retry-After 响应头。
func retryAfterSeconds(d time.Duration) int {
	if d <= 0 {
		return 1
	}
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		return 1
	}
	return secs
}
