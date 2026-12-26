# D1 Migrations

Migrations live under two directories matching the Cloudflare D1 bindings:

- `meta/` — primary metadata database (`META`)
- `search/` — FTS5 search index database (`SEARCH`)

Applied migration filenames (including historical names such as `0003_round7_multiuser_hardening.sql`, `0004_round9_founder_pinning.sql`, and `0005_round10_vault_and_oauth.sql`) are **immutable**. Wrangler tracks applied migrations by exact filename in `d1_migrations`, so renaming an existing `.sql` file breaks existing deployments. Add new schema changes as a new numbered `.sql` file at the end of the sequence.
