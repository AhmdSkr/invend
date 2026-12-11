-- When the newest document of any kind was made, voided ones included, in Unix
-- milliseconds, or NULL when there is no document.
SELECT max(at) FROM (
	SELECT max(created_at) AS at FROM purchases
	UNION ALL
	SELECT max(created_at) FROM sales
	UNION ALL
	SELECT max(created_at) FROM refunds
	UNION ALL
	SELECT max(created_at) FROM purchase_returns
	UNION ALL
	SELECT max(created_at) FROM wastes
	UNION ALL
	SELECT max(created_at) FROM stocktakes
);
