-- GPS tracks: real-time position stream stored per ride
CREATE TABLE IF NOT EXISTS ride_gps_tracks (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ride_id      UUID NOT NULL REFERENCES rides(id) ON DELETE CASCADE,
    sender_type  TEXT NOT NULL DEFAULT 'driver',  -- 'driver' | 'rider'
    sender_id    UUID NOT NULL,
    lat          DOUBLE PRECISION NOT NULL,
    lng          DOUBLE PRECISION NOT NULL,
    speed_kmh    NUMERIC(6,2) NOT NULL DEFAULT 0,
    heading      NUMERIC(6,2) NOT NULL DEFAULT 0,
    recorded_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_gps_tracks_ride_recorded ON ride_gps_tracks(ride_id, recorded_at DESC);

-- Route anomaly events (deviation, ETA drift, traffic jam)
CREATE TABLE IF NOT EXISTS route_anomalies (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ride_id          UUID NOT NULL REFERENCES rides(id) ON DELETE CASCADE,
    driver_id        UUID REFERENCES drivers(id),
    anomaly_type     TEXT NOT NULL,                     -- 'deviation' | 'eta_drift' | 'traffic_jam' | 'route_change'
    severity         TEXT NOT NULL DEFAULT 'medium',    -- 'low' | 'medium' | 'high'
    detail           TEXT NOT NULL DEFAULT '',
    deviation_meters NUMERIC(10,2),
    eta_drift_pct    NUMERIC(6,2),
    lat              DOUBLE PRECISION,
    lng              DOUBLE PRECISION,
    resolved         BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_route_anomalies_ride     ON route_anomalies(ride_id);
CREATE INDEX IF NOT EXISTS idx_route_anomalies_open     ON route_anomalies(resolved) WHERE NOT resolved;
CREATE INDEX IF NOT EXISTS idx_route_anomalies_created  ON route_anomalies(created_at DESC);

-- Safety incidents: report-button, audio classifier, harassment escalation
CREATE TABLE IF NOT EXISTS safety_incidents (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ride_id           UUID NOT NULL REFERENCES rides(id) ON DELETE CASCADE,
    reporter_type     TEXT NOT NULL,    -- 'rider' | 'driver' | 'audio_classifier'
    reporter_id       UUID NOT NULL,
    incident_type     TEXT NOT NULL,    -- 'SAFETY_ALERT' | 'HARASSMENT' | 'REPORT_BUTTON'
    severity          TEXT NOT NULL DEFAULT 'high',
    confidence        NUMERIC(4,3) NOT NULL DEFAULT 0,  -- 0.000 .. 1.000
    audio_snippet_url TEXT NOT NULL DEFAULT '',
    gps_trace         JSONB NOT NULL DEFAULT '[]',
    reason_code       TEXT NOT NULL DEFAULT '',         -- e.g. 'verbal_abuse' | 'physical_threat' | 'unsafe_driving'
    notes             TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'open',     -- 'open' | 'escalated' | 'resolved' | 'dismissed'
    admin_notes       TEXT NOT NULL DEFAULT '',
    resolved_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_safety_incidents_ride    ON safety_incidents(ride_id);
CREATE INDEX IF NOT EXISTS idx_safety_incidents_status  ON safety_incidents(status);
CREATE INDEX IF NOT EXISTS idx_safety_incidents_created ON safety_incidents(created_at DESC);
