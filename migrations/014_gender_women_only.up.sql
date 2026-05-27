-- Gender for riders/drivers and women-only ride matching.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS gender TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS gender_verified BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS gender_verified_source TEXT NOT NULL DEFAULT '';

ALTER TABLE drivers
    ADD COLUMN IF NOT EXISTS gender TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS gender_verified BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS gender_verified_source TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS gender_verified_at TIMESTAMPTZ;

ALTER TABLE rides
    ADD COLUMN IF NOT EXISTS women_only BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_drivers_female_online
    ON drivers (is_online, is_verified)
    WHERE gender = 'female';
