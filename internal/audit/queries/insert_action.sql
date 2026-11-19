-- Writes one action: who acted, how they got in, and what they did.
INSERT INTO action_audit (at, user_id, via, session_id, token_id, token_label, address, action, resource, resource_id, version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
