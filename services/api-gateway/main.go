package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/cors"
	"github.com/segmentio/kafka-go"

	"shared/cache"
	"shared/config"
	"shared/db"
	"shared/logging"
	"shared/observability"
	"shared/validate"
)

func main() {
	cfg, err := config.Load("api-gateway")
	if err != nil {
		log := logging.New("api-gateway", "error")
		log.Error("configuration error", "error", err.Error())
		os.Exit(1)
	}

	log := logging.New("api-gateway", cfg.LogLevel)
	log.Info("starting api-gateway",
		"port", cfg.ServerPort,
		"database", cfg.RedactedDatabaseURL(),
		"kafka_brokers", cfg.KafkaBrokers,
		"allow_private_targets", cfg.AllowPrivateTargets,
		"cookie_secure", cfg.CookieSecure,
		"cookie_same_site", cfg.CookieSameSite,
	)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pgDB, err := db.Connect(rootCtx, cfg.DatabaseURL, db.DefaultConnectOptions(), log)
	if err != nil {
		log.Error("failed to connect to postgres", "error", err.Error())
		os.Exit(1)
	}
	defer pgDB.Close()

	if err := db.RunMigrations(rootCtx, pgDB, log); err != nil {
		log.Error("failed to run database migrations", "error", err.Error())
		os.Exit(1)
	}

	redisClient, err := cache.NewClient(rootCtx, cfg.RedisURL, log)
	if err != nil {
		log.Warn("redis disabled due to configuration error", "error", err.Error())
	} else {
		defer redisClient.Close()
	}

	kafkaWriter := &kafka.Writer{
		Addr:         kafka.TCP(cfg.KafkaBrokers...),
		Topic:        cfg.KafkaJobsTopic,
		Balancer:     &kafka.LeastBytes{},
		RequiredAcks: kafka.RequireAll,
		BatchTimeout: 10 * time.Millisecond,
		WriteTimeout: 5 * time.Second,
		ReadTimeout:  5 * time.Second,
	}
	defer kafkaWriter.Close()

	store := NewStore(pgDB)
	outbox := NewOutboxRelay(pgDB, kafkaWriter, redisClient, log)
	go outbox.Run(rootCtx)

	gwMetrics := NewGatewayMetrics(prometheus.DefaultRegisterer)
	observability.RegisterDBAndRedisMetrics(prometheus.DefaultRegisterer, "gateway", pgDB, redisClient)

	srv := &Server{
		cfg:         cfg,
		store:       store,
		cache:       redisClient,
		kafkaWriter: kafkaWriter,
		rateLimiter: NewSessionRateLimiter(redisClient, time.Minute),
		httpClient: validate.NewSafeHTTPClient(validate.SafeClientOptions{
			AllowPrivateTargets: cfg.AllowPrivateTargets,
			MaxRedirects:        5,
			RequestTimeout:      time.Duration(cfg.MaxTimeoutMs) * time.Millisecond,
		}),
		aiClient: &http.Client{
			Timeout: 35 * time.Second,
		},
		log:     log,
		metrics: gwMetrics,
	}

	go srv.RunSessionCleanup(rootCtx)

	router := buildRouter(srv)

	corsHandler := cors.New(cors.Options{
		AllowedOrigins:   filterNonWildcardOrigins(cfg.FrontendOrigins),
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "X-Requested-With"},
		AllowCredentials: true,
	})

	httpServer := &http.Server{
		Addr:              ":" + cfg.ServerPort,
		Handler:           corsHandler.Handler(router),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("api-gateway listening", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("http server failed", "error", err.Error())
			stop()
		}
	}()

	<-rootCtx.Done()
	log.Info("shutting down api-gateway")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "error", err.Error())
	}
}

func filterNonWildcardOrigins(origins []string) []string {
	out := make([]string, 0, len(origins))
	for _, o := range origins {
		if o != "" && o != "*" {
			out = append(out, o)
		}
	}
	if len(out) == 0 {
		return []string{"http://localhost:5173"}
	}
	return out
}

func buildRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(srv.MetricsMiddleware())

	// Trust X-Forwarded-For exclusively from configured reverse proxies (e.g., Caddy Docker subnet).
	var trusted []string
	if srv.cfg != nil {
		for _, p := range srv.cfg.TrustedProxies {
			if p != "" && p != "none" {
				trusted = append(trusted, p)
			}
		}
	}
	_ = router.SetTrustedProxies(trusted)

	router.GET("/live", srv.Live)
	router.GET("/healthz", srv.Live)
	router.GET("/health", srv.Health)
	router.GET("/ready", srv.Ready)
	router.GET("/metrics", gin.WrapH(promhttp.Handler()))

	// Backward-compatible legacy routes also enforce anonymous session ownership and CSRF origin rules.
	router.POST("/test", srv.RequireAnonymousSession(), srv.RequireCSRFOrigin(), srv.IPRateLimitMiddleware("create_test_ip", srv.ipRateLimitPerMin), srv.RateLimitMiddleware("create_test", srv.rateLimitPerMin), srv.CreateTest)
	router.GET("/results", srv.RequireAnonymousSession(), srv.GetLegacyResults)

	v1 := router.Group("/api/v1")
	{
		v1.GET("/config", srv.GetConfig)

		// Anonymous session lifecycle (IP rate-limited on creation to prevent session-minting bypass)
		v1.POST("/session/anonymous", srv.RequireCSRFOrigin(), srv.IPRateLimitMiddleware("session_create", srv.sessionCreateRateLimitPerMin), srv.CreateAnonymousSession)
		v1.GET("/session", srv.GetSession)
		v1.DELETE("/session", srv.RequireCSRFOrigin(), srv.DeleteSession)

		// Ownership-scoped & CSRF-protected endpoints
		authed := v1.Group("")
		authed.Use(srv.RequireAnonymousSession(), srv.RequireCSRFOrigin())
		{
			authed.POST("/tests", srv.IPRateLimitMiddleware("create_test_ip", srv.ipRateLimitPerMin), srv.RateLimitMiddleware("create_test", srv.rateLimitPerMin), srv.CreateTest)
			authed.GET("/tests", srv.ListTests)
			authed.GET("/tests/:id", srv.GetTest)
			authed.GET("/tests/:id/status", srv.GetTestStatus)
			authed.GET("/tests/:id/results", srv.GetTestResults)
			authed.GET("/tests/:id/metrics", srv.GetTestResults)
			authed.POST("/tests/:id/cancel", srv.CancelTest)
			authed.DELETE("/tests/:id", srv.DeleteTest)

			authed.POST("/bulk-tests", srv.IPRateLimitMiddleware("create_bulk_ip", srv.ipRateLimitPerMin), srv.RateLimitMiddleware("create_bulk", srv.rateLimitPerMin), srv.CreateBulkTest)
			authed.GET("/bulk-tests", srv.ListBulkTestsHandler)
			authed.GET("/bulk-tests/:id", srv.GetBulkTestHandler)
			authed.POST("/bulk-tests/:id/cancel", srv.CancelBulkTestHandler)
			authed.DELETE("/bulk-tests/:id", srv.DeleteBulkTestHandler)

			authed.GET("/summary", srv.GetSummary)
			authed.POST("/request", srv.RateLimitMiddleware("workspace_req", srv.rateLimitPerMin), srv.ExecuteWorkspaceRequest)

			authed.POST("/analyze/:test_id", srv.IPRateLimitMiddleware("ai_analyze_ip", srv.ipRateLimitPerMin), srv.RateLimitMiddleware("ai_analyze", srv.rateLimitPerMin), srv.ProxyAnalyze)
			authed.GET("/analyze/:test_id", srv.ProxyAnalyze)
		}
	}

	return router
}
