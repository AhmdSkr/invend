-- Sets the units on hand (?2) and their value (?3) for the item ?1, making its
-- row the first time it is written.
INSERT INTO item_stock (item_id, quantity, value) VALUES (?1, ?2, ?3)
ON CONFLICT (item_id) DO UPDATE SET quantity = excluded.quantity, value = excluded.value;
