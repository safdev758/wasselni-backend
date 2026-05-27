-- Push tokens for Expo / FCM / APNs
CREATE TABLE IF NOT EXISTS push_tokens (
    user_id    TEXT        NOT NULL,
    token      TEXT        NOT NULL,
    platform   TEXT        NOT NULL DEFAULT 'unknown',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, token)
);

-- Per-user notification preference flags
CREATE TABLE IF NOT EXISTS notification_preferences (
    user_id TEXT    NOT NULL PRIMARY KEY,
    rides   BOOLEAN NOT NULL DEFAULT TRUE,
    promos  BOOLEAN NOT NULL DEFAULT TRUE,
    safety  BOOLEAN NOT NULL DEFAULT TRUE
);
