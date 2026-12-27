-- Preserve the immutable historical table and its original triggers.
ALTER TABLE quota_model_groups RENAME TO quota_model_groups_legacy;
ALTER TABLE quota_model_groups_legacy RENAME CONSTRAINT quota_model_groups_pkey TO quota_model_groups_legacy_pkey;
CREATE TABLE quota_model_groups (
 credential_id TEXT NOT NULL REFERENCES upstream_credentials(id), native TEXT NOT NULL,
 quota_group TEXT NOT NULL, evidence TEXT NOT NULL, version BIGINT NOT NULL,
 normalized_native TEXT NOT NULL DEFAULT '',
 source TEXT NOT NULL DEFAULT 'manual' CHECK(source IN ('manual','auto')),
 confidence TEXT NOT NULL DEFAULT 'confirmed' CHECK(confidence IN ('confirmed','pending')),
 active BOOLEAN NOT NULL DEFAULT TRUE,
 evidence_json TEXT NOT NULL DEFAULT '{}', created_at BIGINT NOT NULL DEFAULT 0,
 PRIMARY KEY(credential_id,native,version)
);
WITH stripped AS (
 SELECT *, regexp_replace(native, '-(none|minimal|low|medium|high|xhigh|max|thinking)$', '') AS base FROM quota_model_groups_legacy
), normalized AS (
 SELECT *, CASE WHEN right(base,5)='-none' OR
 right(base,8)='-minimal' OR
 right(base,4)='-low' OR
 right(base,7)='-medium' OR
 right(base,5)='-high' OR
 right(base,6)='-xhigh' OR
 right(base,4)='-max' OR
 right(base,9)='-thinking'
 THEN native ELSE base END AS normalized FROM stripped
)
INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version,normalized_native,evidence_json)
 SELECT credential_id,native,quota_group,evidence,version,
 (CASE WHEN substr(native,1,7)='gemini-' THEN 'google/'
       WHEN substr(native,1,7)='claude-' THEN 'anthropic/'
       WHEN substr(native,1,4)='gpt-' THEN 'openai/' ELSE '' END) || normalized,
 json_build_object('legacy_evidence',evidence)::text
 FROM normalized;
CREATE TRIGGER quota_model_groups_current_immutable BEFORE UPDATE OR DELETE ON quota_model_groups FOR EACH ROW EXECUTE FUNCTION reject_mutation();
CREATE INDEX quota_binding_identity ON quota_model_groups(credential_id,normalized_native,source,version);
