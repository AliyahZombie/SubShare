CREATE TABLE api_keys (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id),
 key_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, label TEXT NOT NULL,
 created_at BIGINT NOT NULL, revoked_at BIGINT
);
CREATE INDEX api_keys_user ON api_keys(user_id,created_at);
ALTER TABLE request_attempts ADD COLUMN api_key_id TEXT REFERENCES api_keys(id);
ALTER TABLE request_attempts ADD COLUMN model TEXT;
ALTER TABLE request_attempts ADD COLUMN lease_expires_at BIGINT NOT NULL DEFAULT 0;
UPDATE request_attempts a SET model=COALESCE(
 (SELECT CASE WHEN pg_input_is_valid(b.snapshot_json, 'jsonb') THEN
 CASE WHEN jsonb_typeof(b.snapshot_json::jsonb #> '{price,mapping,native}')='string' THEN NULLIF(b.snapshot_json::jsonb #>> '{price,mapping,native}','') END END FROM billing_reservations b WHERE b.attempt_id=a.id),
 (SELECT NULLIF(r.model,'') FROM run_sessions r WHERE r.id=a.run_id));
ALTER TABLE request_attempts DROP COLUMN run_id;
ALTER TABLE request_attempts DROP COLUMN lease_id;
CREATE INDEX attempts_credential_active ON request_attempts(credential_id,state,lease_expires_at);
CREATE INDEX attempts_expired ON request_attempts(lease_expires_at) WHERE state IN('prepared','dispatching','streaming');
ALTER TABLE billing_reservations ADD COLUMN api_key_id TEXT REFERENCES api_keys(id);
ALTER TABLE billing_reservations ADD COLUMN credential_id TEXT REFERENCES upstream_credentials(id);
ALTER TABLE billing_reservations ADD COLUMN credential_version BIGINT;
UPDATE billing_reservations b SET credential_id=a.credential_id,credential_version=a.credential_version FROM request_attempts a WHERE a.id=b.attempt_id;
DROP TRIGGER billing_snapshots_immutable ON billing_reservations;
CREATE TRIGGER billing_snapshots_immutable BEFORE UPDATE OF snapshot_json,input_json,hold_nanos,user_id,attempt_id,api_key_id,credential_id,credential_version ON billing_reservations FOR EACH ROW EXECUTE FUNCTION reject_mutation();
DROP TABLE credential_leases;
DROP TABLE run_sessions;
UPDATE sessions SET revoked_at=COALESCE(revoked_at,0) WHERE mode='bearer';
DROP TABLE client_bootstrap_tokens;
