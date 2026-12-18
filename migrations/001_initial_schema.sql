-- 001_initial_schema.sql
-- Idempotent PostgreSQL schema migration for AI-Powered Distributed API Load Testing Platform.
-- All latency values are stored in milliseconds (ms).
-- error_rate is stored as a percentage in [0, 100].

CREATE TABLE IF NOT EXISTS load_tests (
    id UUID PRIMARY KEY,
    test_name TEXT NOT NULL DEFAULT '',
    url TEXT NOT NULL,
    method TEXT NOT NULL DEFAULT 'GET',
    headers JSONB NOT NULL DEFAULT '{}'::jsonb,
    body TEXT NOT NULL DEFAULT '',
    timeout_ms INTEGER NOT NULL DEFAULT 10000 CHECK (timeout_ms > 0),
    total_requests INTEGER NOT NULL CHECK (total_requests > 0),
    concurrency INTEGER NOT NULL CHECK (concurrency > 0),
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'failed', 'cancelled')),
    successful_requests INTEGER NOT NULL DEFAULT 0 CHECK (successful_requests >= 0),
    failed_requests INTEGER NOT NULL DEFAULT 0 CHECK (failed_requests >= 0),
    error_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS test_results (
    id BIGSERIAL PRIMARY KEY,
    test_id UUID REFERENCES load_tests(id) ON DELETE CASCADE,
    url TEXT NOT NULL DEFAULT '',
    total_requests INTEGER NOT NULL DEFAULT 0,
    successful_requests INTEGER NOT NULL DEFAULT 0,
    failed_requests INTEGER NOT NULL DEFAULT 0,
    average_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    p50_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    p90_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    p95_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    p99_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_latency DOUBLE PRECISION NOT NULL DEFAULT 0,
    rps DOUBLE PRECISION NOT NULL DEFAULT 0,
    error_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
    duration_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    status_code_distribution JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_distribution JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Upgrade legacy test_results tables safely without dropping existing data.
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS test_id UUID REFERENCES load_tests(id) ON DELETE CASCADE;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS successful_requests INTEGER NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS failed_requests INTEGER NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS average_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS p50_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS p90_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS p95_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS p99_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS min_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS max_latency DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS error_rate DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS duration_ms DOUBLE PRECISION NOT NULL DEFAULT 0;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS status_code_distribution JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS error_distribution JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT NOW();
ALTER TABLE test_results ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Backfill average_latency from legacy avg_latency column if present.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'test_results'
          AND column_name = 'avg_latency'
    ) THEN
        EXECUTE 'UPDATE test_results SET average_latency = COALESCE(avg_latency, 0) WHERE average_latency = 0 AND avg_latency IS NOT NULL';
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS test_analyses (
    id BIGSERIAL PRIMARY KEY,
    test_id UUID NOT NULL UNIQUE REFERENCES load_tests(id) ON DELETE CASCADE,
    model TEXT NOT NULL,
    performance_rating TEXT NOT NULL,
    summary TEXT NOT NULL,
    analysis JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS kafka_outbox (
    id BIGSERIAL PRIMARY KEY,
    test_id UUID NOT NULL REFERENCES load_tests(id) ON DELETE CASCADE,
    topic TEXT NOT NULL,
    payload JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'published', 'failed')),
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ
);

-- Indexes for query performance and idempotency
CREATE UNIQUE INDEX IF NOT EXISTS idx_test_results_test_id ON test_results(test_id) WHERE test_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_test_results_created_at ON test_results(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_test_results_url ON test_results(url);

CREATE INDEX IF NOT EXISTS idx_load_tests_created_at ON load_tests(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_load_tests_status ON load_tests(status);
CREATE INDEX IF NOT EXISTS idx_load_tests_url ON load_tests(url);

CREATE INDEX IF NOT EXISTS idx_kafka_outbox_pending ON kafka_outbox(status, created_at) WHERE status = 'pending';
