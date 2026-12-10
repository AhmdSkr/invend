-- A new waste at version 1, made at ?2 (Unix milliseconds).
INSERT INTO wastes (note, version, created_at, updated_at)
VALUES (?1, 1, ?2, ?2)
RETURNING id;
