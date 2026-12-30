# D1 Migrations

Migrations live under two directories matching the Cloudflare D1 bindings:

- `meta/` — primary metadata database (`META`)
- `search/` — FTS5 search index database (`SEARCH`)

## Execution Order

Wrangler applies migrations strictly in ascending lexicographical (numeric prefix) order and tracks each applied file by exact filename in `d1_migrations`.

### `meta/` (`META` binding)

1. `0001_tracking.sql` — core `artifacts`, `pages`, `fetches`, `documents`, and `crawls` tracking tables and base indexes.
2. `0002_multiuser.sql` — multi-user ownership columns and user directory tables.
3. `0003_round7_multiuser_hardening.sql` — multi-user isolation constraints and indexes.
4. `0004_round9_founder_pinning.sql` — founder pinning columns on `users`.
5. `0005_round10_vault_and_oauth.sql` — historical vault and OAuth mirror tables (`user_mcp_servers`, `oauth_tokens`, `oauth_grant_rate_limits`). Active vault credentials and OAuth tokens are stored in Durable Object SQLite (`AgentHubDO`); these D1 tables are unused by the current Worker runtime and remain only for immutable migration history.
6. `0006_fetches_time_idx.sql` — `fetches(fetched_at)` index supporting bounded 90-day retention pruning.
7. `0007_runtime_tables.sql` — runtime `META` tables (`hub_settings`, `private_crawl_pages`, `jobs_salary_observations`, `search_events`, `search_spend`, `search_cache`) and their indexes so freshly migrated databases match runtime expectations before the first write.

### `search/` (`SEARCH` binding)

1. `0001_fts.sql` — `chunks` table, `chunks_fts` FTS5 virtual table, and synchronization triggers.

## Applying Migrations

Apply `META` and `SEARCH` migrations independently (always in order):

```bash
npx wrangler d1 migrations apply META --remote --config wrangler.toml
npx wrangler d1 migrations apply SEARCH --remote --config wrangler.toml
```

## Immutability Policy

Applied migration filenames (including historical names such as `0003_round7_multiuser_hardening.sql`, `0004_round9_founder_pinning.sql`, and `0005_round10_vault_and_oauth.sql`) are **immutable**. Wrangler tracks applied migrations by exact filename in `d1_migrations`, so renaming or reordering an existing `.sql` file breaks existing deployments. Always add new schema changes as a new sequentially numbered `.sql` file at the end of the directory.
