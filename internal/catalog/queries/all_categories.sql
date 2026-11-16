SELECT DISTINCT category FROM items
WHERE category IS NOT NULL
ORDER BY category COLLATE NOCASE, category;
