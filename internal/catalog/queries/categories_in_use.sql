SELECT DISTINCT category FROM items
WHERE category IS NOT NULL AND archived_at IS NULL
ORDER BY category COLLATE NOCASE, category;
