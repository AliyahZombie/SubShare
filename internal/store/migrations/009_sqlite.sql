CREATE TABLE client_bootstrap_tokens (
 token_hash TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users(id),
 expires_at INTEGER NOT NULL,
 created_at INTEGER NOT NULL,
 consumed_at INTEGER
) STRICT;
CREATE INDEX client_bootstrap_user ON client_bootstrap_tokens(user_id,expires_at);
