CREATE TABLE origin_library (
    library_id TEXT PRIMARY KEY REFERENCES library(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL UNIQUE REFERENCES nodehost_node(id) ON DELETE RESTRICT,
    node_pin TEXT NOT NULL UNIQUE
);
