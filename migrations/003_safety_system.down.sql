-- Reverses 003_safety_system.up.sql
ALTER TABLE rides DROP COLUMN IF EXISTS route_polyline;
ALTER TABLE rides DROP COLUMN IF EXISTS checkpoints;
DROP TABLE IF EXISTS safety_incidents;
DROP TABLE IF EXISTS route_anomalies;
DROP TABLE IF EXISTS ride_gps_tracks;
