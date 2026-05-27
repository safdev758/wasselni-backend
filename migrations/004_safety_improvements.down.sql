DROP INDEX IF EXISTS idx_route_anomalies_ride_created;
DROP INDEX IF EXISTS idx_safety_incidents_status_created;
ALTER TABLE safety_incidents DROP COLUMN IF EXISTS source;
