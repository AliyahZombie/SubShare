CREATE TABLE native_broker_leases (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 owner TEXT NOT NULL, fence BIGINT NOT NULL CHECK(fence>0),
 expires_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE TABLE native_broker_observations (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 credential_version BIGINT NOT NULL, observed_at BIGINT NOT NULL,
 native_version TEXT NOT NULL, result_json TEXT NOT NULL
);
