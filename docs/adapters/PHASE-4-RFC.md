# RFC: Phase 4 — Self-Healing Adapter Canary, Issue-Bot Validation & Contract Assertions (`PHASE-4-RFC`)

- **Status:** Architecture Plan (Post-Phase 3 Roadmap)
- **Prerequisites:**
  - **Phase 1:** Unified per-adapter directories (`internal/extract/adapters/<category>/<id>/`), explicit `formatters:`, generated `README.md`, and deduplicated shared formatters (`LAYOUT-RFC.md`).
  - **Phase 2:** Versioned 3-stage cross-compatible `dsl: 2` engine (`internal/extract/dsl/`) with >= 70% of routes as pure data and `adapter:dev` / WASM playground (`DSL-V2-RFC.md`).
  - **Phase 3:** Ed25519-signed, versioned R2 adapter packs (`PACKS-RFC.md`) decoupling pure-data manifest rollouts from Go/WASM releases.

---

## 1. Why Phase 4 Exists

Phases 1–3 solve **visibility**, **expressiveness (`dsl: 2`)**, and **zero-rebuild delivery (signed R2 packs)**. Once >= 70%–95% of EdgeFetch's `1,120` routes are pure bounded YAML data shipped via signed packs, the remaining operational bottleneck shifts from *engine engineering* to **long-tail upstream site drift and contributor intake**:

1. **Silent Partial Drift:** Upstream sites rename CSS classes, move Next.js hydration keys, or reshape JSON fields. Today's read-only canary (`edgefetch.dev/adapters/status/`) catches total HTTP/empty-output failures, yet subtle partial regressions (e.g., `records[0].price` dropping to empty while prose still renders) can slip past coarse liveness checks, and every fix still waits on manual YAML editing.
2. **External Contributor Friction (`VOUCHED.td`):** Outside contributors cannot open code PRs without an invite (`.github/VOUCHED.td`) and instead attach YAML manifests to GitHub Issues (`CONTRIBUTING.md`), requiring manual maintainer copy-paste to verify schema, PSL domain guards, and bulkhead linear-time bounds.
3. **Gap-Radar Prioritization:** Operators see which high-volume public domains fall back to headless Chromium or generic HTML extraction (`/v1/hosts/gaps`), without an automated pipeline turning top `robots.txt`-permitted candidates into tested `dsl: 2` manifests.

Because `dsl: 2` manifests contain **zero executable code**, Phase 4 can automate validation, contract checking, and draft repair PRs **without ever expanding EdgeFetch's Ring 1 trust surface**.

---

## 2. Pillar 1 — Declarative Output Contracts (`expect:` Assertions)

Extend `adapter.yaml` (`dsl: 2`) with an optional, purely declarative `expect:` contract per route (checked both offline in `npm run adapter:test` against `fixtures/*.json` and live in the read-only daily canary):

```yaml
expect:
  minTitleChars: 5
  minMarkdownWords: 40
  requiredBullets: [Version, License]
  minRecords: 1
  requiredRecordFields: [title, url, price]
  forbidSubstrings:
    - "Just a moment..."
    - "Enable JavaScript and cookies"
    - "undefined"
```

### Invariants
- **Zero runtime overhead on production scrapes** unless `opts.VerifyContract` is enabled (used by `adapter:test`, `adapter:dev`, and the daily canary). On production traffic, if a `dsl: 2` route violates `requireVars`, it continues to fail open cleanly to standard HTML extraction as today.
- **Distinguishes `upstream_changed` from `upstream_down`:** When HTTP status is `200` and `CheckNegativeHTMLShell` is false, yet `expect.requiredRecordFields` fails, the canary classifies the adapter specifically as `schema_drift` (eligible for automated `dsl: 2` repair drafting) rather than transient network flakiness.

---

## 3. Pillar 2 — Closed-Loop Canary Drift Repair -> Signed Pack Promotion

When the daily read-only canary detects `schema_drift` or `empty_output` on a **pure-data (`dsl: 1` / `dsl: 2`) adapter** for 2 consecutive runs:

```mermaid
flowchart LR
  C["Daily Read-Only Canary<br/>(2x consecutive schema_drift)"] --> R["Polite Recorder<br/>(robots.txt + Content-Signal check)"]
  R --> S["Zero-Secret Isolated Sandbox<br/>(Draft updated adapter.yaml in dsl: 2)"]
  S --> G["Deterministic Gatekeeper<br/>(compile-manifests + expect + 50ms fuzz + H7/M2)"]
  G --> P["Auto-Open Data-Only PR<br/>(YAML + fixture + Markdown/Records diff)"]
  P --> M["Maintainer 1-Click Review & Merge"]
  M --> K["CI Signs Pack (packSeq + 1) -> R2<br/>(Fleet heals in < 5 min, zero Go release)"]
```

### Strict Security Boundaries on Auto-Repair
1. **Data-Only Scope (Hard Gate):** Automated repair workflows may ONLY modify `internal/extract/adapters/<cat>/<id>/adapter.yaml`, `README.md`, and `fixtures/*.json`. Any diff touching `.go`, `.ts`, `.mjs`, `.yml` workflows, `APPROVED_WILDCARD_DOMAIN_PATTERNS`, or `APPROVED_CROSS_DOMAIN_TWIN_HOSTS` is rejected immediately by CI path-guard rules.
2. **No Autonomous Production Push:** Synthesized repairs **never** self-merge or self-sign a pack. Every repair opens a standard GitHub PR displaying:
   - Exact YAML diff;
   - Side-by-side Markdown & `Records[]` diff on the old and newly recorded fixtures;
   - `robots.txt` + `Content-Signal` verification log;
   - Bulkhead `100 KB` linear-time latency (`< 50 ms`).
   A human maintainer reviews and merges the YAML PR, which triggers the Phase 3 protected `adapter-packs` workflow to sign and publish `packSeq + 1`.
3. **Immutable Domain Claim Lock:** During auto-repair of an existing adapter `<id>`, `domains:` and twin registrable host claims are **frozen** (`diff(old.domains, new.domains) == ∅`) so an upstream redirect or compromised page can never coax a repair bot into claiming a new domain.

---

## 4. Pillar 3 — Safe Issue-Bot Validator for External Contributors

Because code PRs require vouching via `.github/VOUCHED.td`, external contributors submit pure-data `adapter.yaml` proposals via GitHub Issues (`adapter-proposal` template). Phase 4 adds a **zero-secret, read-only `issue-adapter-validate.yml` workflow**:

1. Triggered only when a maintainer applies the `validate-adapter` label (preventing unthrottled Actions abuse, with zero repository secrets exposed to the job).
2. Extracts the fenced `yaml` manifest block from the issue body inside an isolated container with **outbound network disabled during compilation & fuzzing**:
   - Runs `compile-manifests.mjs` schema, ASCII-key, PSL wildcard, and cross-manifest domain-collision checks against `main`;
   - Ensures `formatters:` is empty (external issue submissions must be **100% pure-data `dsl: 2`**, zero Go hooks);
   - Runs the `1,179`-case linear-time bulkhead fuzzer (`< 50 ms` per payload) via `edgefetch-core.wasm`.
3. Optionally (in a separate polite step gated by maintainer label `record-preview`), runs `adapter:test <id> <exampleUrl>` (`robots.txt` + `Content-Signal` + SSRF-guarded) and posts a formatted comment showing the extracted Markdown preview, structured `Records[]`, and pass/fail scorecard — letting maintainers promote vetted community pure-data adapters into a signed PR in one command.

---

## 5. Pillar 4 — Gap-Radar Intake Queue

Connect the Hub's read-only gap radar (`/v1/hosts/gaps` — domains with high browser-fallback or generic-extraction rates and no registered adapter) to an offline maintainer report (`npm run adapter:gaps`):

1. Filters out hosts whose `/robots.txt` disallows crawling, emits `Content-Signal: ai-input=no`, or requires authentication/paid keys (`ADAPTER-AGENT-PROMPT.md` Step 1–2).
2. Probes whether the host matches an existing **universal engine** (`shopify`, `woocommerce`, `schema.org`, `nextjs` hydration, `zendesk`, `greenhouse`, etc.) or exposes a clean public JSON/RSS/HTML structure expressible in `dsl: 2`.
3. Outputs a ranked backlog table (`docs/adapters/GAP-BACKLOG.md` or GitHub Issue digest) so adapter authoring effort focuses strictly on the highest-impact public domains.

---

## 6. Rollout & Gating Summary

| Step | Scope | Risk Surface | Gate |
|---|---|---|---|
| **4.1** | `expect:` route assertions in `dsl: 2` + `adapter:test` + daily canary | Pure read-only validation | Zero production path overhead; `adapter:check` schema validation |
| **4.2** | Maintainer-labeled `validate-adapter` Issue Bot (pure-data `dsl: 2` only) | Zero secrets; offline compile + fuzz | Rejects any Go `formatters:`, wildcards, or cross-domain twins |
| **4.3** | Canary `schema_drift` -> Data-only YAML repair PR drafter | Writes PR branch only; frozen `domains:` | Human review required before merge -> Phase 3 signed R2 pack |
| **4.4** | `adapter:gaps` prioritized pure-data candidate report | Local/CI read-only report | Strict `robots.txt` + `Content-Signal` pre-check |
