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

	router := buildRouter(srv)

	corsHandler := cors.New(cors.Options{
		AllowedOrigins:   cfg.FrontendOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Authorization", "X-Requested-With"},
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

func buildRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(srv.MetricsMiddleware())

	router.GET("/live", srv.Live)
	router.GET("/healthz", srv.Live)
	router.GET("/health", srv.Health)
	router.GET("/ready", srv.Ready)
	router.GET("/metrics", gin.WrapH(promhttp.Handler()))

	// Backward-compatible legacy routes
	router.POST("/test", srv.CreateTest)
	router.GET("/results", srv.GetLegacyResults)

	v1 := router.Group("/api/v1")
	{
		v1.POST("/tests", srv.CreateTest)
		v1.GET("/tests", srv.ListTests)
		v1.GET("/tests/:id", srv.GetTest)
		v1.GET("/tests/:id/status", srv.GetTestStatus)
		v1.GET("/tests/:id/results", srv.GetTestResults)
		v1.POST("/tests/:id/cancel", srv.CancelTest)

		v1.GET("/summary", srv.GetSummary)
		v1.GET("/config", srv.GetConfig)
		v1.POST("/request", srv.ExecuteWorkspaceRequest)

		v1.POST("/analyze/:test_id", srv.ProxyAnalyze)
		v1.GET("/analyze/:test_id", srv.ProxyAnalyze)
	}

	return router
}
