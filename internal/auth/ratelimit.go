package auth

import (
	"math"
	"sync"
	"time"
)

const (
	defaultLoginBurst          = 5
	defaultLoginRatePerMinute  = 5
	rateLimiterCleanupInterval = 5 * time.Minute
	rateLimiterStaleTTL        = 30 * time.Minute
	maxTrackedIPBuckets        = 4_096
)

type tokenBucket struct {
	tokens   float64
	lastSeen time.Time
}

// RateLimiter implements an in-memory per-IP token bucket limiter.
type RateLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*tokenBucket
	capacity     float64
	refillPerSec float64
	staleAfter   time.Duration
	lastCleanup  time.Time
	clock        func() time.Time
}

// NewRateLimiter creates a limiter allowing burst immediate attempts and
// refilling ratePerMinute attempts per minute per IP.
func NewRateLimiter(burst int, ratePerMinute float64, clock func() time.Time) *RateLimiter {
	if burst < 1 {
		burst = 1
	}
	if ratePerMinute <= 0 {
		ratePerMinute = defaultLoginRatePerMinute
	}
	if clock == nil {
		clock = utcNow
	}
	return &RateLimiter{
		buckets:      make(map[string]*tokenBucket),
		capacity:     float64(burst),
		refillPerSec: ratePerMinute / 60.0,
		staleAfter:   rateLimiterStaleTTL,
		lastCleanup:  clock().UTC(),
		clock:        clock,
	}
}

// Allow consumes one token for the given key. When rejected, retryAfter
// indicates how long until the next token becomes available.
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock().UTC()
	if now.Sub(l.lastCleanup) > rateLimiterCleanupInterval || len(l.buckets) > maxTrackedIPBuckets {
		l.cleanupLocked(now)
	}

	entry := l.getOrCreateBucketLocked(key, now)
	elapsedSeconds := now.Sub(entry.lastSeen).Seconds()
	if elapsedSeconds > 0 {
		entry.tokens = math.Min(l.capacity, entry.tokens+elapsedSeconds*l.refillPerSec)
		entry.lastSeen = now
	}

	if entry.tokens >= 1.0 {
		entry.tokens -= 1.0
		return true, 0
	}

	neededTokens := 1.0 - entry.tokens
	waitSeconds := math.Max(1, math.Ceil(neededTokens/l.refillPerSec))
	return false, time.Duration(waitSeconds) * time.Second
}

func (l *RateLimiter) getOrCreateBucketLocked(key string, now time.Time) *tokenBucket {
	entry, ok := l.buckets[key]
	if ok {
		return entry
	}
	entry = &tokenBucket{
		tokens:   l.capacity,
		lastSeen: now,
	}
	l.buckets[key] = entry
	return entry
}

func (l *RateLimiter) cleanupLocked(now time.Time) {
	for key, entry := range l.buckets {
		if now.Sub(entry.lastSeen) > l.staleAfter {
			delete(l.buckets, key)
		}
	}
	l.lastCleanup = now
}

func utcNow() time.Time {
	return time.Now().UTC()
}
