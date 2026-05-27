DROP TABLE IF EXISTS ride_admin_actions;
ALTER TABLE admins DROP COLUMN IF EXISTS reset_token_expires_at;
ALTER TABLE admins DROP COLUMN IF EXISTS reset_token_hash;
