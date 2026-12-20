package main

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"shared/cache"
)

type localWindowEntry struct {
	count   int
	resetAt time.Time
}

// SessionRateLimiter enforces per-session fixed-window rate limits backed by Redis
// with an in-memory fallback so abuse protection never silently disappears during a Redis outage.
type SessionRateLimiter struct {
	cache   *cache.Client
	window  time.Duration
	mu      sync.Mutex
	buckets map[string]localWindowEntry
}

func NewSessionRateLimiter(rdb *cache.Client, window time.Duration) *SessionRateLimiter {
	if window <= 0 {
		window = time.Minute
	}
	return &SessionRateLimiter{
		cache:   rdb,
		window:  window,
		buckets: map[string]localWindowEntry{},
	}
}

func (rl *SessionRateLimiter) Allow(c *gin.Context, sessionID, bucket string, limit int) (allowed bool, remaining int, resetMs int64, usedFallback bool, redisErr error) {
	if rl == nil || limit <= 0 {
		return true, 0, 0, false, nil
	}
	key := fmt.Sprintf("ratelimit:session:%s:%s", sessionID, bucket)
	if rl.cache != nil {
		allowed, remaining, resetMs, err := rl.cache.AllowFixedWindow(c.Request.Context(), key, limit, rl.window)
		if err == nil {
			return allowed, remaining, resetMs, false, nil
		}
		redisErr = err
	}
	allowed, remaining, resetMs = rl.allowLocal(key, limit)
	return allowed, remaining, resetMs, true, redisErr
}

func (rl *SessionRateLimiter) allowLocal(key string, limit int) (bool, int, int64) {
	now := time.Now().UTC()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.buckets) > 5000 {
		for k, v := range rl.buckets {
			if now.After(v.resetAt) {
				delete(rl.buckets, k)
			}
		}
	}

	entry, ok := rl.buckets[key]
	if !ok || now.After(entry.resetAt) {
		entry = localWindowEntry{
			count:   1,
			resetAt: now.Add(rl.window),
		}
		rl.buckets[key] = entry
		return true, maxInt(limit-1, 0), rl.window.Milliseconds()
	}

	entry.count++
	rl.buckets[key] = entry
	resetMs := entry.resetAt.Sub(now).Milliseconds()
	if resetMs < 0 {
		resetMs = 0
	}
	remaining := limit - entry.count
	if remaining < 0 {
		remaining = 0
	}
	return entry.count <= limit, remaining, resetMs
}

func (s *Server) RateLimitMiddleware(bucket string, limitFn func() int) gin.HandlerFunc {
	return s.scopedRateLimitMiddleware(bucket, limitFn, func(c *gin.Context) (string, bool) {
		sessionID, ok := sessionIDFromContext(c)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("ratelimit:session:%s:%s", sessionID, bucket), true
	}, "Too many requests from this session; please retry shortly.")
}

// IPRateLimitMiddleware enforces per-client-IP fixed-window rate limits using Gin's
// ClientIP() (which honors X-Forwarded-For only from configured TRUSTED_PROXIES).
func (s *Server) IPRateLimitMiddleware(bucket string, limitFn func() int) gin.HandlerFunc {
	return s.scopedRateLimitMiddleware(bucket, limitFn, func(c *gin.Context) (string, bool) {
		ip := c.ClientIP()
		if ip == "" {
			return "", false
		}
		return fmt.Sprintf("ratelimit:ip:%s:%s", ip, bucket), true
	}, "Too many requests from this IP address; please retry shortly.")
}

func (s *Server) scopedRateLimitMiddleware(
	_ string,
	limitFn func() int,
	keyFn func(*gin.Context) (string, bool),
	exceededMsg string,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.rateLimiter == nil {
			c.Next()
			return
		}
		key, ok := keyFn(c)
		if !ok {
			c.Next()
			return
		}
		limit := limitFn()
		if limit <= 0 {
			c.Next()
			return
		}
		effectiveFallback := limit
		if s.cfg != nil && s.cfg.GatewayReplicas > 1 {
			effectiveFallback = maxInt(1, limit/s.cfg.GatewayReplicas)
		}

		// Query Redis first at full distributed limit; if Redis is unavailable, either fail closed
		// or enforce replica-divided local fallback limit so multi-replica deployments don't multiply quotas.
		var (
			allowed   bool
			remaining int
			resetMs   int64
		)
		if s.rateLimiter.cache != nil {
			var err error
			allowed, remaining, resetMs, err = s.rateLimiter.cache.AllowFixedWindow(c.Request.Context(), key, limit, s.rateLimiter.window)
			if err != nil {
				if s.metrics != nil {
					s.metrics.RateLimiterFallback.Inc()
				}
				if s.cfg != nil && s.cfg.RateLimitFailClosed {
					writeAPIError(c, http.StatusServiceUnavailable, "RATE_LIMITER_UNAVAILABLE", "Rate limiting store is temporarily unavailable; please retry shortly.")
					c.Abort()
					return
				}
				allowed, remaining, resetMs = s.rateLimiter.allowLocal(key, effectiveFallback)
				limit = effectiveFallback
			}
		} else {
			allowed, remaining, resetMs = s.rateLimiter.allowLocal(key, effectiveFallback)
			limit = effectiveFallback
		}

		c.Header("X-RateLimit-Limit", strconv.Itoa(limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(remaining))
		if !allowed {
			retryAfterSec := (resetMs + 999) / 1000
			if retryAfterSec < 1 {
				retryAfterSec = 1
			}
			c.Header("Retry-After", strconv.FormatInt(retryAfterSec, 10))
			writeAPIError(c, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", exceededMsg)
			c.Abort()
			return
		}
		c.Next()
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
