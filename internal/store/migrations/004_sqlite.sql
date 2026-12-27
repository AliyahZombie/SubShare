CREATE TABLE native_broker_leases (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 owner TEXT NOT NULL, fence INTEGER NOT NULL CHECK(fence>0),
 expires_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE native_broker_observations (
 credential_id TEXT PRIMARY KEY REFERENCES upstream_credentials(id),
 credential_version INTEGER NOT NULL, observed_at INTEGER NOT NULL,
 native_version TEXT NOT NULL, result_json TEXT NOT NULL
) STRICT;
