CREATE TABLE quota_schedules (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 owner TEXT NOT NULL DEFAULT '', fence BIGINT NOT NULL DEFAULT 0, expires_at BIGINT NOT NULL DEFAULT 0,
 due_at BIGINT NOT NULL DEFAULT 0, failures BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE quota_observations (
 sequence BIGSERIAL PRIMARY KEY, id TEXT NOT NULL UNIQUE,
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), credential_version BIGINT NOT NULL,
 slot TEXT NOT NULL, observed_at BIGINT NOT NULL, source_at BIGINT NOT NULL,
 status TEXT NOT NULL, error_code TEXT NOT NULL, native_version TEXT NOT NULL,
 structure_json TEXT NOT NULL, snapshots_json TEXT NOT NULL,
 UNIQUE(credential_id,slot)
);
CREATE INDEX quota_history ON quota_observations(credential_id,sequence);
CREATE TABLE quota_model_groups (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), native TEXT NOT NULL,
 quota_group TEXT NOT NULL, evidence TEXT NOT NULL, version BIGINT NOT NULL,
 PRIMARY KEY(credential_id,native,version)
);
CREATE TABLE estimator_samples (
 sequence BIGSERIAL PRIMARY KEY, pair_key TEXT NOT NULL UNIQUE,
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), quota_group TEXT NOT NULL,
 limit_id TEXT NOT NULL, window_id TEXT NOT NULL, observed_at BIGINT NOT NULL,
 sample_json TEXT NOT NULL
);
CREATE TRIGGER quota_observations_immutable BEFORE UPDATE OR DELETE ON quota_observations FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER quota_model_groups_immutable BEFORE UPDATE OR DELETE ON quota_model_groups FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE TRIGGER estimator_samples_immutable BEFORE UPDATE OR DELETE ON estimator_samples FOR EACH ROW EXECUTE FUNCTION reject_mutation();
