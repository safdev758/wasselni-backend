-- 008: Chargily-backed wallet
CREATE TABLE IF NOT EXISTS wallet_transactions (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    amount_dzd  NUMERIC(12,2) NOT NULL CHECK (amount_dzd > 0),
    type        TEXT        NOT NULL CHECK (type IN ('credit','debit')),
    description TEXT        NOT NULL DEFAULT '',
    reference   TEXT,                        -- Chargily checkout id for credits
    status      TEXT        NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending','completed','failed')),
    metadata    JSONB,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_wallet_txn_user
    ON wallet_transactions(user_id, created_at DESC);
