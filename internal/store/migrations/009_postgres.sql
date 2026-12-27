CREATE TABLE client_bootstrap_tokens (
 token_hash TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users(id),
 expires_at BIGINT NOT NULL,
 created_at BIGINT NOT NULL,
 consumed_at BIGINT
);
CREATE INDEX client_bootstrap_user ON client_bootstrap_tokens(user_id,expires_at);
