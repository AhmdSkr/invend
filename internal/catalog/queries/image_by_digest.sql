-- The ID of the image with digest ?, if one is stored. The length test is
-- what lets the partial index on real digests answer this.
SELECT id FROM images WHERE sha256 = ? AND length(sha256) > 0;
