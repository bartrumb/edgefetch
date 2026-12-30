# Rules for coding agents and contributors

[docs/INTERNALS.md](docs/INTERNALS.md) explains the reasons behind most of these.

1. **Write logic once, in Go.** Parsing, sanitizing, adapters, jobs, catalogs, the research agent, MCP federation, robots
   rules and policy live in `cmd/` and `internal/`. TypeScript in `hub/` connects them to Cloudflare: Durable Objects,
   R2, D1, Workflows, cron, HTTP and OAuth routing. When the Worker needs something Go does, export it from
   `cmd/edgefetch-wasm` and call it. Never port Go to TypeScript, and never add a Node or Deno version of the hub;
   people who host it themselves run `edgefetch --mode=hub`.
2. **Keep dependencies as they are.** `github.com/coder/websocket` is the only Go module, and cgo is off.
3. **Give every outbound request a deadline** (`context.WithTimeout`, `AbortSignal.timeout`). If you do not read a body
   to the end, drain a bounded amount or cancel it, and close it.
4. **Never weaken politeness or safety.** That covers robots.txt, `Content-Signal: ai-input=no`, not paying on HTTP 402,
   the address check at dial time (`RejectNonPublicPeer`), and stopping at a block or a CAPTCHA. Browser disguises,
   TLS fingerprint spoofing and CAPTCHA solvers are out of scope.
5. **Adapters are data.** The YAML in `internal/extract/adapters/` and the extractors in `internal/extract` and
   `internal/jobs` turn a URL and a body into a record. They get no secrets and no network access. Do not re-add keyless
   adapters or domains listed in `docs/adapters/removed-adapters.json` (enforced by
   `TestNoRemovedAdaptersOrDomainsReintroduced`).
6. **Read untrusted input in linear time**, within a size limit. No nested quantifiers, no rescanning from each `<`.
   Timing belongs in benchmarks, not in unit tests.
7. **Do not bend tests.** Never loosen an assertion, raise a limit or add a skip to get a green run, and never rerun a
   failed CI job without fixing the cause. If a recorded output changes, say why.
8. **Leave these to the maintainer:** pushing to `main`, branch and environment rules, `v*` tags, releases, and
   production deploys.
9. **Write for a reader who was not there.** Name files, functions and tests after what they do, not after the batch,
   round or ticket they came from. Comments give reasons, briefly. Rules that span packages go to
   `docs/INTERNALS.md`. Do not commit plans, reports or handoff notes.
10. **Every changelog claim requires a witness test across every runtime it touches.** Do not add a `Fixed`, `Added`, or
    `Changed` bullet to `CHANGELOG.md` from intent alone. Before claiming a behavioral fix, grep the whole repository for
    every twin code path (pure-Go hub `internal/hub`, Cloudflare Worker `hub/src` + WASM `cmd/edgefetch-wasm`, and worker
    nodes `internal/crawl` / `internal/browser` / `internal/nodecall`) and patch every matching path together. Each
    behavioral claim must be backed by a positive witness test or golden in the same pull request that exercises the exact
    public behavior claimed (fails without the fix, passes with it) — enforced by `scripts/changelog-witness-guard.mjs` in
    CI. Before tagging a release, verify every bullet in the new `CHANGELOG.md` section line-by-line against the actual
    code, constants, and fallback paths it names.
11. **Finish the whole fix — no half-measures.**
    - **Fix the class, not the symptom:** when you find a bug on one URL, adapter, or handler, grep for every twin code
      path (`internal/hub`, `internal/crawl`, `internal/browser`, `internal/agent`, `internal/docformat`,
      `cmd/edgefetch`, `cmd/edgefetch-wasm`, `hub/src`) and sibling adapters, extract or reuse one shared helper instead
      of duplicating predicates, and patch every matching site together.
    - **Verify live output, not just mocks or HTTP 200:** any change affecting scraping, adapters, MCP directory
      discovery, browser rendering, or node telemetry must be run end-to-end against real traffic and inspected by
      reading the actual Markdown/JSON fields. If a live check shows `0` results, `"unknown"`, missing fields, or an
      unexpected fallback, stop and fix the root cause instead of explaining it away with a passing unit test.
    - **No unverified claims:** never edit a count, methodology, status, or doc claim without running the real backing
      check or sweep after the final edit and syncing every copy across `edgefetch` and `edgefetch-site`.
