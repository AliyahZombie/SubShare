ALTER TABLE model_mappings ADD COLUMN mapping_rule TEXT NOT NULL DEFAULT '';
ALTER TABLE model_mappings ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE model_mappings ADD COLUMN catalog_hash TEXT NOT NULL DEFAULT '';
