-- ?1 is a JSON array of currency versions. Each of them and the one before
-- it, wherever each is kept, in the columns of currency.sql. Whether a price
-- is stored is not kept per version, so that column is always false.
WITH want (version) AS (
	SELECT value FROM json_each(?1)
),
v AS (
	SELECT code, exponent, symbol, version FROM currency WHERE id = 1
	UNION ALL
	SELECT code, exponent, symbol, version FROM currency_history WHERE id = 1
)
SELECT code, exponent, symbol, version, FALSE
FROM v
WHERE version IN (SELECT version FROM want UNION ALL SELECT version - 1 FROM want)
ORDER BY version;
