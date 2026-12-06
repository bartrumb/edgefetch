# Declarative Site Adapters (`internal/extract/adapters/` & `internal/extract/manifests/`)

EdgeFetch includes **`491` open-source (`MIT`) site, commerce, open-data, and ATS adapters** (`1,120` routes) across 7 categories (`developer`, `genai`, `jobs`, `finance`, `public-records`, `research-health`, `commerce-social`), aligned with EdgeFetch's license split: *open-source worker, SDKs, and adapters (`MIT`), fair-source hub (`FSL-1.1`, `MIT` after two years)*.

New adapters live in [`internal/extract/adapters/<category>/<id>/`](../internal/extract/adapters) (`adapter.yaml`, generated `README.md`, and co-located `fixtures/*.json`), coexisting seamlessly with legacy manifests in [`internal/extract/manifests/*.yaml`](../internal/extract/manifests) while Phase 1.5 migrates existing files by category. `npm run adapter:compile` ([`hub/scripts/compile-manifests.mjs`](../hub/scripts/compile-manifests.mjs)) compiles both into the single deterministic `internal/extract/manifests/compiled.json` embedded by both the TypeScript Hub (`edgefetch-core.wasm`) and the standalone Go binary (`//go:embed manifests/compiled.json`).

---

## 10-Minute Quick Start

1. **Check whether an adapter or universal engine already handles the URL:**
   ```bash
   ./edgefetch adapter-where https://rubygems.org/gems/rails
   # or from hub/:
   npm --prefix hub run adapter:where -- https://rubygems.org/gems/rails
   ```

2. **Scaffold a new pure-data `dsl: 2` adapter + co-located fixture + `README.md`:**
   ```bash
   cd hub
   npm run adapter:new developer/my-registry          # Pre-fetch JSON/XML/CSV twin (default)
   npm run adapter:new jobs/my-board --html           # Post-fetch HTML CSS-selector / JSON-LD route
   ```
   This creates `internal/extract/adapters/<category>/<id>/adapter.yaml` wired to [`docs/adapters/adapter.schema.json`](adapters/adapter.schema.json) for instant VS Code / `yaml-language-server` autocomplete and inline diagnostics:
   ```yaml
   # yaml-language-server: $schema=../../../../../docs/adapters/adapter.schema.json
   id: my-registry
   name: My Registry
   category: developer
   dsl: 2
   description: Upgrades my-registry package pages to their public JSON metadata API.
   domains:
     - registry.example.org
   exampleUrls:
     - https://registry.example.org/pkg/edgefetch

   match:
     exactSegments: true
     pathSegments:
       - pkg
       - param: pkg
         charset: pkg
         minLen: 1
         maxLen: 80

   twin:
     fetchUrl: https://registry.example.org/api/v1/packages/{pkg}.json
     kind: json
     accept: application/json

   dslV2:
     guard:
       rejectJsonError: true
       requireFields: [name]
     source:
       kind: json
     vars:
       name:
         paths: [name]
       version:
         paths: [latest_version, version]
       downloads:
         paths: [downloads]
         steps:
           - op: formatNumber
             number:
               compact: true
               decimals: 1
       summary:
         paths: [description, summary]
         trim: true
     emit:
       titleTemplate: "{name} {version}"
       titleWhenVar: version
       titleFallbackTemplate: "{name}"
       descriptionVar: summary
       introVar: summary
       bullets:
         - label: Install
           template: "`my-pkg add {name}`"
         - label: Downloads
           template: "{downloads}"
           whenVar: downloads
   ```

3. **Compile, polite live-record (`robots.txt`-checked), and run the bulkhead fuzzer:**
   ```bash
   cd hub
   npm run adapter:compile
   npm run adapter:test -- my-registry https://registry.example.org/pkg/edgefetch --record
   npm run adapter:check
   ```
   Compiling rewrites generated files (`compiled.json`, the schema, adapter READMEs and the inventory). Commit only your `adapter.yaml` and fixtures: CI regenerates the rest, and the maintainer lands fresh copies on main through a `chore/regen-<sha>` pull request, so adapter pull requests don't conflict with each other. See [Generated files](#generated-files).

---

## 1. Two Honest Adapter Tiers & Ring 1 Security Guarantees

Site adapters sit in **Ring 1** of EdgeFetch's security model (see **[docs/SECURITY-LOG.md](SECURITY-LOG.md)**, **[docs/adapters/LAYOUT-RFC.md](adapters/LAYOUT-RFC.md)**, and **[docs/adapters/DSL-V2-RFC.md](adapters/DSL-V2-RFC.md)**). Neither tier ever executes user-supplied scripting (`eval`, `Function`, QuickJS, Lua, or external plugins):

1. **Tier 1 — Pure Data (`YAML DSL v1` & `DSL v2`):**
   - Pure declarative data compiled into `compiled.json` and executed by the bounded Go engine (`internal/extract/dsl` for `dsl: 2`, `internal/extract/declarative*.go` for `dsl: 1`).
   - Enforces hard compile-time and runtime resource caps (`<= 4 MiB` JSON / `<= 2 MiB` HTML & CSV, `<= 16` pipeline steps per variable, `<= 2,000` collection rows, linear-time RE2 NFAs only, zero network access inside formatters, and fail-closed Markdown/URL sanitization).
   - **Built-in Go-backed adapters are moving to this tier.** [docs/adapters/MIGRATION.md](adapters/MIGRATION.md) covers why it is better for contributors (YAML instead of Go, a hot-reload edit loop, one spec for the Go binary, Worker and Hub), the byte-identical migration recipe, and the "extend an existing primitive first" design rule.
2. **Tier 2 — Compiled-In Go Formatters & Universal Engines (Route-Level `uses:`):**
   - When an upstream source genuinely requires procedural parsing (e.g. stateful recursive AST walks, binary/custom wire formats, or universal engines), the route declares its compiled-in Go entry point directly via `uses:` (`shared/<pkg>`, `engines/<pkg>`, `self/<fn>` with required `justification:`, or transitional `legacy/<mode>`).
   - `uses:` is the **single source of truth** on a route (mutually exclusive with `extract`, `dslV2`, and HTML `mode`). Every Go entry point is AST-inventoried by `go run ./cmd/adapterinv` in **[docs/adapters/INVENTORY.md](adapters/INVENTORY.md)** with its Go file and expressibility classification (line spans and LOC are left out of the committed file so unrelated Go edits do not churn it; `go run ./cmd/adapterinv` also writes them to the git-ignored `docs/adapters/INVENTORY.full.{json,md}`, and adapter READMEs get their `file#L<start>-L<end>` links from `go run ./cmd/adapterinv --spans-json`).
3. **Schema-Checked Compiler with Exact `line:col` + Typo Hints (`compile-manifests.mjs`):**
   - `npm run adapter:compile` validates every manifest under strict YAML 1.2 Core rules (`maxAliasCount: 0, merge: false, uniqueKeys: true`), emits exact `file:line:col` errors with bounded Levenshtein `"did you mean ...?"` suggestions, and regenerates [`docs/adapters/adapter.schema.json`](adapters/adapter.schema.json) plus per-adapter `README.md` files.
   - Duplicate manifest `id`s, cross-manifest domain collisions, and Public Suffix List (PSL) broad wildcards (`*`, `*.com`, `*.co.uk`) are rejected at compile time; all resolved `fetchUrl` targets must be public `https://:443` URLs.
4. **Keyless, Polite & `robots.txt`-Checked:**
   - Built-in adapters target keyless public APIs, feeds, registries, and structured HTML pages — never paid B2B API keys or undocumented private endpoints.
   - `robots.txt` and `Content-Signal: ai-input` are verified on every hop; when `/api` is disallowed by `robots.txt`, adapters use declarative `htmlRoutes` over `robots.txt`-permitted public HTML instead of `twin`.
   - Live adapter health is checked daily by a read-only canary at **[`edgefetch.dev/adapters/status/`](https://edgefetch.dev/adapters/status/)**.
   - **Contributor policy:** Broken-adapter reports and new adapter requests are welcome via GitHub Issues; code PRs require maintainer invitation via [`.github/VOUCHED.td`](../.github/VOUCHED.td) (`Inbound = MIT + DCO`, `git commit -s`).

---

## 2. Inspecting Routing & Formatter Ownership (`adapter-where`)

Use `edgefetch adapter-where` (or `npm --prefix hub run adapter:where --`) to inspect any URL, adapter ID, formatter mode, or Go function name:

```bash
# Trace candidate host/wildcard/universal evaluation, winning twin fetchUrl, HTML fallback chain & Go file:line:
./edgefetch adapter-where https://www.congress.gov/bill/118th-congress/house-bill/50

# Look up all adapters and Go file:line locations for an adapter ID, mode name, or Go function:
./edgefetch adapter-where rubygems
./edgefetch adapter-where congress_gov_json
./edgefetch adapter-where --json FormatBigCartelJSON
```

---

## 3. Authoring Reference (`dsl: 2` HTML & Twin Routes)

To have a coding agent write and test an adapter end-to-end, use [ADAPTER-AGENT-PROMPT.md](ADAPTER-AGENT-PROMPT.md). Full Stage 1 / Stage 2 / Stage 3 operator specs live in [docs/adapters/DSL-V2-RFC.md](adapters/DSL-V2-RFC.md) and [docs/adapters/adapter.schema.json](adapters/adapter.schema.json).

### Post-Fetch HTML Route (`mode: dsl_v2`)

```yaml
# yaml-language-server: $schema=../../../../../docs/adapters/adapter.schema.json
id: my-board
name: My Job Board
category: jobs
dsl: 2
description: Extracts structured job postings using bounded DSL v2 CSS selectors and Schema.org JSON-LD.
domains:
  - jobs.example.org
exampleUrls:
  - https://jobs.example.org/listings/senior-systems-engineer

htmlRoutes:
  - id: my-board
    match:
      minSegments: 2
      pathPrefix: /listings
    mode: dsl_v2
    dslV2:
      guard:
        rejectNegativeShell: true
        requireVars: [title]
      source:
        kind: html
        html:
          jsonLdTypes: [JobPosting]
      vars:
        title:
          jsonLdPaths: [title, name]
          cssText: [h1]
          trim: true
        location:
          jsonLdPaths: [jobLocation.address.addressLocality]
          cssText: [".job-location"]
          trim: true
        body:
          cssHtmlToMd: ["article", "main", ".job-description"]
      emit:
        titleTemplate: "{title}"
        bullets:
          - label: Location
            template: "{location}"
            whenVar: location
        bodyVar: body
```

---

## 4. Compile, Inventory & Bulkhead Fuzz Commands

### Generated files

`bash scripts/generate.sh --list` names the generated files: `compiled.json(.gz)`, the search-provider `compiled.json`, `adapter.schema.json`, `INVENTORY.{json,md}` and every adapter `README.md`. Pull requests must not change them; the *Generated Files Guard* check fails if they do. CI runs `bash scripts/generate.sh` (compile and inventory to a fixed point) before testing. Fresh copies reach main only through a regen pull request: after each push to main the *Report stale generated files* workflow regenerates and, if anything changed, prints the files and a warning; the maintainer then runs `bash scripts/regen-pr.sh`, which regenerates in a temporary worktree at `origin/main`, commits only the generated pathspecs on a new `chore/regen-<short sha>` branch and opens a pull request (or prints the number of an already-open one). The guard admits only `chore/regen-` branches opened by the maintainer, and on those the *Go* job checks that regenerating changes nothing, so a regen pull request carries exactly the fresh output. (A bot cannot do this: the main ruleset rejects direct pushes, and pull requests opened with `GITHUB_TOKEN` start no checks.) Run `bash scripts/generate.sh` locally to test, then drop the results before committing:

```bash
git fetch origin main && git restore --source=origin/main --staged --worktree -- $(bash scripts/generate.sh --list)
```

```bash
# Regenerate or verify AST Go entry-point inventory (docs/adapters/INVENTORY.{json,md}):
go run ./cmd/adapterinv
go run ./cmd/adapterinv --check

# Compile & validate all manifests + docs/adapters/adapter.schema.json + per-adapter README.md files:
npm --prefix hub run adapter:compile
npm --prefix hub run adapter:check

# Run schema validation + fixture checks + >100 KB linear-time (< 50ms/case) bulkhead fuzzer across all 491 adapters:
npm --prefix hub run adapter:test
```
