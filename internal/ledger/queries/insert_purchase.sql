-- A new purchase at version 1, made at ?4 (Unix milliseconds).
INSERT INTO purchases (supplier, reference, note, version, created_at, updated_at)
VALUES (?1, ?2, ?3, 1, ?4, ?4)
RETURNING id;
