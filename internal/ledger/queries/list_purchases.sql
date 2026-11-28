-- A page of purchases, newest first by created_at then ID.
-- ?1 is a LIKE pattern in lower case, or NULL for no search; lower() and the
-- pattern both fold ASCII only, so the search ignores case whatever
-- case_sensitive_like says. ?2 is an item ID or NULL for any, matched on live
-- lines. ?3 and ?4 bound created_at in Unix milliseconds, ?4 excluded, either
-- NULL for none. ?5 is the user of the first action, or NULL for any. ?6
-- includes voided purchases.
-- ?7 is the page's size and ?8 how many rows to skip. The last column is how
-- many purchases the filter picks, whatever the page cuts; a page past the
-- end has no rows and so no total.
SELECT p.id, p.supplier, p.reference,
	(SELECT count(*) FROM purchase_lines AS l WHERE l.purchase_id = p.id AND l.removed_at IS NULL),
	(SELECT coalesce(sum(l.quantity * l.unit_cost), 0) FROM purchase_lines AS l
		WHERE l.purchase_id = p.id AND l.removed_at IS NULL),
	mk.user_id, u.name, p.created_at, p.voided_at,
	count(*) OVER ()
FROM purchases AS p
LEFT JOIN action_audit AS mk ON mk.resource = 'purchases' AND mk.resource_id = p.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
WHERE (?1 IS NULL
		OR lower(p.supplier) LIKE ?1 ESCAPE '\' OR lower(p.reference) LIKE ?1 ESCAPE '\' OR lower(p.note) LIKE ?1 ESCAPE '\'
		OR EXISTS (
			SELECT 1 FROM purchase_lines AS l JOIN items AS i ON i.id = l.item_id
			WHERE l.purchase_id = p.id AND l.removed_at IS NULL
				AND (lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')))
	AND (?2 IS NULL OR EXISTS (
		SELECT 1 FROM purchase_lines AS l
		WHERE l.purchase_id = p.id AND l.removed_at IS NULL AND l.item_id = ?2))
	AND (?3 IS NULL OR p.created_at >= ?3)
	AND (?4 IS NULL OR p.created_at < ?4)
	AND (?5 IS NULL OR mk.user_id = ?5)
	AND (?6 OR p.voided_at IS NULL)
ORDER BY p.created_at DESC, p.id DESC
LIMIT ?7 OFFSET ?8;
