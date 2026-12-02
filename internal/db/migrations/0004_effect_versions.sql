-- The version of a resource an effect made, so an effect that writes a new
-- version of a document can be found from that version. Moves no data.
--
-- An effect that made no version, and every effect recorded before this,
-- holds NULL. The column is added in place: the table keeps its rows and its
-- triggers.

ALTER TABLE system_audit ADD COLUMN version INTEGER CHECK (version IS NULL OR version >= 1);

-- Finds the effect that made a given version of a resource.
CREATE INDEX system_audit_resource ON system_audit (resource, resource_id, version);
