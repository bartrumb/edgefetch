-- Runtime META tables created lazily by Worker handlers (robots-bypass, crawl-job, salaries, search-store).
-- Including them in migrations keeps freshly provisioned D1 META databases at full schema parity before first request.

CREATE TABLE IF NOT EXISTS hub_settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS private_crawl_pages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  crawl_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  url TEXT NOT NULL,
  status INTEGER NOT NULL,
  outcome TEXT NOT NULL,
  title TEXT,
  content_sha256 TEXT,
  r2_key TEXT,
  markdown_inline TEXT,
  fetched_at INTEGER NOT NULL,
  warnings_json TEXT,
  blocked_json TEXT
);

CREATE INDEX IF NOT EXISTS private_crawl_pages_idx ON private_crawl_pages(crawl_id, user_id, fetched_at ASC);

CREATE TABLE IF NOT EXISTS jobs_salary_observations (
  url TEXT PRIMARY KEY,
  title_family TEXT NOT NULL,
  seniority TEXT NOT NULL,
  company_key TEXT NOT NULL,
  location_bucket TEXT NOT NULL,
  currency TEXT NOT NULL,
  seen_at INTEGER NOT NULL,
  obs_json TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS jobs_salary_observations_family ON jobs_salary_observations (title_family, seen_at);

CREATE TABLE IF NOT EXISTS search_events (
  ts INTEGER NOT NULL,
  query_hash TEXT NOT NULL,
  mode TEXT,
  class TEXT,
  cache TEXT,
  providers_json TEXT,
  rerank_model TEXT,
  rerank_ms INTEGER,
  total_ms INTEGER,
  cost_usd REAL,
  result_count INTEGER
);

CREATE INDEX IF NOT EXISTS idx_search_events_ts ON search_events(ts);

CREATE TABLE IF NOT EXISTS search_spend (
  day TEXT NOT NULL,
  provider TEXT NOT NULL,
  calls INTEGER NOT NULL,
  cost_usd REAL NOT NULL,
  PRIMARY KEY (day, provider)
);

CREATE TABLE IF NOT EXISTS search_cache (
  cache_key TEXT PRIMARY KEY,
  payload_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_search_cache_expires ON search_cache(expires_at);
