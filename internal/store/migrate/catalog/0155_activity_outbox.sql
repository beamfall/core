-- CORE-3748: an audit row commits with the catalog decision it describes and
-- is appended to the activity log from here, so no decision is compensated
-- after its commit when the events append fails.
CREATE TABLE activity_outbox (
  outbox_key TEXT PRIMARY KEY,
  activity TEXT NOT NULL
);
