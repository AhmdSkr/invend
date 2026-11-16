-- The tag column ignores ASCII case, so this orders them that way.
SELECT tag FROM item_tags WHERE item_id = ? ORDER BY tag;
