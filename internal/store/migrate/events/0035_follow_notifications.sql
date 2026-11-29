-- CORE-3667: notification opt-in belongs to the follow and ends on unfollow.
ALTER TABLE follow ADD COLUMN new_entry_notifications INTEGER NOT NULL DEFAULT 0
  CHECK (new_entry_notifications IN (0, 1));
