-- Every version, current or kept, of the item ?1's lines, each line's versions
-- together and oldest first. A version has its document and date, whether it
-- is removed, its quantity (for a stocktake line, counted less expected), a
-- purchase or sale line's units returned or refunded, a purchase line's unit
-- cost, and the stored cost of a sale, waste or stocktake line; what does not
-- apply is 0. One statement, so the versions are from one moment.
SELECT 'purchase' AS kind, id, version, purchase_id, updated_at, removed_at IS NOT NULL,
	quantity, returned, unit_cost, 0
FROM purchase_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'purchase', id, version, purchase_id, updated_at, removed_at IS NOT NULL,
	quantity, returned, unit_cost, 0
FROM purchase_lines
WHERE item_id = ?1
UNION ALL
SELECT 'sale', id, version, sale_id, updated_at, removed_at IS NOT NULL,
	quantity, refunded, 0, line_cost
FROM sale_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'sale', id, version, sale_id, updated_at, removed_at IS NOT NULL,
	quantity, refunded, 0, line_cost
FROM sale_lines
WHERE item_id = ?1
UNION ALL
SELECT 'refund', id, version, refund_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, 0
FROM refund_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'refund', id, version, refund_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, 0
FROM refund_lines
WHERE item_id = ?1
UNION ALL
SELECT 'return', id, version, purchase_return_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, 0
FROM purchase_return_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'return', id, version, purchase_return_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, 0
FROM purchase_return_lines
WHERE item_id = ?1
UNION ALL
SELECT 'waste', id, version, waste_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, line_cost
FROM waste_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'waste', id, version, waste_id, updated_at, removed_at IS NOT NULL,
	quantity, 0, 0, line_cost
FROM waste_lines
WHERE item_id = ?1
UNION ALL
SELECT 'stocktake', id, version, stocktake_id, updated_at, removed_at IS NOT NULL,
	counted - expected, 0, 0, line_cost
FROM stocktake_lines_history
WHERE item_id = ?1
UNION ALL
SELECT 'stocktake', id, version, stocktake_id, updated_at, removed_at IS NOT NULL,
	counted - expected, 0, 0, line_cost
FROM stocktake_lines
WHERE item_id = ?1
ORDER BY kind, id, version;
