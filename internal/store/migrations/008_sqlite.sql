CREATE TABLE oauth_login_jobs (
 id TEXT PRIMARY KEY,
 owner_id TEXT NOT NULL REFERENCES users(id),
 session_id TEXT NOT NULL REFERENCES sessions(id),
 alias_name TEXT NOT NULL,
 billing_group_id TEXT NOT NULL REFERENCES billing_groups(id),
 egress_mode TEXT NOT NULL,
 state TEXT NOT NULL,
 code_submitted INTEGER NOT NULL DEFAULT 0 CHECK(code_submitted IN (0,1)),
 created_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX oauth_login_jobs_owner ON oauth_login_jobs(owner_id,created_at);
CREATE UNIQUE INDEX oauth_login_one_active_session ON oauth_login_jobs(session_id)
 WHERE state IN ('starting','awaiting_code','code_submitted');
