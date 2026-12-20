CREATE TABLE IF NOT EXISTS platform20_retry (
    delivery_key VARCHAR(64) PRIMARY KEY,
    target_hash VARCHAR(64) NOT NULL,
    channel_id BIGINT NOT NULL,
    notify_rule_id BIGINT NOT NULL,
    sub_id BIGINT NOT NULL,
    payload TEXT NOT NULL,
    attempts BIGINT NOT NULL,
    next_attempt BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_platform20_due ON platform20_retry (next_attempt);
