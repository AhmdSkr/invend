-- The tags of the items whose IDs are in the JSON array ?, ordered as
-- item_tags.sql orders one item's.
SELECT item_id, tag FROM item_tags
WHERE item_id IN (SELECT value FROM json_each(?))
ORDER BY item_id, tag;
