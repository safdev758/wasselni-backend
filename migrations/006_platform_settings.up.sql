-- Single-row platform configuration table (id=1 always)
CREATE TABLE IF NOT EXISTS platform_settings (
    id             INTEGER     NOT NULL PRIMARY KEY DEFAULT 1,
    commission_pct NUMERIC(5,2) NOT NULL DEFAULT 25.0,
    base_fare      NUMERIC(8,2) NOT NULL DEFAULT 5.0,
    surge_enabled  BOOLEAN     NOT NULL DEFAULT FALSE,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT single_row CHECK (id = 1)
);

INSERT INTO platform_settings (id) VALUES (1) ON CONFLICT DO NOTHING;
