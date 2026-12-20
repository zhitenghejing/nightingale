-- Invalidate existing login sessions on disable and reactivation.
ALTER TABLE users ADD COLUMN session_epoch bigint NOT NULL DEFAULT 0;
