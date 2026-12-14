package auth

import (
	"math"
	"sync"
	"time"
)

type bucket struct {
	tokens   float64
	lastSeen time.Time
}

// RateLimiter implements an in-memory per-IP token bucket limiter.
type RateLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*bucket
	capacity     float64
	refillPerSec float64
	staleAfter   time.Duration
	lastCleanup  time.Time
	nowFunc      func() time.Time
}

// NewRateLimiter creates a limiter allowing `burst` immediate attempts and refilling
// `ratePerMinute` attempts per minute per IP.
func NewRateLimiter(burst int, ratePerMinute float64) *RateLimiter {
	if burst < 1 {
		burst = 1
	}
	if ratePerMinute <= 0 {
		ratePerMinute = 5
	}
	return &RateLimiter{
		buckets:      make(map[string]*bucket),
		capacity:     float64(burst),
		refillPerSec: ratePerMinute / 60.0,
		staleAfter:   30 * time.Minute,
		lastCleanup:  time.Now(),
		nowFunc:      time.Now,
	}
}

// Allow consumes one token for the given key. When rejected, retryAfter indicates
// how long until the next token becomes available.
func (rl *RateLimiter) Allow(key string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.nowFunc()
	if now.Sub(rl.lastCleanup) > 5*time.Minute || len(rl.buckets) > 4096 {
		rl.cleanupLocked(now)
	}

	b, ok := rl.buckets[key]
	if !ok {
		b = &bucket{
			tokens:   rl.capacity,
			lastSeen: now,
		}
		rl.buckets[key] = b
	}

	elapsed := now.Sub(b.lastSeen).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(rl.capacity, b.tokens+elapsed*rl.refillPerSec)
		b.lastSeen = now
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}

	needed := 1.0 - b.tokens
	waitSec := math.Ceil(needed / rl.refillPerSec)
	if waitSec < 1 {
		waitSec = 1
	}
	return false, time.Duration(waitSec) * time.Second
}

func (rl *RateLimiter) cleanupLocked(now time.Time) {
	for k, b := range rl.buckets {
		if now.Sub(b.lastSeen) > rl.staleAfter {
			delete(rl.buckets, k)
		}
	}
	rl.lastCleanup = now
}
