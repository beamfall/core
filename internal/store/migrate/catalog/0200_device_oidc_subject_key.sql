ALTER TABLE device ADD COLUMN oidc_subject_key TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_device_oidc_subject_key
  ON device(oidc_subject_key)
  WHERE oidc_subject_key != '';
