-- 003_anonymous_sessions_ownership.sql
-- Adds anonymous session authentication, bulk test batches, and session ownership scoping.
-- Preserves all existing legacy load_tests rows with session_id = NULL so they remain inaccessible
-- to anonymous clients by default without destroying existing data.

CREATE TABLE IF NOT EXISTS anonymous_sessions (
    id UUID PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    last_seen_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_anonymous_sessions_expires_at
    ON anonymous_sessions (expires_at);

CREATE TABLE IF NOT EXISTS bulk_tests (
    id UUID PRIMARY KEY,
    session_id UUID NOT NULL REFERENCES anonymous_sessions(id) ON DELETE RESTRICT,
    name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'partial', 'failed', 'cancelled')),
    total_items INTEGER NOT NULL CHECK (total_items > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (id, session_id)
);

CREATE INDEX IF NOT EXISTS idx_bulk_tests_session_created
    ON bulk_tests (session_id, created_at DESC);

ALTER TABLE load_tests
    ADD COLUMN IF NOT EXISTS session_id UUID REFERENCES anonymous_sessions(id) ON DELETE RESTRICT;

ALTER TABLE load_tests
    ADD COLUMN IF NOT EXISTS bulk_test_id UUID;

-- Enforce that any child load_test referencing a bulk_test MUST belong to the exact same session_id.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_load_tests_bulk_owner'
    ) THEN
        ALTER TABLE load_tests
            ADD CONSTRAINT fk_load_tests_bulk_owner
            FOREIGN KEY (bulk_test_id, session_id)
            REFERENCES bulk_tests(id, session_id)
            ON DELETE CASCADE;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_load_tests_session_created
    ON load_tests (session_id, created_at DESC)
    WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_load_tests_session_status
    ON load_tests (session_id, status)
    WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_load_tests_session_created_hour
    ON load_tests (session_id, created_at)
    WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_load_tests_bulk_test_id
    ON load_tests (bulk_test_id)
    WHERE bulk_test_id IS NOT NULL;
