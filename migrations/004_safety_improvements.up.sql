-- B-10: Add source enum to distinguish ML vs human reports.
ALTER TABLE safety_incidents
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'human'
    CHECK (source IN ('human', 'ml_audio', 'ml_route'));

-- DM-1: Ensure route_anomalies driver_id FK cascades (rides already CASCADE).
-- Note: ride_gps_tracks and safety_incidents already have ON DELETE CASCADE from migration 003.
-- route_anomalies driver_id is optional so no cascade needed; ride_id already cascades.

-- DM-2: Composite index for admin incident list (status filter + created_at sort).
CREATE INDEX IF NOT EXISTS idx_safety_incidents_status_created
    ON safety_incidents (status, created_at DESC);

-- DM-2: Composite index for anomaly list.
CREATE INDEX IF NOT EXISTS idx_route_anomalies_ride_created
    ON route_anomalies (ride_id, created_at DESC);
