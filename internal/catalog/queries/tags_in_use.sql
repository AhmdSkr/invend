-- The tag column ignores ASCII case, so tags that differ only in case are
-- one, spelled as one of the items has it.
SELECT DISTINCT tag FROM item_tags
JOIN items ON items.id = item_tags.item_id
WHERE items.archived_at IS NULL
ORDER BY tag;
