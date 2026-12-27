CREATE TABLE pricing_catalogs (
 hash TEXT PRIMARY KEY, source TEXT NOT NULL, fetched_at INTEGER NOT NULL, raw_json TEXT NOT NULL, parsed_json TEXT NOT NULL
) STRICT;
CREATE TABLE model_mappings (
 native TEXT NOT NULL, version INTEGER NOT NULL, canonical TEXT NOT NULL, evidence TEXT NOT NULL,
 fixture INTEGER NOT NULL CHECK(fixture IN(0,1)), response_models TEXT NOT NULL, cache_in_input INTEGER NOT NULL CHECK(cache_in_input IN(0,1)), thoughts_in_output INTEGER NOT NULL CHECK(thoughts_in_output IN(0,1)), max_output INTEGER NOT NULL CHECK(max_output>0),
 PRIMARY KEY(native,version)
) STRICT;
CREATE TRIGGER pricing_catalogs_no_update BEFORE UPDATE ON pricing_catalogs BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER pricing_catalogs_no_delete BEFORE DELETE ON pricing_catalogs BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER model_mappings_no_update BEFORE UPDATE ON model_mappings BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER model_mappings_no_delete BEFORE DELETE ON model_mappings BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TABLE usage_checkpoints (
 attempt_id TEXT NOT NULL REFERENCES request_attempts(id), seq INTEGER NOT NULL CHECK(seq>0), progress_json TEXT NOT NULL, created_at INTEGER NOT NULL,
 PRIMARY KEY(attempt_id,seq)
) STRICT;
CREATE TRIGGER usage_checkpoints_no_update BEFORE UPDATE ON usage_checkpoints BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER usage_checkpoints_no_delete BEFORE DELETE ON usage_checkpoints BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TABLE billing_reservations (
 attempt_id TEXT PRIMARY KEY REFERENCES request_attempts(id), user_id TEXT NOT NULL REFERENCES users(id),
 hold_nanos INTEGER NOT NULL CHECK(hold_nanos>=0), snapshot_json TEXT NOT NULL, input_json TEXT NOT NULL,
 phase TEXT NOT NULL CHECK(phase IN('prepared','dispatching','streaming','settled')),
 expires_at INTEGER NOT NULL, cancel_requested INTEGER NOT NULL DEFAULT 0 CHECK(cancel_requested IN(0,1)),
 charge_nanos INTEGER NOT NULL DEFAULT 0 CHECK(charge_nanos>=0), rank INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX billing_recovery ON billing_reservations(phase,expires_at);
CREATE TABLE billing_settlements (
 attempt_id TEXT NOT NULL REFERENCES billing_reservations(attempt_id), revision INTEGER NOT NULL,
 event_key TEXT NOT NULL UNIQUE, actor_id TEXT NOT NULL REFERENCES users(id), reason TEXT NOT NULL,
 charge_nanos INTEGER NOT NULL CHECK(charge_nanos>=0), delta_nanos INTEGER NOT NULL,
 source TEXT NOT NULL, completeness TEXT NOT NULL, basis TEXT NOT NULL, dispatch_uncertain INTEGER NOT NULL,
 usage_json TEXT NOT NULL, tier INTEGER NOT NULL, created_at INTEGER NOT NULL,
 PRIMARY KEY(attempt_id,revision)
) STRICT;
CREATE TRIGGER billing_settlements_no_update BEFORE UPDATE ON billing_settlements BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER billing_settlements_no_delete BEFORE DELETE ON billing_settlements BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER billing_snapshots_immutable BEFORE UPDATE OF snapshot_json,input_json,hold_nanos,user_id,attempt_id ON billing_reservations BEGIN SELECT RAISE(ABORT,'immutable_snapshot'); END;
CREATE TABLE pricing_fetches (sequence INTEGER PRIMARY KEY AUTOINCREMENT, hash TEXT NOT NULL REFERENCES pricing_catalogs(hash), fetched_at INTEGER NOT NULL) STRICT;
CREATE TRIGGER pricing_fetches_no_update BEFORE UPDATE ON pricing_fetches BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER pricing_fetches_no_delete BEFORE DELETE ON pricing_fetches BEGIN SELECT RAISE(ABORT,'append_only'); END;
