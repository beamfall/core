-- OIDC devices enrolled before 0199 record no subject, so unlinking could
-- never reach them. Revoke them once; their users sign in again. Only OIDC
-- sign-in issues the "dev-oidc-" Device ID prefix.
UPDATE device SET revoked = 1
  WHERE id GLOB 'dev-oidc-*' AND oidc_subject_key = '';
DELETE FROM auth_session
  WHERE device_id IN (SELECT id FROM device WHERE id GLOB 'dev-oidc-*' AND oidc_subject_key = '');
