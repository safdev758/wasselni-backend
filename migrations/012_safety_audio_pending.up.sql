-- ML-retained audio awaiting rider confirmation (no incident until confirmed).
CREATE TABLE IF NOT EXISTS safety_audio_pending (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ride_id           UUID NOT NULL REFERENCES rides(id) ON DELETE CASCADE,
    rider_id          UUID NOT NULL,
    reason_code       TEXT NOT NULL,
    ml_label          TEXT NOT NULL,
    confidence        NUMERIC(4,3) NOT NULL DEFAULT 0,
    audio_snippet_url TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at        TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '24 hours')
);
CREATE INDEX IF NOT EXISTS idx_safety_audio_pending_ride ON safety_audio_pending(ride_id);
CREATE INDEX IF NOT EXISTS idx_safety_audio_pending_rider ON safety_audio_pending(rider_id);

ALTER TABLE safety_incidents DROP CONSTRAINT IF EXISTS safety_incidents_source_check;
ALTER TABLE safety_incidents ADD CONSTRAINT safety_incidents_source_check
    CHECK (source IN ('human', 'ml_audio', 'ml_route', 'rider_confirmed_ml'));
