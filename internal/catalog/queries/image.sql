-- An image's type and bytes. No row means no such image.
SELECT type, bytes FROM images WHERE id = ?;
