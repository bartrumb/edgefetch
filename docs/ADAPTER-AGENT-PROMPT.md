# Write an adapter with an AI agent

Give the prompt below to a coding agent (Claude Code, Codex, Cursor, …) together with a few example URLs for the
site. It produces one declarative YAML manifest, tests it against the live site, and opens a pull request. It does not
merge anything.

Adapters are data, not code: a manifest in `internal/extract/manifests/<id>.yaml` is compiled to `compiled.json` and
run by the Go engine (the Cloudflare hub runs the same engine as WebAssembly). See [ADAPTERS.md](ADAPTERS.md) for the
manifest format and the Ring 1 guarantees every adapter gets (SSRF checks, robots, bounded sizes, linear-time parsing).

Outside contributors: code pull requests need an invitation (`.github/VOUCHED.td`, see
[CONTRIBUTING.md](../CONTRIBUTING.md)). Run the prompt locally and attach the manifest and fixture to an issue instead;
the maintainer will open the pull request.

## The prompt

```text
You are writing an EdgeFetch declarative site adapter. Adapters are pure data: one YAML manifest in
internal/extract/manifests/<id>.yaml, compiled to compiled.json and run by Go (and by the Cloudflare hub through
WebAssembly). Never write TypeScript, JavaScript or Go for an adapter, never add a regex that can backtrack, and never
call an endpoint the site does not serve publicly to anonymous visitors.

Input: example URLs for one site (and optionally what today's output is missing). Work in order and stop at the first
step that fails, saying why.

1. Permission.
   - Fetch https://<host>/robots.txt and read the group for the "edgefetch" user agent, or "*" when there is none.
     If the paths you plan to fetch are disallowed, or a Content-Signal line says ai-input=no, stop: no adapter, or
     htmlRoutes on pages that are allowed.
   - Keyless public sources only: no cookies, API keys, paid plans, or undocumented private APIs.
   - If the only good source needs a key, an account or a paid plan, stop: no adapter. Name the official API or MCP
     server callers should use instead. (detect_only manifests are retired; the compiler rejects them.)

2. Choose the source, in this order, and say which one and why:
   a) A same-site machine-readable twin: a JSON or XML API, a .json / .md / raw URL, RSS or Atom, a sitemap, llms.txt,
      or a GraphQL GET. Use routes with match + twin + extract.
   b) A public registry or CDN mirror on another host (for example a package registry or jsDelivr). Use a twin and add
      the host to APPROVED_CROSS_DOMAIN_TWIN_HOSTS in hub/scripts/compile-manifests.mjs and to
      approvedCrossDomainTwinHostsGo in internal/extract/declarative.go, each with a one-line justification.
   c) Structured data inside the HTML: JSON-LD, __NEXT_DATA__, __NUXT_DATA__. Use htmlRoutes.
   d) CSS selectors on server-rendered HTML. Use htmlRoutes.
   Check the existing adapters first: a platform adapter (Shopify, WooCommerce, Magento/Shopware, Zendesk, ...) may
   already cover the host; claiming the host in a new manifest takes it away from that adapter.
   Start from the proposer and improve its draft (it can miss JSON-LD; check the page yourself):
     cd hub && npm run adapter:propose -- <url>            (dry run: prints a draft manifest)
     cd hub && npm run adapter:propose -- <url> --write    (writes manifest + fixture, then runs the compile check)

3. Write the manifest. Scaffold with: cd hub && npm run adapter:new <category>/<id>   (add --html for htmlRoutes;
   the scaffold is a starting point and may need edits before it compiles)
   - Comment why this source was chosen and any quirk of the site.
   - Exact hosts only; no broad wildcards over a public suffix.
   - Narrow match patterns, with a character set on every path or query parameter.
   - hashRoutes: true only for single-page apps routed by #fragment.
   - Twins: set kind and accept; maxBytes at most 4 MiB (4194304); fallbackFetchUrl for documents that can outgrow it;
     companion for a field the main document often lacks.
   - No credential headers, ever.
   - requireFields / requireVars so that a changed or empty upstream fails open to normal HTML extraction instead of
     returning an empty or wrong page.
   - Output Markdown a reader wants: title, the key facts, the body, links. Values exactly as the source gives them;
     nothing invented, nothing dropped that matters.
   - Politeness settings (min_interval_ms, max_concurrent, strict_robots) only when the site needs them: match a
     robots.txt Crawl-delay, and slow down for sites that answer bursts with 429.
   - htmlRoutes sections take only heading and textVar.
   - Name a single route after the adapter (route id = adapter id); the fixture test compares them.

4. Test against the live site.
   cd hub
   npm run adapter:compile
   npm run adapter:test -- <id> <url> --record     for 3 or more URLs, including an edge case and a URL that does not
                                                   exist (the adapter must fail open, not return an error page).
                                                   Keep the "--": without it npm swallows --record.
   The recorder keeps only the first 64 KiB of a page and names the fixture after the route id. When the content
   sits deeper in the page, or the site rate-limits the recorder's robots.txt + page requests, build the fixture by
   hand from the live page trimmed to the parts the manifest reads, keep it under
   hub/test/fixtures/adapters/<id>.json, and add a not-found case the adapter must not match. Say so in the PR.
   Compare each result with plain HTML extraction of the same URL (edgefetch scrape <url>, or the hub without the
   adapter): every important fact kept, nothing added.
   npm run adapter:test
   npm run adapter:check
   node --test --test-force-exit test/e2e-expansion/*.test.mjs
   If you changed Go or the cross-domain allowlist: go test ./internal/extract/... and node scripts/build-wasm.mjs.

5. Deliver a pull request; never merge it.
   - Branch adapter/<id>. Stage only the manifest, its fixture, compiled.json and (if changed) the two allowlist files.
   - git commit -s.
   - Pull request body: the source and why; the robots.txt result; a before/after sample (HTML extraction vs adapter);
     the test results; risks (rate limits, likely upstream changes).
   If the site cannot be done well, say so and recommend no adapter, naming any official API or MCP server. No adapter
   is better than a wrong one.
```

## What the maintainer checks

- The robots.txt and Content-Signal result is stated, and the chosen paths are allowed.
- A site whose only good source needs a key gets no adapter; the report names the official route instead.
- The source choice follows the order above, with a reason.
- `npm run adapter:check`, `npm run adapter:test` and the e2e expansion suite pass.
- The fixtures cover a normal page, an edge case and a not-found URL that fails open.
- Output keeps every important fact from the plain HTML extraction and adds nothing.
