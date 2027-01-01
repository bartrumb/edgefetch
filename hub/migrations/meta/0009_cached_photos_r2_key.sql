-- Finds the rows that name one stored picture, so that a picture is deleted with the last row that names it.
CREATE INDEX IF NOT EXISTS idx_cached_photos_r2_key ON cached_photos(r2_key);
