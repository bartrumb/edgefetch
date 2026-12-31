CREATE TABLE IF NOT EXISTS cached_photos (
  url_key TEXT PRIMARY KEY,
  scope_prefix TEXT NOT NULL,
  image_url TEXT NOT NULL,
  content_sha256 TEXT NOT NULL,
  blob_sha256 TEXT NOT NULL,
  r2_key TEXT NOT NULL,
  mime_type TEXT NOT NULL,
  format TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  etag TEXT NOT NULL,
  last_modified TEXT NOT NULL,
  checked_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_cached_photos_scope_sha ON cached_photos(scope_prefix, content_sha256);
CREATE INDEX IF NOT EXISTS idx_cached_photos_checked_at ON cached_photos(checked_at);
