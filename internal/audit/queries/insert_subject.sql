-- Writes another user an action was about, with a short note.
INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (?, ?, ?);
