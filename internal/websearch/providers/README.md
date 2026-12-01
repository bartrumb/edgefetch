# Web-search provider manifests

Each `*.yaml` file here defines one search provider. Both hubs use it: the self-hosted Go hub directly, and the
Cloudflare Worker through the WASM engine. Request building, reply parsing, planning and fusion live in Go
(`internal/websearch`); the Worker only sends the HTTP request with the secret attached.

After editing a file, run `npm run adapter:compile` in `hub/`, which also regenerates `compiled.json`. CI runs
`npm run adapter:check` and fails when `compiled.json` is stale.

## Fields

| Field | Meaning |
|---|---|
| `id`, `name` | Provider id (also the file name) and display name. |
| `secret`, `auth.header`, `auth.prefix` | Env var holding the key (`*_API_KEY` / `*_API_TOKEN`), the header that carries it, and an optional prefix such as `"Bearer "`. Omit `secret` for keyless providers. |
| `request.method`, `request.url` | `GET` (params become the query string) or `POST` (params become a JSON body). The URL may use `{var.*}`. |
| `request.params` | Ordered `{name, value}` list. `value` is a literal or a placeholder: `{query}`, `{count}`, `{timeRange}`, `{includeDomains}`, `{excludeDomains}`, `{country}` (`{COUNTRY}` upper-cases it), `{language}`, `{category}`, `{var.name}`. A placeholder that resolves to nothing drops the parameter. `optional: true` marks a parameter that is retried without on a status in `retryWithoutOptionalOn`. `rest` / `binding` limit a parameter to the REST call or the Workers AI binding call. |
| `request.query` | Query rewrites: `siteFromSingleIncludeDomain` (prefix `site:<domain>`), `maxWords`, `maxChars`. |
| `request.count` | Clamp for `{count}`. |
| `request.timeRange` | Maps `day`/`week`/`month`/`year` to the provider's own values. |
| `request.vars` | Operator variables (`required`, `requiredForRest`, `httpBase`, anchored `pattern`, `enum`, `default`). |
| `request.timeoutMs`, `request.minGapMs` | Per-request timeout, and the minimum gap between calls to this provider (Worker pacing). |
| `response.lists` | Where the results are: `path` (dotted, or a list of alternatives), `single` for one object, and the `url` / `title` / `snippet` fields. `compose: true` merges `extraSnippets` and prefixes an absolute date from `dates`. `snippetMaxChars` bounds a raw snippet. |
| `response.maxItemsPerCount`, `response.retryAfterBodyField` | Row cap relative to `{count}`, and a JSON field with the 429 retry delay in seconds. |
| `cost.usdPerRequest`, `cost.basis` | List-price estimate per call, used for search telemetry (not a bill). |
| `capabilities` | `domainFilter` (`native` / `site` / `none`), `timeRange`, `freshness` (`high` / `normal` / `low`). Routing reads these. |
