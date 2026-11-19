-- The item's version, and its current image's ID, type and bytes, which are
-- NULL when it has none. No row means no such item.
SELECT items.version, images.id, images.type, images.bytes
FROM items LEFT JOIN images ON images.id = items.image_id
WHERE items.id = ?;
