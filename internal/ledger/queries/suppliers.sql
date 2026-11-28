-- One supplier for each name ignoring ASCII case, in the spelling of the
-- latest purchase that used it, ordered ignoring case; at most 500. Voided
-- purchases count.
SELECT supplier FROM (
	SELECT supplier, lower(supplier) AS folded,
		row_number() OVER (PARTITION BY lower(supplier) ORDER BY created_at DESC, id DESC) AS n
	FROM purchases
	WHERE supplier IS NOT NULL
)
WHERE n = 1
ORDER BY folded
LIMIT 500;
