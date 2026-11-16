-- Records a change to the item's image, only if the version still matches.
UPDATE items SET updated_at = ?1, version = version + 1
WHERE id = ?2 AND version = ?3;
