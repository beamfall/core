-- CORE-2984: mirrors catalog 0174. A date-field browse of an Encrypted
-- Library reads its page in date order straight from this index, so it carries
-- media_id and the planner never visits the table row. It replaces the
-- (field, value_ms) index of 0004, which is its prefix.
DROP INDEX IF EXISTS media_field_date_fv_idx;
CREATE INDEX media_field_date_fvm_idx ON media_field_date(field, value_ms, media_id);
