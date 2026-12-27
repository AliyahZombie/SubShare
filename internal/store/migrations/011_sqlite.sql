-- Preserve the immutable historical table and its original triggers.
ALTER TABLE quota_model_groups RENAME TO quota_model_groups_legacy;
CREATE TABLE quota_model_groups (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), native TEXT NOT NULL,
 quota_group TEXT NOT NULL, evidence TEXT NOT NULL, version INTEGER NOT NULL,
 normalized_native TEXT NOT NULL DEFAULT '',
 source TEXT NOT NULL DEFAULT 'manual' CHECK(source IN ('manual','auto')),
 confidence TEXT NOT NULL DEFAULT 'confirmed' CHECK(confidence IN ('confirmed','pending')),
 active INTEGER NOT NULL DEFAULT 1,
 evidence_json TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(credential_id,native,version)
) STRICT;
WITH stripped AS (
 SELECT *, CASE
 WHEN substr(native,-5)='-none' THEN substr(native,1,length(native)-5)
 WHEN substr(native,-8)='-minimal' THEN substr(native,1,length(native)-8)
 WHEN substr(native,-4)='-low' THEN substr(native,1,length(native)-4)
 WHEN substr(native,-7)='-medium' THEN substr(native,1,length(native)-7)
 WHEN substr(native,-5)='-high' THEN substr(native,1,length(native)-5)
 WHEN substr(native,-6)='-xhigh' THEN substr(native,1,length(native)-6)
 WHEN substr(native,-4)='-max' THEN substr(native,1,length(native)-4)
 WHEN substr(native,-9)='-thinking' THEN substr(native,1,length(native)-9)
 ELSE native END AS base FROM quota_model_groups_legacy
), normalized AS (
 SELECT *, CASE WHEN substr(base,-5)='-none' OR
 substr(base,-8)='-minimal' OR
 substr(base,-4)='-low' OR
 substr(base,-7)='-medium' OR
 substr(base,-5)='-high' OR
 substr(base,-6)='-xhigh' OR
 substr(base,-4)='-max' OR
 substr(base,-9)='-thinking'
 THEN native ELSE base END AS normalized FROM stripped
)
INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version,normalized_native,evidence_json)
 SELECT credential_id,native,quota_group,evidence,version,
 (CASE WHEN substr(native,1,7)='gemini-' THEN 'google/'
       WHEN substr(native,1,7)='claude-' THEN 'anthropic/'
       WHEN substr(native,1,4)='gpt-' THEN 'openai/' ELSE '' END) || normalized,
 json_object('legacy_evidence',evidence)
 FROM normalized;
CREATE TRIGGER quota_model_groups_current_no_update BEFORE UPDATE ON quota_model_groups BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE TRIGGER quota_model_groups_current_no_delete BEFORE DELETE ON quota_model_groups BEGIN SELECT RAISE(ABORT,'append_only'); END;
CREATE INDEX quota_binding_identity ON quota_model_groups(credential_id,normalized_native,source,version);
