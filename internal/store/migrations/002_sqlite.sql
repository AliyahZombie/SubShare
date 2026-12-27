CREATE TABLE upstream_credentials (
 id TEXT PRIMARY KEY, provider TEXT NOT NULL CHECK(provider='agy'),
 billing_group_id TEXT NOT NULL REFERENCES billing_groups(id), status TEXT NOT NULL CHECK(status IN('active','disabled','reauth','revoked')),
 version INTEGER NOT NULL CHECK(version>0), alias_email TEXT NOT NULL, alias_name TEXT NOT NULL, subject TEXT NOT NULL UNIQUE,
 egress_mode TEXT NOT NULL CHECK(egress_mode IN('direct','http','https','socks5')),
 models TEXT NOT NULL, max_concurrency INTEGER NOT NULL CHECK(max_concurrency BETWEEN 1 AND 1000),
 priority INTEGER NOT NULL, backoff_until INTEGER NOT NULL, quota_state TEXT NOT NULL CHECK(quota_state IN('unknown','available','exhausted')),
 key_id TEXT NOT NULL, secret_cipher TEXT NOT NULL, created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE run_sessions (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), session_id TEXT NOT NULL REFERENCES sessions(id),
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), credential_version INTEGER NOT NULL,
 model TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, revoked_at INTEGER
) STRICT;
CREATE TABLE credential_leases (
 id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES run_sessions(id), credential_id TEXT NOT NULL REFERENCES upstream_credentials(id),
 owner TEXT NOT NULL, expires_at INTEGER NOT NULL, released_at INTEGER
) STRICT;
CREATE INDEX leases_credential ON credential_leases(credential_id,expires_at);
CREATE TABLE request_attempts (
 id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES run_sessions(id), user_id TEXT NOT NULL REFERENCES users(id),
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), credential_version INTEGER NOT NULL,
 route TEXT NOT NULL, profile_version TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN('prepared','dispatching','streaming','completed','failed','cancelled','interrupted')),
 error_code TEXT NOT NULL, metering_state TEXT NOT NULL, bytes_received INTEGER NOT NULL, created_at INTEGER NOT NULL, finished_at INTEGER,
 lease_id TEXT NOT NULL REFERENCES credential_leases(id)
) STRICT;
CREATE INDEX attempts_user ON request_attempts(user_id,created_at);
CREATE TABLE credential_revisions (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), version INTEGER NOT NULL,
 billing_group_id TEXT NOT NULL REFERENCES billing_groups(id), group_version INTEGER NOT NULL,
 multiplier TEXT NOT NULL, status TEXT NOT NULL, actor_id TEXT NOT NULL REFERENCES users(id), created_at INTEGER NOT NULL,
 PRIMARY KEY(credential_id,version)
) STRICT;
CREATE TRIGGER credential_revisions_no_update BEFORE UPDATE ON credential_revisions BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER credential_revisions_no_delete BEFORE DELETE ON credential_revisions BEGIN SELECT RAISE(ABORT,'append_only'); END;
