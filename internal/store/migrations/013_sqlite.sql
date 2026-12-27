CREATE TABLE api_keys (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id),
 key_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, label TEXT NOT NULL,
 created_at INTEGER NOT NULL, revoked_at INTEGER
) STRICT;
CREATE INDEX api_keys_user ON api_keys(user_id,created_at);
CREATE TABLE request_attempts_new (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id),
 api_key_id TEXT REFERENCES api_keys(id),
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), credential_version INTEGER NOT NULL,
 model TEXT, lease_expires_at INTEGER NOT NULL,
 route TEXT NOT NULL, profile_version TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN('prepared','dispatching','streaming','completed','failed','cancelled','interrupted')),
 error_code TEXT NOT NULL, metering_state TEXT NOT NULL, bytes_received INTEGER NOT NULL,
 created_at INTEGER NOT NULL, finished_at INTEGER
) STRICT;
INSERT INTO request_attempts_new
 SELECT a.id,a.user_id,NULL,a.credential_id,a.credential_version,
 COALESCE((SELECT CASE WHEN json_valid(b.snapshot_json) THEN
 CASE WHEN json_type(b.snapshot_json,'$.price.mapping.native')='text'
 THEN NULLIF(json_extract(b.snapshot_json,'$.price.mapping.native'),'') END END
 FROM billing_reservations b WHERE b.attempt_id=a.id),NULLIF(r.model,'')),
 0,a.route,a.profile_version,a.state,a.error_code,a.metering_state,a.bytes_received,a.created_at,a.finished_at
 FROM request_attempts a LEFT JOIN run_sessions r ON r.id=a.run_id;
DROP TABLE request_attempts;
ALTER TABLE request_attempts_new RENAME TO request_attempts;
CREATE INDEX attempts_user ON request_attempts(user_id,created_at);
CREATE INDEX attempts_credential_active ON request_attempts(credential_id,state,lease_expires_at);
CREATE INDEX attempts_expired ON request_attempts(lease_expires_at) WHERE state IN('prepared','dispatching','streaming');
ALTER TABLE billing_reservations ADD COLUMN api_key_id TEXT REFERENCES api_keys(id);
ALTER TABLE billing_reservations ADD COLUMN credential_id TEXT REFERENCES upstream_credentials(id);
ALTER TABLE billing_reservations ADD COLUMN credential_version INTEGER;
UPDATE billing_reservations SET
 credential_id=(SELECT credential_id FROM request_attempts a WHERE a.id=attempt_id),
 credential_version=(SELECT credential_version FROM request_attempts a WHERE a.id=attempt_id);
DROP TRIGGER billing_snapshots_immutable;
CREATE TRIGGER billing_snapshots_immutable BEFORE UPDATE OF snapshot_json,input_json,hold_nanos,user_id,attempt_id,api_key_id,credential_id,credential_version ON billing_reservations BEGIN SELECT RAISE(ABORT,'immutable_snapshot'); END;
DROP TABLE credential_leases;
DROP TABLE run_sessions;
UPDATE sessions SET revoked_at=COALESCE(revoked_at,0) WHERE mode='bearer';
DROP TABLE client_bootstrap_tokens;
