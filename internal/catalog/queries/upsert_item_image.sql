INSERT INTO item_images (item_id, type, bytes) VALUES (?1, ?2, ?3)
ON CONFLICT (item_id) DO UPDATE SET type = excluded.type, bytes = excluded.bytes;
