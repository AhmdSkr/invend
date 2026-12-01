-- One client for each name ignoring ASCII case, in the spelling of the
-- latest sale that used it, ordered ignoring case; at most 500. Voided
-- sales count.
SELECT client FROM (
	SELECT client, lower(client) AS folded,
		row_number() OVER (PARTITION BY lower(client) ORDER BY created_at DESC, id DESC) AS n
	FROM sales
	WHERE client IS NOT NULL
)
WHERE n = 1
ORDER BY folded
LIMIT 500;
