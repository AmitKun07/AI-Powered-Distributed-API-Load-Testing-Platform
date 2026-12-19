package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	StatusTTL   = 15 * time.Minute
	MetadataTTL = 30 * time.Minute
	ResultTTL   = 30 * time.Minute
)

// TestStatusCache holds fast-access status fields stored at test:{test_id}:status.
type TestStatusCache struct {
	TestID             string     `json:"test_id"`
	Status             string     `json:"status"`
	TotalRequests      int        `json:"total_requests"`
	SuccessfulRequests int        `json:"successful_requests"`
	FailedRequests     int        `json:"failed_requests"`
	ErrorMessage       string     `json:"error_message,omitempty"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// Client wraps go-redis with namespaced keys, observability hooks, and graceful degradation.
type Client struct {
	rdb     *redis.Client
	log     *slog.Logger
	onHit   func()
	onMiss  func()
	onError func()
}

// SetHooks registers optional cache hit, miss, and error callbacks for metrics.
func (c *Client) SetHooks(onHit, onMiss, onError func()) {
	if c == nil {
		return
	}
	c.onHit = onHit
	c.onMiss = onMiss
	c.onError = onError
}

// NewClient initializes a Redis client with retry checks. If Redis cannot be
// reached at startup, it still returns a Client (or nil if URL invalid) so callers
// can degrade gracefully to PostgreSQL.
func NewClient(ctx context.Context, redisURL string, logger *slog.Logger) (*Client, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("invalid REDIS_URL: %w", err)
	}
	opts.DialTimeout = 3 * time.Second
	opts.ReadTimeout = 2 * time.Second
	opts.WriteTimeout = 2 * time.Second

	rdb := redis.NewClient(opts)
	c := &Client{rdb: rdb, log: logger}

	for attempt := 1; attempt <= 5; attempt++ {
		if err := c.HealthCheck(ctx); err == nil {
			return c, nil
		}
		if attempt < 5 {
			select {
			case <-ctx.Done():
				return c, nil
			case <-time.After(1 * time.Second):
			}
		}
	}
	if logger != nil {
		logger.Warn("redis unavailable at startup, continuing with PostgreSQL fallback")
	}
	return c, nil
}

func StatusKey(testID string) string   { return "test:" + testID + ":status" }
func MetadataKey(testID string) string { return "test:" + testID + ":metadata" }
func ResultKey(testID string) string   { return "test:" + testID + ":results" }

func (c *Client) Close() error {
	if c == nil || c.rdb == nil {
		return nil
	}
	return c.rdb.Close()
}

func (c *Client) HealthCheck(ctx context.Context) error {
	if c == nil || c.rdb == nil {
		return fmt.Errorf("redis client not configured")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return c.rdb.Ping(pingCtx).Err()
}

func (c *Client) SetStatus(ctx context.Context, st TestStatusCache) {
	if c == nil || c.rdb == nil {
		return
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := c.rdb.Set(opCtx, StatusKey(st.TestID), b, StatusTTL).Err(); err != nil {
		if c.onError != nil {
			c.onError()
		}
		if c.log != nil {
			c.log.Warn("redis SetStatus failed", "test_id", st.TestID, "error", err.Error())
		}
	}
}

func (c *Client) GetStatus(ctx context.Context, testID string) (*TestStatusCache, bool) {
	if c == nil || c.rdb == nil {
		return nil, false
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	val, err := c.rdb.Get(opCtx, StatusKey(testID)).Bytes()
	if err != nil {
		if err == redis.Nil {
			if c.onMiss != nil {
				c.onMiss()
			}
		} else if c.onError != nil {
			c.onError()
		}
		return nil, false
	}
	var st TestStatusCache
	if err := json.Unmarshal(val, &st); err != nil {
		if c.onError != nil {
			c.onError()
		}
		return nil, false
	}
	if c.onHit != nil {
		c.onHit()
	}
	return &st, true
}

func (c *Client) SetJSON(ctx context.Context, key string, value any, ttl time.Duration) {
	if c == nil || c.rdb == nil {
		return
	}
	b, err := json.Marshal(value)
	if err != nil {
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := c.rdb.Set(opCtx, key, b, ttl).Err(); err != nil {
		if c.onError != nil {
			c.onError()
		}
		if c.log != nil {
			c.log.Warn("redis SetJSON failed", "key", key, "error", err.Error())
		}
	}
}

func (c *Client) GetJSON(ctx context.Context, key string, dest any) bool {
	if c == nil || c.rdb == nil {
		return false
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	val, err := c.rdb.Get(opCtx, key).Bytes()
	if err != nil {
		if err == redis.Nil {
			if c.onMiss != nil {
				c.onMiss()
			}
		} else if c.onError != nil {
			c.onError()
		}
		return false
	}
	if err := json.Unmarshal(val, dest); err != nil {
		if c.onError != nil {
			c.onError()
		}
		return false
	}
	if c.onHit != nil {
		c.onHit()
	}
	return true
}

func (c *Client) InvalidateTest(ctx context.Context, testID string) {
	if c == nil || c.rdb == nil {
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = c.rdb.Del(opCtx, StatusKey(testID), MetadataKey(testID), ResultKey(testID)).Err()
}

var slidingRateLimitScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
local pttl = redis.call("PTTL", KEYS[1])
if current == 1 or pttl < 0 then
  redis.call("PEXPIRE", KEYS[1], ARGV[1])
  pttl = tonumber(ARGV[1])
end
return {current, pttl}
`)

// AllowFixedWindow executes an atomic Redis INCR+PEXPIRE rate-limit check.
// Returns (allowed, remaining, resetMs, err). When Redis is unavailable, err is non-nil
// so callers can apply a local fallback limiter rather than failing open silently.
func (c *Client) AllowFixedWindow(ctx context.Context, key string, limit int, window time.Duration) (bool, int, int64, error) {
	if c == nil || c.rdb == nil {
		return false, 0, 0, fmt.Errorf("redis client not configured")
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	res, err := slidingRateLimitScript.Run(opCtx, c.rdb, []string{key}, window.Milliseconds()).Slice()
	if err != nil {
		if c.onError != nil {
			c.onError()
		}
		return false, 0, 0, err
	}
	if len(res) < 2 {
		return false, 0, 0, fmt.Errorf("unexpected redis rate limit script response")
	}
	count, ok1 := res[0].(int64)
	pttl, ok2 := res[1].(int64)
	if !ok1 || !ok2 {
		return false, 0, 0, fmt.Errorf("invalid redis rate limit script types")
	}
	remaining := limit - int(count)
	if remaining < 0 {
		remaining = 0
	}
	return int(count) <= limit, remaining, pttl, nil
}
