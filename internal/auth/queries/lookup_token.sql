-- A revoked or expired token, or one whose user is deactivated, matches
-- nothing even while its row is still there.
SELECT u.id, u.name, u.is_root, u.created_at, u.key_issued_at, u.key_version, u.deactivated_at, u.version,
       t.id, t.label, t.scope, t.created_at, t.expires_at, t.last_used_at
FROM tokens t
JOIN users u ON u.id = t.user_id
WHERE t.hash = ?
  AND t.revoked_at IS NULL
  AND (t.expires_at IS NULL OR t.expires_at > ?)
  AND u.deactivated_at IS NULL;
