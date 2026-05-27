ALTER TABLE rides DROP COLUMN IF EXISTS women_only;

ALTER TABLE drivers
    DROP COLUMN IF EXISTS gender_verified_at,
    DROP COLUMN IF EXISTS gender_verified_source,
    DROP COLUMN IF EXISTS gender_verified,
    DROP COLUMN IF EXISTS gender;

ALTER TABLE users
    DROP COLUMN IF EXISTS gender_verified_source,
    DROP COLUMN IF EXISTS gender_verified,
    DROP COLUMN IF EXISTS gender;

DROP INDEX IF EXISTS idx_drivers_female_online;
