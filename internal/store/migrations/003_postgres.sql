CREATE TABLE pricing_catalogs (
 hash TEXT PRIMARY KEY, source TEXT NOT NULL, fetched_at BIGINT NOT NULL, raw_json TEXT NOT NULL, parsed_json TEXT NOT NULL
);
CREATE TABLE model_mappings (
 native TEXT NOT NULL, version BIGINT NOT NULL, canonical TEXT NOT NULL, evidence TEXT NOT NULL,
 fixture BIGINT NOT NULL CHECK(fixture IN(0,1)), response_models TEXT NOT NULL, cache_in_input BIGINT NOT NULL CHECK(cache_in_input IN(0,1)), thoughts_in_output BIGINT NOT NULL CHECK(thoughts_in_output IN(0,1)), max_output BIGINT NOT NULL CHECK(max_output>0),
 PRIMARY KEY(native,version)
);

CREATE TRIGGER pricing_catalogs_no_update BEFORE UPDATE OR DELETE ON pricing_catalogs FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER model_mappings_no_update BEFORE UPDATE OR DELETE ON model_mappings FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TABLE usage_checkpoints (
 attempt_id TEXT NOT NULL REFERENCES request_attempts(id), seq BIGINT NOT NULL CHECK(seq>0), progress_json TEXT NOT NULL, created_at BIGINT NOT NULL,
 PRIMARY KEY(attempt_id,seq)
);
CREATE TRIGGER usage_checkpoints_immutable BEFORE UPDATE OR DELETE ON usage_checkpoints FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TABLE billing_reservations (
 attempt_id TEXT PRIMARY KEY REFERENCES request_attempts(id), user_id TEXT NOT NULL REFERENCES users(id),
 hold_nanos BIGINT NOT NULL CHECK(hold_nanos>=0), snapshot_json TEXT NOT NULL, input_json TEXT NOT NULL,
 phase TEXT NOT NULL CHECK(phase IN('prepared','dispatching','streaming','settled')),
 expires_at BIGINT NOT NULL, cancel_requested BIGINT NOT NULL DEFAULT 0 CHECK(cancel_requested IN(0,1)),
 charge_nanos BIGINT NOT NULL DEFAULT 0 CHECK(charge_nanos>=0), rank BIGINT NOT NULL DEFAULT 0,
 revision BIGINT NOT NULL DEFAULT 0, created_at BIGINT NOT NULL
);
CREATE INDEX billing_recovery ON billing_reservations(phase,expires_at);
CREATE TABLE billing_settlements (
 attempt_id TEXT NOT NULL REFERENCES billing_reservations(attempt_id), revision BIGINT NOT NULL,
 event_key TEXT NOT NULL UNIQUE, actor_id TEXT NOT NULL REFERENCES users(id), reason TEXT NOT NULL,
 charge_nanos BIGINT NOT NULL CHECK(charge_nanos>=0), delta_nanos BIGINT NOT NULL,
 source TEXT NOT NULL, completeness TEXT NOT NULL, basis TEXT NOT NULL, dispatch_uncertain BIGINT NOT NULL,
 usage_json TEXT NOT NULL, tier BIGINT NOT NULL, created_at BIGINT NOT NULL,
 PRIMARY KEY(attempt_id,revision)
);
CREATE TRIGGER billing_settlements_immutable BEFORE UPDATE OR DELETE ON billing_settlements FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER billing_snapshots_immutable BEFORE UPDATE OF snapshot_json,input_json,hold_nanos,user_id,attempt_id ON billing_reservations FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TABLE pricing_fetches (sequence BIGSERIAL PRIMARY KEY, hash TEXT NOT NULL REFERENCES pricing_catalogs(hash), fetched_at BIGINT NOT NULL);
CREATE TRIGGER pricing_fetches_immutable BEFORE UPDATE OR DELETE ON pricing_fetches FOR EACH ROW EXECUTE FUNCTION reject_mutation();
