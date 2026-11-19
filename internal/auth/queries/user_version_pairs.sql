-- The versions asked for, as a JSON array of [id, version] pairs, and the one
-- before each. A version is in the history once a later one replaced it, or
-- else it is the live row. Neither side reads the key's hash: the history
-- does not hold it.
WITH want (id, version) AS (
	SELECT value ->> 0, value ->> 1 FROM json_each(?)
),
wanted (id, version) AS (
	SELECT id, version FROM want
	UNION
	SELECT id, version - 1 FROM want
)
SELECT h.id, h.name, h.is_root, h.created_at, h.key_issued_at, h.key_version, h.deactivated_at, h.version
FROM wanted w
JOIN users_history h ON h.id = w.id AND h.version = w.version
UNION ALL
SELECT u.id, u.name, u.is_root, u.created_at, u.key_issued_at, u.key_version, u.deactivated_at, u.version
FROM wanted w
JOIN users u ON u.id = w.id AND u.version = w.version;
