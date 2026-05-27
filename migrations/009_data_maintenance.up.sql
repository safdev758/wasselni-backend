-- ── DM-2 · Composite index on safety_incidents for admin list query ──────────
-- Replaces two separate single-column indexes with one covering composite that
-- satisfies:  WHERE status = $1 ORDER BY created_at DESC
-- and the more common:  WHERE status IN (...) ORDER BY created_at DESC
CREATE INDEX IF NOT EXISTS idx_safety_incidents_status_created
    ON safety_incidents(status, created_at DESC);

-- ── DM-2b · Route anomalies admin list pattern ────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_route_anomalies_status_created
    ON route_anomalies(resolved, created_at DESC);

-- ── DM-3 · GPS tracks — automatic archival function ───────────────────────────
-- Creates a helper function that deletes ride_gps_tracks older than N days.
-- Call via pg_cron (hourly) or a backend cron route:
--   SELECT archive_old_gps_tracks(30);
CREATE OR REPLACE FUNCTION archive_old_gps_tracks(retention_days INT DEFAULT 30)
RETURNS BIGINT AS $$
DECLARE
  deleted_count BIGINT;
BEGIN
  DELETE FROM ride_gps_tracks
  WHERE recorded_at < NOW() - (retention_days || ' days')::INTERVAL;
  GET DIAGNOSTICS deleted_count = ROW_COUNT;
  RETURN deleted_count;
END;
$$ LANGUAGE plpgsql;

-- ── DM-4 · Soft-delete columns on users and drivers ───────────────────────────
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

ALTER TABLE drivers
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- Partial indexes so that active-only queries stay fast
CREATE INDEX IF NOT EXISTS idx_users_active   ON users(id)   WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_drivers_active ON drivers(id) WHERE deleted_at IS NULL;
