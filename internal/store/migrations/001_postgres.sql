CREATE TABLE installation_lock (id INTEGER PRIMARY KEY CHECK(id=1), marker INTEGER NOT NULL);
INSERT INTO installation_lock VALUES(1,0);
CREATE TABLE bootstrap_state (id INTEGER PRIMARY KEY CHECK(id=1), consumed INTEGER NOT NULL CHECK(consumed IN(0,1)));
INSERT INTO bootstrap_state VALUES(1,0);
CREATE TABLE installation_config (
 id INTEGER PRIMARY KEY CHECK(id=1), currency TEXT NOT NULL CHECK(currency IN('CNY','USD')),
 fx_usd_to_base TEXT NOT NULL, fx_version BIGINT NOT NULL CHECK(fx_version>0)
);
CREATE TABLE billing_groups (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, multiplier TEXT NOT NULL,
 version BIGINT NOT NULL CHECK(version>0)
);
CREATE TABLE users (
 id TEXT PRIMARY KEY, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
 role TEXT NOT NULL CHECK(role IN('root','user')), disabled INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN(0,1)),
 created_at BIGINT NOT NULL
);
CREATE TABLE sessions (
 id TEXT PRIMARY KEY, family_id TEXT NOT NULL, user_id TEXT NOT NULL REFERENCES users(id),
 mode TEXT NOT NULL CHECK(mode IN('cookie','bearer')),
 access_hash TEXT NOT NULL UNIQUE, refresh_hash TEXT NOT NULL UNIQUE, csrf_hash TEXT NOT NULL,
 access_expires_at BIGINT NOT NULL, refresh_expires_at BIGINT NOT NULL,
 revoked_at BIGINT, successor_id TEXT, created_at BIGINT NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_family ON sessions(family_id);
CREATE TABLE login_limits (key_hash TEXT PRIMARY KEY, attempts INTEGER NOT NULL, window_start BIGINT NOT NULL);
CREATE TABLE wallets (
 user_id TEXT PRIMARY KEY REFERENCES users(id), balance_nanos BIGINT NOT NULL DEFAULT 0,
 open_holds_nanos BIGINT NOT NULL DEFAULT 0 CHECK(open_holds_nanos>=0),
 version BIGINT NOT NULL DEFAULT 0 CHECK(version>=0)
);
CREATE TABLE wallet_entries (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), actor_id TEXT NOT NULL REFERENCES users(id),
 delta_nanos BIGINT NOT NULL CHECK(delta_nanos<>0), before_nanos BIGINT NOT NULL, after_nanos BIGINT NOT NULL,
 currency TEXT NOT NULL CHECK(currency IN('CNY','USD')), reason TEXT NOT NULL,
 idempotency_key TEXT NOT NULL UNIQUE, request_hash TEXT NOT NULL,
 version BIGINT NOT NULL CHECK(version>0), created_at BIGINT NOT NULL,
 UNIQUE(user_id,version), CHECK(after_nanos=before_nanos+delta_nanos)
);
CREATE INDEX wallet_entries_user ON wallet_entries(user_id,version);
CREATE TABLE audit_events (
 id TEXT PRIMARY KEY, actor_id TEXT REFERENCES users(id), action TEXT NOT NULL,
 target_id TEXT NOT NULL, created_at BIGINT NOT NULL
);
CREATE FUNCTION reject_mutation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'append_only'; END $$;
CREATE TRIGGER wallet_entries_immutable BEFORE UPDATE OR DELETE ON wallet_entries FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER audit_events_immutable BEFORE UPDATE OR DELETE ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER default_group_immutable BEFORE UPDATE OR DELETE ON billing_groups FOR EACH ROW WHEN (OLD.id='default') EXECUTE FUNCTION reject_mutation();
