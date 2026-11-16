-- The item's version, and its image's type and bytes, which are NULL when it
-- has none. No row means no such item.
SELECT items.version, item_images.type, item_images.bytes
FROM items LEFT JOIN item_images ON item_images.item_id = items.id
WHERE items.id = ?;
