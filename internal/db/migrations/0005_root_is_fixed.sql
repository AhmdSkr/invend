-- Who is root is fixed when the account is made: no user becomes root, and
-- root never stops being root.

CREATE TRIGGER users_is_root_fixed
BEFORE UPDATE OF is_root ON users
WHEN NEW.is_root IS NOT OLD.is_root
BEGIN
	SELECT RAISE(ABORT, 'no user can become root or stop being root');
END;
