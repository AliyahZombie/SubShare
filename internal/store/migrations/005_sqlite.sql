CREATE TABLE native_output_bounds (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id),
 credential_version INTEGER NOT NULL,
 native TEXT NOT NULL,
 output_bound INTEGER NOT NULL CHECK(output_bound>0),
 observed_at INTEGER NOT NULL,
 PRIMARY KEY(credential_id,credential_version,native)
) STRICT;
