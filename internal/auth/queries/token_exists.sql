-- Tells a token already revoked from one that is not the user's or not there.
SELECT EXISTS (SELECT 1 FROM tokens WHERE id = ? AND user_id = ?);
