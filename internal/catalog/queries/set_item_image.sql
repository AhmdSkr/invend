-- Points the item at an image, or at none when ?1 is NULL, only if the
-- version still matches.
UPDATE items SET image_id = ?1, updated_at = ?2
WHERE id = ?3 AND version = ?4;
