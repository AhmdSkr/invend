-- A new refund of the sale ?1 at version 1, made at ?3 (Unix milliseconds).
INSERT INTO refunds (sale_id, note, version, created_at, updated_at)
VALUES (?1, ?2, 1, ?3, ?3)
RETURNING id;
