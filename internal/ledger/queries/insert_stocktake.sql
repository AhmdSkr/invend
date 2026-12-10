-- A new stocktake at version 1, made at ?2 (Unix milliseconds).
INSERT INTO stocktakes (note, version, created_at, updated_at)
VALUES (?1, 1, ?2, ?2)
RETURNING id;
