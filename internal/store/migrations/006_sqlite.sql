CREATE TABLE quota_schedules (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 owner TEXT NOT NULL DEFAULT '', fence INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
 due_at INTEGER NOT NULL DEFAULT 0, failures INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE quota_observations (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), credential_version INTEGER NOT NULL,
 slot TEXT NOT NULL, observed_at INTEGER NOT NULL, source_at INTEGER NOT NULL,
 status TEXT NOT NULL, error_code TEXT NOT NULL, native_version TEXT NOT NULL,
 structure_json TEXT NOT NULL, snapshots_json TEXT NOT NULL,
 UNIQUE(credential_id,slot)
) STRICT;
CREATE INDEX quota_history ON quota_observations(credential_id,sequence);
CREATE TABLE quota_model_groups (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), native TEXT NOT NULL,
 quota_group TEXT NOT NULL, evidence TEXT NOT NULL, version INTEGER NOT NULL,
 PRIMARY KEY(credential_id,native,version)
) STRICT;
CREATE TABLE estimator_samples (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, pair_key TEXT NOT NULL UNIQUE,
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), quota_group TEXT NOT NULL,
 limit_id TEXT NOT NULL, window_id TEXT NOT NULL, observed_at INTEGER NOT NULL,
 sample_json TEXT NOT NULL
) STRICT;
CREATE TRIGGER quota_observations_no_update BEFORE UPDATE ON quota_observations BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER quota_observations_no_delete BEFORE DELETE ON quota_observations BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER quota_model_groups_no_update BEFORE UPDATE ON quota_model_groups BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER quota_model_groups_no_delete BEFORE DELETE ON quota_model_groups BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER estimator_samples_no_update BEFORE UPDATE ON estimator_samples BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER estimator_samples_no_delete BEFORE DELETE ON estimator_samples BEGIN SELECT RAISE(ABORT,'append_only'); END;
