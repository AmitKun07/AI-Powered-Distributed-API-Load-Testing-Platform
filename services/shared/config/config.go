package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config holds validated runtime configuration shared across Go services.
type Config struct {
	AppEnv                           string
	ServiceName                      string
	ServerPort                       string
	MetricsPort                      string
	DatabaseURL                      string
	RedisURL                         string
	KafkaBrokers                     []string
	KafkaJobsTopic                   string
	KafkaMetricsTopic                string
	KafkaJobsDLQTopic                string
	KafkaMetricsDLQTopic             string
	FrontendOrigins                  []string
	AIAnalyzerURL                    string
	WorkerConcurrencyLimit           int
	MaxRequests                      int
	MaxConcurrency                   int
	DefaultTimeoutMs                 int
	MaxTimeoutMs                     int
	MaxBodyBytes                     int
	AllowPrivateTargets              bool
	Allow3xxSuccess                  bool
	RunningInDocker                  bool
	LogLevel                         string
	AnonymousSessionTTLDays          int
	CookieName                       string
	CookieSecure                     bool
	CookieSameSite                   string
	AnonymousMaxActiveTests          int
	AnonymousMaxTestsPerHour         int
	AnonymousMaxBulkTestsPerHour     int
	AnonymousMaxRequestsPerTest      int
	AnonymousMaxConcurrency          int
	AnonymousMaxTestDurationSecs     int
	AnonymousMaxBulkItems            int
	AnonymousRateLimitPerMin         int
	AnonymousSessionCreateRatePerMin int
	IPRateLimitPerMin                int
	GlobalMaxActiveTests             int
	DisableNewTests                  bool
	DisableAIAnalysis                bool
	GatewayReplicas                  int
	RateLimitFailClosed              bool
	TrustedProxies                   []string
	InternalServiceSecret            string
}

// LookupFunc abstracts environment variable lookup for deterministic testing.
type LookupFunc func(string) (string, bool)

// Load reads and validates configuration from process environment variables.
func Load(serviceName string) (*Config, error) {
	return LoadFromLookup(serviceName, os.LookupEnv)
}

// LoadFromLookup reads and validates configuration using a custom lookup function.
func LoadFromLookup(serviceName string, lookup LookupFunc) (*Config, error) {
	get := func(key, fallback string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return fallback
	}
	getInt := func(key string, fallback int) (int, error) {
		raw, ok := lookup(key)
		if !ok || strings.TrimSpace(raw) == "" {
			return fallback, nil
		}
		val, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return 0, fmt.Errorf("invalid integer for %s", key)
		}
		return val, nil
	}
	getBool := func(key string, fallback bool) (bool, error) {
		raw, ok := lookup(key)
		if !ok || strings.TrimSpace(raw) == "" {
			return fallback, nil
		}
		val, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return false, fmt.Errorf("invalid boolean for %s", key)
		}
		return val, nil
	}

	inDocker, err := getBool("RUNNING_IN_DOCKER", false)
	if err != nil {
		return nil, err
	}

	dbURL, err := resolveDatabaseURL(lookup, inDocker)
	if err != nil {
		return nil, err
	}

	defaultRedis := "redis://localhost:6379/0"
	if inDocker {
		defaultRedis = "redis://redis:6379/0"
	}
	redisURL := get("REDIS_URL", defaultRedis)

	defaultBrokers := "localhost:9092"
	if inDocker {
		defaultBrokers = "kafka:9092"
	}
	brokersRaw := get("KAFKA_BROKERS", defaultBrokers)
	brokers := splitCSV(brokersRaw)
	if len(brokers) == 0 {
		return nil, fmt.Errorf("KAFKA_BROKERS must contain at least one broker address")
	}

	defaultAIURL := "http://localhost:5000"
	if inDocker {
		defaultAIURL = "http://ai-analyzer:5000"
	}

	defaultMetricsPort := "9090"
	if serviceName == "metrics-processor" {
		defaultMetricsPort = "9091"
	}

	workerLimit, err := getInt("WORKER_CONCURRENCY_LIMIT", 200)
	if err != nil {
		return nil, err
	}
	maxReq, err := getInt("MAX_REQUESTS", 100000)
	if err != nil {
		return nil, err
	}
	maxConc, err := getInt("MAX_CONCURRENCY", 500)
	if err != nil {
		return nil, err
	}
	defaultTimeout, err := getInt("DEFAULT_TIMEOUT_MS", 10000)
	if err != nil {
		return nil, err
	}
	maxTimeout, err := getInt("MAX_TIMEOUT_MS", 60000)
	if err != nil {
		return nil, err
	}
	maxBody, err := getInt("MAX_BODY_BYTES", 1048576)
	if err != nil {
		return nil, err
	}
	allowPrivate, err := getBool("ALLOW_PRIVATE_TARGETS", false)
	if err != nil {
		return nil, err
	}
	allow3xx, err := getBool("ALLOW_3XX_SUCCESS", false)
	if err != nil {
		return nil, err
	}

	sessionTTLDays, err := getInt("ANONYMOUS_SESSION_TTL_DAYS", 30)
	if err != nil {
		return nil, err
	}
	cookieSecure, err := getBool("COOKIE_SECURE", true)
	if err != nil {
		return nil, err
	}
	cookieSameSite := strings.ToLower(get("COOKIE_SAME_SITE", "lax"))
	switch cookieSameSite {
	case "lax", "strict", "none":
	default:
		return nil, fmt.Errorf("COOKIE_SAME_SITE must be lax, strict, or none")
	}
	if cookieSameSite == "none" && !cookieSecure {
		return nil, fmt.Errorf("COOKIE_SAME_SITE=none requires COOKIE_SECURE=true")
	}

	anonMaxActive, err := getInt("ANONYMOUS_MAX_ACTIVE_TESTS", 1)
	if err != nil {
		return nil, err
	}
	anonMaxHourly, err := getInt("ANONYMOUS_MAX_TESTS_PER_HOUR", 10)
	if err != nil {
		return nil, err
	}
	anonMaxBulkHourly, err := getInt("ANONYMOUS_MAX_BULK_TESTS_PER_HOUR", 3)
	if err != nil {
		return nil, err
	}
	anonMaxReq, err := getInt("ANONYMOUS_MAX_REQUESTS_PER_TEST", 1000)
	if err != nil {
		return nil, err
	}
	anonMaxConc, err := getInt("ANONYMOUS_MAX_CONCURRENCY", 10)
	if err != nil {
		return nil, err
	}
	anonMaxDurSecs, err := getInt("ANONYMOUS_MAX_TEST_DURATION_SECONDS", 60)
	if err != nil {
		return nil, err
	}
	anonMaxBulkItems, err := getInt("ANONYMOUS_MAX_BULK_ITEMS", 5)
	if err != nil {
		return nil, err
	}
	anonRatePerMin, err := getInt("ANONYMOUS_RATE_LIMIT_PER_MIN", 30)
	if err != nil {
		return nil, err
	}
	anonSessionCreateRatePerMin, err := getInt("ANONYMOUS_SESSION_CREATE_RATE_PER_MIN", 10)
	if err != nil {
		return nil, err
	}
	ipRatePerMin, err := getInt("IP_RATE_LIMIT_PER_MIN", 60)
	if err != nil {
		return nil, err
	}
	globalMaxActive, err := getInt("GLOBAL_MAX_ACTIVE_TESTS", 10)
	if err != nil {
		return nil, err
	}
	disableNewTests, err := getBool("DISABLE_NEW_TESTS", false)
	if err != nil {
		return nil, err
	}
	disableAIAnalysis, err := getBool("DISABLE_AI_ANALYSIS", false)
	if err != nil {
		return nil, err
	}
	gatewayReplicas, err := getInt("GATEWAY_REPLICAS", 1)
	if err != nil {
		return nil, err
	}
	rateLimitFailClosed, err := getBool("RATE_LIMIT_FAIL_CLOSED", false)
	if err != nil {
		return nil, err
	}
	trustedProxies := splitCSV(get("TRUSTED_PROXIES", "127.0.0.1/32,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"))
	appEnv := strings.ToLower(get("APP_ENV", "development"))
	internalSecret := get("INTERNAL_SERVICE_SECRET", "")

	if workerLimit <= 0 || maxReq <= 0 || maxConc <= 0 || defaultTimeout <= 0 || maxTimeout < defaultTimeout || maxBody <= 0 {
		return nil, fmt.Errorf("numeric limits (WORKER_CONCURRENCY_LIMIT, MAX_REQUESTS, MAX_CONCURRENCY, DEFAULT_TIMEOUT_MS, MAX_TIMEOUT_MS, MAX_BODY_BYTES) must be positive and MAX_TIMEOUT_MS >= DEFAULT_TIMEOUT_MS")
	}
	if sessionTTLDays <= 0 || anonMaxActive <= 0 || anonMaxHourly <= 0 || anonMaxBulkHourly <= 0 || anonMaxReq <= 0 || anonMaxConc <= 0 || anonMaxDurSecs <= 0 || anonMaxBulkItems <= 0 || anonRatePerMin <= 0 || anonSessionCreateRatePerMin <= 0 || ipRatePerMin <= 0 || globalMaxActive <= 0 || gatewayReplicas <= 0 {
		return nil, fmt.Errorf("anonymous session TTL, gateway replicas, and quota limits must be positive integers")
	}

	origins := splitCSV(get("FRONTEND_ORIGIN", "http://localhost:5173,http://localhost:3001,http://localhost:80"))

	cfg := &Config{
		AppEnv:                           appEnv,
		ServiceName:                      serviceName,
		ServerPort:                       get("SERVER_PORT", "8080"),
		MetricsPort:                      get("METRICS_PORT", defaultMetricsPort),
		DatabaseURL:                      dbURL,
		RedisURL:                         redisURL,
		KafkaBrokers:                     brokers,
		KafkaJobsTopic:                   get("KAFKA_JOBS_TOPIC", "loadtest-jobs"),
		KafkaMetricsTopic:                get("KAFKA_METRICS_TOPIC", "metrics"),
		KafkaJobsDLQTopic:                get("KAFKA_JOBS_DLQ_TOPIC", "loadtest-jobs-dlq"),
		KafkaMetricsDLQTopic:             get("KAFKA_METRICS_DLQ_TOPIC", "metrics-dlq"),
		FrontendOrigins:                  origins,
		AIAnalyzerURL:                    strings.TrimRight(get("AI_ANALYZER_URL", defaultAIURL), "/"),
		WorkerConcurrencyLimit:           workerLimit,
		MaxRequests:                      maxReq,
		MaxConcurrency:                   maxConc,
		DefaultTimeoutMs:                 defaultTimeout,
		MaxTimeoutMs:                     maxTimeout,
		MaxBodyBytes:                     maxBody,
		AllowPrivateTargets:              allowPrivate,
		Allow3xxSuccess:                  allow3xx,
		RunningInDocker:                  inDocker,
		LogLevel:                         strings.ToLower(get("LOG_LEVEL", "info")),
		AnonymousSessionTTLDays:          sessionTTLDays,
		CookieName:                       get("COOKIE_NAME", "anonymous_session"),
		CookieSecure:                     cookieSecure,
		CookieSameSite:                   cookieSameSite,
		AnonymousMaxActiveTests:          anonMaxActive,
		AnonymousMaxTestsPerHour:         anonMaxHourly,
		AnonymousMaxBulkTestsPerHour:     anonMaxBulkHourly,
		AnonymousMaxRequestsPerTest:      anonMaxReq,
		AnonymousMaxConcurrency:          anonMaxConc,
		AnonymousMaxTestDurationSecs:     anonMaxDurSecs,
		AnonymousMaxBulkItems:            anonMaxBulkItems,
		AnonymousRateLimitPerMin:         anonRatePerMin,
		AnonymousSessionCreateRatePerMin: anonSessionCreateRatePerMin,
		IPRateLimitPerMin:                ipRatePerMin,
		GlobalMaxActiveTests:             globalMaxActive,
		DisableNewTests:                  disableNewTests,
		DisableAIAnalysis:                disableAIAnalysis,
		GatewayReplicas:                  gatewayReplicas,
		RateLimitFailClosed:              rateLimitFailClosed,
		TrustedProxies:                   trustedProxies,
		InternalServiceSecret:            internalSecret,
	}
	if err := validateProductionSafety(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func validateProductionSafety(cfg *Config) error {
	if cfg.AppEnv != "production" {
		return nil
	}
	if parsedDB, err := url.Parse(cfg.DatabaseURL); err == nil && parsedDB.User != nil {
		pass, _ := parsedDB.User.Password()
		if parsedDB.User.Username() == "admin" && pass == "admin" {
			return fmt.Errorf("production safety error: default admin/admin DATABASE_URL credentials are not allowed when APP_ENV=production")
		}
		if strings.Contains(pass, "replace_with_") {
			return fmt.Errorf("production safety error: replace placeholder password in DATABASE_URL before starting in production")
		}
	}
	if cfg.AllowPrivateTargets {
		return fmt.Errorf("production safety error: ALLOW_PRIVATE_TARGETS must be false when APP_ENV=production")
	}
	if cfg.ServiceName == "api-gateway" {
		if !cfg.CookieSecure {
			return fmt.Errorf("production safety error: COOKIE_SECURE must be true when APP_ENV=production")
		}
		if cfg.InternalServiceSecret == "" || strings.Contains(cfg.InternalServiceSecret, "replace_with_") {
			return fmt.Errorf("production safety error: INTERNAL_SERVICE_SECRET must be set to a strong secret when APP_ENV=production")
		}
		for _, origin := range cfg.FrontendOrigins {
			if origin == "*" || !strings.HasPrefix(strings.ToLower(origin), "https://") {
				return fmt.Errorf("production safety error: FRONTEND_ORIGIN must use exact https:// origins in production (got %q)", origin)
			}
		}
	}
	return nil
}

func resolveDatabaseURL(lookup LookupFunc, inDocker bool) (string, error) {
	if raw, ok := lookup("DATABASE_URL"); ok && strings.TrimSpace(raw) != "" {
		return normalizeDockerDatabaseURL(strings.TrimSpace(raw), lookup, inDocker)
	}

	host, hasHost := lookup("DB_HOST")
	user, hasUser := lookup("DB_USER")
	pass, _ := lookup("DB_PASSWORD")
	name, hasName := lookup("DB_NAME")
	port, hasPort := lookup("DB_PORT")
	sslMode, hasSSL := lookup("DB_SSLMODE")

	if !hasHost && !hasUser && !hasName {
		return "", fmt.Errorf("missing database configuration: set DATABASE_URL or DB_HOST/DB_USER/DB_NAME")
	}

	if strings.TrimSpace(host) == "" {
		if inDocker {
			host = "postgres"
		} else {
			host = "localhost"
		}
	} else {
		host = strings.TrimSpace(host)
	}
	if !hasPort || strings.TrimSpace(port) == "" {
		port = "5432"
	} else {
		port = strings.TrimSpace(port)
	}
	if strings.TrimSpace(user) == "" || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("incomplete database configuration: DB_USER and DB_NAME must not be empty")
	}
	if !hasSSL || strings.TrimSpace(sslMode) == "" {
		sslMode = "disable"
	} else {
		sslMode = strings.TrimSpace(sslMode)
	}

	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(strings.TrimSpace(user), pass),
		Host:   fmt.Sprintf("%s:%s", host, port),
		Path:   "/" + strings.TrimSpace(name),
	}
	q := u.Query()
	q.Set("sslmode", sslMode)
	u.RawQuery = q.Encode()

	return normalizeDockerDatabaseURL(u.String(), lookup, inDocker)
}

// normalizeDockerDatabaseURL rewrites localhost/127.0.0.1 hosts only when running
// inside Docker and DOCKER_DB_HOST is configured (default "postgres"), while
// preserving external database hosts untouched.
func normalizeDockerDatabaseURL(raw string, lookup LookupFunc, inDocker bool) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		return "", fmt.Errorf("DATABASE_URL is not a valid connection URL")
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return "", fmt.Errorf("DATABASE_URL scheme must be postgres or postgresql")
	}
	if !inDocker {
		return raw, nil
	}

	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1" {
		dockerHost := "postgres"
		if override, ok := lookup("DOCKER_DB_HOST"); ok && strings.TrimSpace(override) != "" {
			dockerHost = strings.TrimSpace(override)
		}
		port := parsed.Port()
		if port != "" {
			parsed.Host = fmt.Sprintf("%s:%s", dockerHost, port)
		} else {
			parsed.Host = dockerHost
		}
		return parsed.String(), nil
	}
	return raw, nil
}

// RedactedDatabaseURL returns the database connection string with credentials masked.
func (c *Config) RedactedDatabaseURL() string {
	parsed, err := url.Parse(c.DatabaseURL)
	if err != nil {
		return "<invalid-database-url>"
	}
	if parsed.User != nil {
		username := parsed.User.Username()
		if _, hasPass := parsed.User.Password(); hasPass {
			parsed.User = url.UserPassword(username, "****")
		}
	}
	return parsed.String()
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
