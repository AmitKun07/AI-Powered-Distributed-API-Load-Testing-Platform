package observability

import (
	"database/sql"

	"github.com/prometheus/client_golang/prometheus"

	"shared/cache"
)

// RegisterDBAndRedisMetrics registers low-cardinality PostgreSQL connection pool
// gauges and Redis cache hit/miss/error counters under the service prefix.
func RegisterDBAndRedisMetrics(
	reg prometheus.Registerer,
	prefix string,
	sqlDB *sql.DB,
	rdb *cache.Client,
) {
	if sqlDB != nil {
		reg.MustRegister(
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: prefix + "_db_pool_open_connections",
				Help: "Number of established PostgreSQL connections in the pool",
			}, func() float64 { return float64(sqlDB.Stats().OpenConnections) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: prefix + "_db_pool_in_use_connections",
				Help: "Number of PostgreSQL connections currently in use",
			}, func() float64 { return float64(sqlDB.Stats().InUse) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: prefix + "_db_pool_idle_connections",
				Help: "Number of idle PostgreSQL connections in the pool",
			}, func() float64 { return float64(sqlDB.Stats().Idle) }),
		)
	}

	if rdb != nil {
		hits := prometheus.NewCounter(prometheus.CounterOpts{
			Name: prefix + "_redis_cache_hits_total",
			Help: "Total Redis cache hits",
		})
		misses := prometheus.NewCounter(prometheus.CounterOpts{
			Name: prefix + "_redis_cache_misses_total",
			Help: "Total Redis cache misses",
		})
		errs := prometheus.NewCounter(prometheus.CounterOpts{
			Name: prefix + "_redis_errors_total",
			Help: "Total Redis command errors",
		})
		reg.MustRegister(hits, misses, errs)
		rdb.SetHooks(
			func() { hits.Inc() },
			func() { misses.Inc() },
			func() { errs.Inc() },
		)
	}
}
