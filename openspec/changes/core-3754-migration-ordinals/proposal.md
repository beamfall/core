## Why

CORE-3754 prevents parallel changes from claiming the same migration ordinal in a database's embedded migration set. Both files can otherwise be applied in filename order without detecting the conflict.

## What changes

The store rejects duplicate ordinals and malformed migration filenames before opening its databases or applying migrations. A duplicate error identifies both files. A fast unit test checks all embedded migration sets in `make gate`.

Existing migration files and schema versions are outside this change. Reverting the check requires no schema rollback.
