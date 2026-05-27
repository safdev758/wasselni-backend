-- Admin password reset tokens (hashed)
ALTER TABLE admins
    ADD COLUMN IF NOT EXISTS reset_token_hash TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS reset_token_expires_at TIMESTAMPTZ;

-- Audit ride fare adjustments / refunds
CREATE TABLE IF NOT EXISTS ride_admin_actions (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ride_id UUID NOT NULL REFERENCES rides(id) ON DELETE CASCADE,
    admin_id UUID NOT NULL REFERENCES admins(id),
    action_type TEXT NOT NULL CHECK (action_type IN ('fare_adjust', 'refund')),
    amount_dzd INT NOT NULL DEFAULT 0,
    notes TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_ride_admin_actions_ride ON ride_admin_actions(ride_id);
