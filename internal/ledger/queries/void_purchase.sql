-- Voids the live purchase ?3 at version ?2, at ?1 (Unix milliseconds).
UPDATE purchases
SET voided_at = ?1, version = ?2, updated_at = ?1
WHERE id = ?3 AND voided_at IS NULL;
