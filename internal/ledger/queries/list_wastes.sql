-- A page of wastes, newest first by created_at then ID.
-- ?1 is a LIKE pattern in lower case, or NULL for no search; lower() and the
-- pattern both fold ASCII only, so the search ignores case whatever
-- case_sensitive_like says. ?2 is an item ID or NULL for any, matched on live
-- lines. ?3 and ?4 bound created_at in Unix milliseconds, ?4 excluded, either
-- NULL for none. ?5 is the user of the first action, or NULL for any. ?6
-- includes voided wastes.
-- The lines and the cost are over the lines the document holds: the live
-- ones, or for a voided one those its void removed.
-- ?7 is the page's size and ?8 how many rows to skip. The last column is how
-- many wastes the filter picks, whatever the page cuts; a page past the
-- end has no rows and so no total.
SELECT w.id, w.note,
	(SELECT count(*) FROM waste_lines AS l WHERE l.waste_id = w.id
		AND (w.voided_at IS NULL AND l.removed_at IS NULL
				OR w.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = w.version)),
	(SELECT coalesce(sum(l.line_cost), 0) FROM waste_lines AS l
		WHERE l.waste_id = w.id
			AND (w.voided_at IS NULL AND l.removed_at IS NULL
				OR w.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = w.version)),
	mk.user_id, u.name, w.created_at, w.voided_at,
	count(*) OVER ()
FROM wastes AS w
LEFT JOIN action_audit AS mk ON mk.resource = 'waste' AND mk.resource_id = w.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
WHERE (?1 IS NULL
		OR lower(w.note) LIKE ?1 ESCAPE '\'
		OR EXISTS (
			SELECT 1 FROM waste_lines AS l JOIN items AS i ON i.id = l.item_id
			WHERE l.waste_id = w.id AND l.removed_at IS NULL
				AND (lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')))
	AND (?2 IS NULL OR EXISTS (
		SELECT 1 FROM waste_lines AS l
		WHERE l.waste_id = w.id AND l.removed_at IS NULL AND l.item_id = ?2))
	AND (?3 IS NULL OR w.created_at >= ?3)
	AND (?4 IS NULL OR w.created_at < ?4)
	AND (?5 IS NULL OR mk.user_id = ?5)
	AND (?6 OR w.voided_at IS NULL)
ORDER BY w.created_at DESC, w.id DESC
LIMIT ?7 OFFSET ?8;
