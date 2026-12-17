-- 002_reliability_upgrades.sql
-- Adds atomic worker job claiming metadata and concurrent transactional outbox lease columns.

ALTER TABLE load_tests ADD COLUMN IF NOT EXISTS claimed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE load_tests ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ;

ALTER TABLE kafka_outbox ADD COLUMN IF NOT EXISTS claimed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE kafka_outbox ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ;
ALTER TABLE kafka_outbox ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;
ALTER TABLE kafka_outbox ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Replace initial status CHECK constraint so 'processing' lease state is permitted.
DO $$
DECLARE
    constraint_name TEXT;
BEGIN
    SELECT c.conname INTO constraint_name
    FROM pg_constraint c
    JOIN pg_class t ON c.conrelid = t.oid
    WHERE t.relname = 'kafka_outbox'
      AND c.contype = 'c'
      AND pg_get_constraintdef(c.oid) LIKE '%status%';

    IF constraint_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE kafka_outbox DROP CONSTRAINT %I', constraint_name);
    END IF;
END $$;

ALTER TABLE kafka_outbox
    ADD CONSTRAINT kafka_outbox_status_check
    CHECK (status IN ('pending', 'processing', 'published', 'failed'));

CREATE INDEX IF NOT EXISTS idx_kafka_outbox_claimable
    ON kafka_outbox (next_attempt_at, created_at)
    WHERE status IN ('pending', 'processing');

CREATE INDEX IF NOT EXISTS idx_load_tests_running_claimed
    ON load_tests (status, claimed_at)
    WHERE status = 'running';
