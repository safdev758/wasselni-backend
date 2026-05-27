DROP INDEX IF EXISTS idx_safety_incidents_status_created;
DROP INDEX IF EXISTS idx_route_anomalies_status_created;
DROP FUNCTION IF EXISTS archive_old_gps_tracks(INT);
DROP INDEX IF EXISTS idx_users_active;
DROP INDEX IF EXISTS idx_drivers_active;
ALTER TABLE users   DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE drivers DROP COLUMN IF EXISTS deleted_at;
