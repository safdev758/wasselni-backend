-- Admins (use email + password instead of OTP)
CREATE TABLE IF NOT EXISTS admins (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    email TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'admin', -- admin | super_admin
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Driver payouts / cashout requests
CREATE TABLE IF NOT EXISTS payouts (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    driver_id UUID NOT NULL REFERENCES drivers(id) ON DELETE CASCADE,
    amount INT NOT NULL,
    method TEXT NOT NULL DEFAULT 'bank', -- bank | cash | wallet
    status TEXT NOT NULL DEFAULT 'pending', -- pending | processed | failed
    reference TEXT NOT NULL DEFAULT '',
    notes TEXT NOT NULL DEFAULT '',
    requested_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_payouts_driver_id ON payouts(driver_id);
CREATE INDEX IF NOT EXISTS idx_payouts_status ON payouts(status);

-- Cached ORS routes (encoded polyline + bbox) per ride
CREATE TABLE IF NOT EXISTS ride_routes (
    ride_id UUID PRIMARY KEY REFERENCES rides(id) ON DELETE CASCADE,
    distance_km NUMERIC(10,2) NOT NULL DEFAULT 0,
    duration_minutes INT NOT NULL DEFAULT 0,
    polyline TEXT NOT NULL DEFAULT '',
    bbox JSONB NOT NULL DEFAULT '[]'::jsonb,
    provider TEXT NOT NULL DEFAULT 'ors',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Add wilaya + payment status fields to rides (idempotent)
ALTER TABLE rides ADD COLUMN IF NOT EXISTS wilaya_code INT NOT NULL DEFAULT 16;       -- default Algiers (16)
ALTER TABLE rides ADD COLUMN IF NOT EXISTS payment_status TEXT NOT NULL DEFAULT 'unpaid'; -- unpaid | paid | refunded
ALTER TABLE rides ADD COLUMN IF NOT EXISTS surge_multiplier NUMERIC(4,2) NOT NULL DEFAULT 1.0;
ALTER TABLE rides ADD COLUMN IF NOT EXISTS traffic_factor NUMERIC(4,2) NOT NULL DEFAULT 1.0;

-- Add bank/payment info to drivers for payouts
ALTER TABLE drivers ADD COLUMN IF NOT EXISTS wilaya_code INT NOT NULL DEFAULT 16;
ALTER TABLE drivers ADD COLUMN IF NOT EXISTS bank_rib TEXT NOT NULL DEFAULT '';
ALTER TABLE drivers ADD COLUMN IF NOT EXISTS wallet_balance INT NOT NULL DEFAULT 0;

ALTER TABLE users ADD COLUMN IF NOT EXISTS wilaya_code INT NOT NULL DEFAULT 16;

CREATE INDEX IF NOT EXISTS idx_rides_wilaya_code ON rides(wilaya_code);
CREATE INDEX IF NOT EXISTS idx_drivers_wilaya_code ON drivers(wilaya_code);
