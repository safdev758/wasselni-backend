DROP TABLE IF EXISTS driver_earnings_ledger;
ALTER TABLE payouts DROP COLUMN IF EXISTS payment_reference;
ALTER TABLE payouts DROP COLUMN IF EXISTS paid_by_admin_id;
ALTER TABLE payouts DROP COLUMN IF EXISTS created_at;
ALTER TABLE platform_settings DROP COLUMN IF EXISTS min_payout_dzd;
