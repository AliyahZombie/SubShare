CREATE TABLE installation_lock (id INTEGER PRIMARY KEY CHECK(id=1), marker INTEGER NOT NULL);
INSERT INTO installation_lock VALUES(1,0);
CREATE TABLE bootstrap_state (id INTEGER PRIMARY KEY CHECK(id=1), consumed INTEGER NOT NULL CHECK(consumed IN(0,1)));
INSERT INTO bootstrap_state VALUES(1,0);
CREATE TABLE installation_config (
 id INTEGER PRIMARY KEY CHECK(id=1), currency TEXT NOT NULL CHECK(currency IN('CNY','USD')),
 fx_usd_to_base TEXT NOT NULL, fx_version INTEGER NOT NULL CHECK(fx_version>0)
) STRICT;
CREATE TABLE billing_groups (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, multiplier TEXT NOT NULL,
 version INTEGER NOT NULL CHECK(version>0)
) STRICT;
CREATE TABLE users (
 id TEXT PRIMARY KEY, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
 role TEXT NOT NULL CHECK(role IN('root','user')), disabled INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN(0,1)),
 created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE sessions (
 id TEXT PRIMARY KEY, family_id TEXT NOT NULL, user_id TEXT NOT NULL REFERENCES users(id),
 mode TEXT NOT NULL CHECK(mode IN('cookie','bearer')),
 access_hash TEXT NOT NULL UNIQUE, refresh_hash TEXT NOT NULL UNIQUE, csrf_hash TEXT NOT NULL,
 access_expires_at INTEGER NOT NULL, refresh_expires_at INTEGER NOT NULL,
 revoked_at INTEGER, successor_id TEXT, created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_family ON sessions(family_id);
CREATE TABLE login_limits (key_hash TEXT PRIMARY KEY, attempts INTEGER NOT NULL, window_start INTEGER NOT NULL);
CREATE TABLE wallets (
 user_id TEXT PRIMARY KEY REFERENCES users(id), balance_nanos INTEGER NOT NULL DEFAULT 0,
 open_holds_nanos INTEGER NOT NULL DEFAULT 0 CHECK(open_holds_nanos>=0),
 version INTEGER NOT NULL DEFAULT 0 CHECK(version>=0)
) STRICT;
CREATE TABLE wallet_entries (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), actor_id TEXT NOT NULL REFERENCES users(id),
 delta_nanos INTEGER NOT NULL CHECK(delta_nanos<>0), before_nanos INTEGER NOT NULL, after_nanos INTEGER NOT NULL,
 currency TEXT NOT NULL CHECK(currency IN('CNY','USD')), reason TEXT NOT NULL,
 idempotency_key TEXT NOT NULL UNIQUE, request_hash TEXT NOT NULL,
 version INTEGER NOT NULL CHECK(version>0), created_at INTEGER NOT NULL,
 UNIQUE(user_id,version), CHECK(after_nanos=before_nanos+delta_nanos)
) STRICT;
CREATE INDEX wallet_entries_user ON wallet_entries(user_id,version);
CREATE TABLE audit_events (
 id TEXT PRIMARY KEY, actor_id TEXT REFERENCES users(id), action TEXT NOT NULL,
 target_id TEXT NOT NULL, created_at INTEGER NOT NULL
) STRICT;
CREATE TRIGGER wallet_entries_no_update BEFORE UPDATE ON wallet_entries BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER wallet_entries_no_delete BEFORE DELETE ON wallet_entries BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER audit_events_no_delete BEFORE DELETE ON audit_events BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER default_group_no_delete BEFORE DELETE ON billing_groups WHEN OLD.id='default' BEGIN SELECT RAISE(ABORT,'default_group_required'); END;
CREATE TRIGGER default_group_no_change BEFORE UPDATE ON billing_groups WHEN OLD.id='default' BEGIN SELECT RAISE(ABORT,'default_group_immutable'); END;
