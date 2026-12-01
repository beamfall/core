-- CORE-3814 (encrypted-library mirror of catalog 0168): the manual lookup ordinal keeps the picked parent row key, the
-- {parent} a nested child listing substitutes into the item lookup and its
-- maps (a track's release). Empty when no parent was picked, which is every
-- ordinal stored before this migration.
ALTER TABLE media_operator_ordinal
    ADD COLUMN parent_key TEXT NOT NULL DEFAULT '' CHECK (length(parent_key) <= 255);
