-- Date-range lookups of refunds, purchase returns, wastes and stocktakes, as
-- purchases and sales already have.

CREATE INDEX refunds_created_at ON refunds (created_at, id);
CREATE INDEX purchase_returns_created_at ON purchase_returns (created_at, id);
CREATE INDEX wastes_created_at ON wastes (created_at, id);
CREATE INDEX stocktakes_created_at ON stocktakes (created_at, id);
