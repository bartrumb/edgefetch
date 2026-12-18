# Write an adapter with an AI agent

Give the prompt below to a coding agent (Claude Code, Codex, Cursor, …) together with a few example URLs for the
site. It produces one declarative YAML manifest, tests it against the live site, and opens a pull request. It does not
merge anything.

New adapters are pure declarative data: a YAML manifest in
`internal/extract/adapters/<category>/<id>/adapter.yaml` (validated by `docs/adapters/adapter.schema.json`) is compiled
to `compiled.json` and run by the Go engine (the Cloudflare hub runs the same engine as WebAssembly). See
[ADAPTERS.md](ADAPTERS.md) and [docs/adapters/DSL.md](adapters/DSL.md) for the `dsl: 2` format and the
Ring 1 guarantees every adapter gets (SSRF checks, robots, bounded sizes, linear-time parsing).

Outside contributors: code pull requests need an invitation (`.github/VOUCHED.td`, see
[CONTRIBUTING.md](../CONTRIBUTING.md)). Run the prompt locally and attach the manifest and fixture to an issue instead;
the maintainer will open the pull request.

## The prompt

```text
You are writing an EdgeFetch declarative site adapter. New adapters are pure data: one YAML manifest in
internal/extract/adapters/<category>/<id>/adapter.yaml (starting with
`# yaml-language-server: $schema=../../../../../docs/adapters/adapter.schema.json`), co-located fixtures in
internal/extract/adapters/<category>/<id>/fixtures/, and a generated README.md produced by `npm run adapter:compile`.
Never write TypeScript, JavaScript or Go for a site adapter unless a maintainer explicitly asked for a justified `uses:`
formatter, never add a regex that can backtrack, and never call an endpoint the site does not serve publicly to
anonymous visitors.

Input: example URLs for one site (and optionally what today's output is missing). Work in order and stop at the first
step that fails, saying why.

1. Permission & existing coverage check.
   - Run `./edgefetch adapter-where <url>` (or `cd hub && npm run adapter:where -- <url>`) on each example URL first!
     A platform adapter or universal engine (Shopify, WooCommerce, Schema.org, Zendesk, ...) may already cover the host;
     claiming the host in a new manifest takes it away from that adapter.
   - Fetch https://<host>/robots.txt and read the group for the "edgefetch" user agent, or "*" when there is none.
     If the paths you plan to fetch are disallowed, or a Content-Signal line says ai-input=no, stop: no adapter, or
     htmlRoutes on pages that are allowed.
   - Keyless public sources only: no cookies, API keys, paid plans, or undocumented private APIs.
   - If the only good source needs a key, an account or a paid plan, stop: no adapter. Name the official API or MCP
     server callers should use instead. (detect_only manifests are retired; the compiler rejects them.)

2. Choose the source, in this order, and say which one and why:
   a) A same-site machine-readable twin: a JSON or XML API, a .json / .md / raw URL, RSS or Atom, a sitemap, llms.txt,
      or a GraphQL GET. Use `dsl: 2` with `routes` (or single-route `match` + `twin` + `dslV2`).
   b) A public registry or CDN mirror on another host (for example a package registry or jsDelivr). Use a twin and add
      the host to APPROVED_CROSS_DOMAIN_TWIN_HOSTS in hub/scripts/compile-manifests.mjs and to
      approvedCrossDomainTwinHostsGo in internal/extract/declarative.go, each with a one-line justification.
   c) Structured data inside the HTML: JSON-LD, __NEXT_DATA__, __NUXT_DATA__, SSR state. Use `htmlRoutes` with
      `mode: dsl_v2` (`source.kind: html` or `source.kind: hydration`).
   d) CSS selectors, `<table>`, or `<dl>` on server-rendered HTML. Use `htmlRoutes` with `mode: dsl_v2`.
   Start from the proposer or `adapter:new` scaffold. `docs/adapters/DSL.md` describes every field, and
   `docs/adapters/adapter.schema.json` checks them in the editor:
     cd hub && npm run adapter:propose -- <url>            (dry run: prints a draft manifest)
     cd hub && npm run adapter:new <category>/<id>         (scaffolds pure-data `dsl: 2` twin; add `--html` for HTML)

3. Write the manifest (`internal/extract/adapters/<category>/<id>/adapter.yaml`).
   - Keep `# yaml-language-server: $schema=../../../../../docs/adapters/adapter.schema.json` on line 1.
   - Comment why this source was chosen and any quirk of the site.
   - Exact hosts only; no broad wildcards over a public suffix.
   - Narrow match patterns, with a character set on every path or query parameter.
   - hashRoutes: true only for single-page apps routed by #fragment.
   - completeOutput: true only when the output stands for the whole page (a recipe, a package README). Otherwise the page
     text is added below an output that holds less than half of the page's words.
   - Twins: set kind and accept; maxBytes at most 4 MiB (4194304); fallbackFetchUrl for documents that can outgrow it; notFoundText for the words its 404 answer uses when the entry does not exist;
     companion for a field the main document often lacks.
   - No credential headers, ever.
   - Guard (`dslV2.guard.rejectNegativeShell` / `rejectJsonError` + `requireFields` / `requireVars`) so that a changed
     or empty upstream fails open to normal HTML extraction instead of returning an empty or error shell.
   - Output Markdown a reader wants: title, the key facts, tables/sections, the body, links. Values exactly as the
     source gives them; nothing invented, nothing dropped that matters.
   - Politeness settings (min_interval_ms, max_concurrent, strict_robots) only when the site needs them: match a
     robots.txt Crawl-delay, and slow down for sites that answer bursts with 429.
   - Name a single route after the adapter (route id = adapter id); the fixture test compares them.

4. Test against the live site.
   cd hub
   npm run adapter:compile
   npm run adapter:test -- <id> <url> --record     for 3 or more URLs, including an edge case and a URL that does not
                                                   exist (the adapter must fail open, not return an error page).
                                                   Keep the "--": without it npm swallows --record.
   The recorder keeps only the first 64 KiB of a page. It writes `default.json`, then one file named after each further
   page, under `internal/extract/adapters/<category>/<id>/fixtures/`, and records what the adapter printed in
   `internal/extract/testdata/adapter_goldens/<id>.golden.json`. When the content sits deeper in the page, or the
   site rate-limits the recorder's robots.txt + page requests, build the fixture JSON files under
   `internal/extract/adapters/<category>/<id>/fixtures/` from the live page trimmed to the parts the manifest reads,
   and include `negativeCases` for not-found / empty shells. Say so in the PR.
   Compare each result with plain HTML extraction of the same URL (edgefetch scrape <url>, or the hub without the
   adapter): every important fact kept, nothing added.
   npm run adapter:test
   npm run adapter:check
   node scripts/run-tests.mjs --e2e-only
   If you changed Go or the cross-domain allowlist: go run ./cmd/adapterinv && go test ./internal/extract/... and
   node scripts/build-wasm.mjs.

5. Deliver a pull request; never merge it.
   - Branch adapter/<id>. Stage only `adapter.yaml` and `fixtures/` under `internal/extract/adapters/<category>/<id>/`,
     the adapter's golden file, and the allowlist files if you changed them. Do not commit generated files (`compiled.json`, the schema, the
     inventory, adapter READMEs): a CI check refuses them. `bash scripts/generate.sh --list` names them.
   - git commit -s.
   - Pull request body: the source and why; the robots.txt result; a before/after sample (HTML extraction vs adapter);
     the test results; risks (rate limits, likely upstream changes).
   If the site cannot be done well, say so and recommend no adapter, naming any official API or MCP server. No adapter
   is better than a wrong one.
```

## What the maintainer checks

- `edgefetch adapter-where <url>` confirms no existing adapter or universal engine already owns the target better.
- The robots.txt and Content-Signal result is stated, and the chosen paths are allowed.
- A site whose only good source needs a key gets no adapter; the report names the official route instead.
- The source choice follows the order above, with a reason.
- `npm run adapter:check`, `npm run adapter:test` and the e2e expansion suite pass.
- The fixtures cover a normal page, an edge case and a not-found URL that fails open.
- Output keeps every important fact from the plain HTML extraction and adds nothing.
