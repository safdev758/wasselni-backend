-- Driver earnings ledger + payout workflow (manual bank transfer; Chargily is rider top-up only)

ALTER TABLE platform_settings
    ADD COLUMN IF NOT EXISTS min_payout_dzd INT NOT NULL DEFAULT 500;

ALTER TABLE payouts
    ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ADD COLUMN IF NOT EXISTS paid_by_admin_id UUID REFERENCES admins(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS payment_reference TEXT NOT NULL DEFAULT '';

-- Align status vocabulary: pending → awaiting admin; paid → money sent
UPDATE payouts SET status = 'paid' WHERE status = 'processed';

CREATE TABLE IF NOT EXISTS driver_earnings_ledger (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    driver_id   UUID NOT NULL REFERENCES drivers(id) ON DELETE CASCADE,
    ride_id     UUID REFERENCES rides(id) ON DELETE SET NULL,
    payout_id   UUID REFERENCES payouts(id) ON DELETE SET NULL,
    amount_dzd  INT NOT NULL,
    type        TEXT NOT NULL CHECK (type IN ('ride_earning', 'withdrawal_hold', 'withdrawal_release', 'adjustment')),
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_driver_ledger_driver ON driver_earnings_ledger(driver_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_payouts_status_created ON payouts(status, created_at DESC);
