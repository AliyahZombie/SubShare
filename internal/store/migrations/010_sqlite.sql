CREATE TABLE custom_model_prices (
 model_name TEXT PRIMARY KEY, prices_json TEXT NOT NULL, context_limit INTEGER NOT NULL CHECK(context_limit>0), output_limit INTEGER NOT NULL CHECK(output_limit>0), updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE model_name_mappings (
 source_model TEXT PRIMARY KEY, target_model TEXT NOT NULL, updated_at INTEGER NOT NULL, CHECK(source_model<>target_model)
) STRICT;
CREATE INDEX model_name_mappings_target ON model_name_mappings(target_model);
