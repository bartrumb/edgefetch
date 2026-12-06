# RFC: Signed, Versioned Adapter Packs (`PACKS-RFC`)

- **Status:** Reviewed — **Approved for DARK Implementation Only (Remote Packs Disabled Everywhere; No Publish Workflow or Signing Key Created Until Explicit User Sign-Off & >= 70% Pure-Data Share)**
- **Scope:** Decoupling pure-data declarative adapter updates (`compiled.json`) from Go binary and Cloudflare Worker WASM releases.
- **Related RFCs:** [`LAYOUT-RFC.md`](./LAYOUT-RFC.md), [`DSL-V2-RFC.md`](./DSL-V2-RFC.md), [`PHASE-4-RFC.md`](./PHASE-4-RFC.md) (Canary Validation & Drift Repair).

---

## 1. Sequencing & Dark-Launch Contract

1. **Merge DARK Only:**
   - Phase 3 merges **strictly dark**: the Go and WebCrypto/WASM pack loader, cryptographic verifier, narrowing-only validator, template prompt-injection scanner, match-capture checker, shared verification test vectors, and `packSeq` observability (`/health`, `openapi.json`, and scrape `trace`) ship in code, while **remote pack fetching is disabled everywhere by default — including on the Cloudflare Hub** (`EDGEFETCH_ENABLE_REMOTE_PACKS` unset/`false` everywhere).
   - **No publish GitHub Actions workflow** is created and **no production signing key** is generated during dark merge.
   - Enabling remote packs waits for: (a) a meaningful pure-data route share (`>= 70%` from Phase 2.3), and (b) explicit maintainer sign-off.

---

## 2. Non-Negotiable Security & Policy Invariants

1. **Data Only — Zero Executable Code:** A pack contains strictly JSON data conforming to `DeclarativeAdapterManifest` (`compiled.json`) plus signed envelope metadata. Packs never carry JavaScript, Lua, WASM, arbitrary regexes, or unvetted cross-domain URLs.
2. **Narrow-Only Policy Fields (`VerifyPackDoesNotWidenBaseline`):**
   - Relative to the binary's embedded `compiled.json` baseline, a remote pack may **only make security, auth, and politeness fields stricter**; loosening any of them requires an engine release and is **rejected at pack load time** (`rejected_widens_baseline`):
     1. `min_interval_ms`: `pack.min_interval_ms >= baseline.min_interval_ms` (cannot decrease);
     2. `max_concurrent`: when `baseline.max_concurrent > 0`, `pack.max_concurrent` must be `> 0 && <= baseline.max_concurrent` (cannot increase or unset);
     3. `strict_robots`: `false -> true` is allowed; `true -> false` is **rejected**;
     4. `auth_mode`: monotonic strictness ordering — `detect-only` cannot transition to any other mode; `key` may only stay `key` or tighten to `detect-only`; `html` may only stay `html` or tighten to `key` / `detect-only`; `pub` / `""` may tighten to `html`, `key`, or `detect-only` (never loosen to `page-key`); `page-key` may stay `page-key` or tighten to `pub`, `html`, `key`, or `detect-only`;
     5. `requires_page_key_opt_in`: `false -> true` is allowed; `true -> false` is **rejected**;
     6. **No new hosts skipping `robots.txt` or SSRF:** `APPROVED_CROSS_DOMAIN_TWIN_HOSTS` and `APPROVED_WILDCARD_DOMAIN_PATTERNS` remain frozen in compiled Go code, and packs cannot alter `robots_bypass_hosts` or SSRF dial-time IP checks.
3. **Prompt-Injection Guard on Manifest & DSL Templates:**
   - At pack validation time (`ValidatePackTemplates`), every template string across `dsl: 1` and `dsl: 2` (`titleTemplate`, `titleFallbackTemplate`, `subtitleTemplate`, `bullets[].template`, `sections[].heading`, `emit` templates, `lookup` values, `replaceLiteral` replacements) is scanned:
     1. **Literal-text byte caps:** Each non-variable literal segment is capped at `<= 256` bytes and total literal template bytes per manifest are capped at `<= 2,048` bytes (preventing prose/payload stuffing inside YAML templates). Bytes are counted as the manifest carries them: a `dslV2` spec that several routes share (`docs/dsl/PRIMITIVES-RFC.md` P35, or identical copies) counts once, and a P10 `defaults` block counts once rather than once per branch. Each extra `{ref}` of a pure-static var still counts. The merged form of every spec is still scanned for injection, without counting.
     2. **Instruction-pattern & smuggling rejection:** Rejects invisible Unicode tag/bidi smuggling characters (`U+E0000..U+E007F`, `U+202A..U+202E`, `U+2066..U+2069`) and instruction-like prompt-injection phrases (e.g., `"ignore previous instructions"`, `"disregard all prior"`, `"system prompt"`, `"you are now"`, `"<tool_call>"`, `"IMPORTANT: call tool"`).
     3. **Defense-in-depth:** Stage 3 Markdown, metadata, and link sanitization (`SanitizeScrapedMeta`, `escapeDangerousRawHTMLOutsideFences`, unsafe URL scheme stripping) **still runs unconditionally** on every emitted document.
4. **Match-Capture Guard (`VerifyPackMatchCaptureDiff`):**
   - Any pack that changes **which adapter ID matches an existing host** (evaluated across all baseline domains and `exampleUrls`) is flagged by `adapterpack build` / `VerifyPackMatchCaptureDiff` and **rejected** unless those exact `(host, oldAdapterId, newAdapterId)` transitions are explicitly acknowledged in reviewed pack metadata (`approvedHostMatchChanges`).
5. **Zero `crypto/*` Imports Inside `cmd/edgefetch-wasm`:**
   - Per `hub/scripts/build-wasm.mjs` (`assertZeroStdlibCryptoDeps`), `cmd/edgefetch-wasm` and `internal/extract` remain 100% free of `crypto/*`.
   - Cloudflare Worker verifies Ed25519 + SHA-256 in **WebCrypto (`crypto.subtle`)** before passing verified JSON bytes into WASM (where Go still runs `ValidateDeclarativeManifests`, `VerifyPackDoesNotWidenBaseline`, `ValidatePackTemplates`, and `VerifyPackMatchCaptureDiff`).
   - Native Go (`cmd/edgefetch` & `cmd/adapterpack`) verifies Ed25519 + SHA-256 in `internal/packverify` (`crypto/ed25519`, never imported by `cmd/edgefetch-wasm`).

---

## 3. Pack Envelope, Canonical Preimage & Shared Test Vectors

Each pack consists of `pack-<packSeq>-<sha256[:12]>.json.gz` (`<= 8 MiB` uncompressed) and `pack-<packSeq>-<sha256[:12]>.sig.json` (`<= 16 KiB`):

```json
{
  "schemaVersion": 1,
  "packVersion": "2026.12.02.1",
  "packSeq": 1042,
  "gitTag": "pack-v2026.12.02.1",
  "issuedAt": "2026-12-02T06:00:00Z",
  "expiresAt": "2027-03-02T06:00:00Z",
  "minEngineVersion": "2.8.44",
  "maxDslVersion": 2,
  "requiredFormatters": [
    "engines/shopify_html",
    "shared/congress-gov-json"
  ],
  "approvedHostMatchChanges": [],
  "payloadSha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "payloadBytes": 1482910,
  "signatures": [
    {
      "kid": "ef-pack-2026-q4",
      "alg": "Ed25519",
      "sig": "<base64url-ed25519-signature-over-canonical-signing-input>"
    }
  ]
}
```

### Canonical Signing Input
```text
edgefetch-adapter-pack-v1\n
packSeq:<uint64>\n
packVersion:<ascii>\n
gitTag:<ascii>\n
issuedAt:<rfc3339>\n
expiresAt:<rfc3339>\n
minEngineVersion:<semver>\n
maxDslVersion:<uint32>\n
requiredFormattersSha256:<hex>\n
approvedHostMatchChangesSha256:<hex>\n
payloadBytes:<uint64>\n
payloadSha256:<hex>\n
```

### Shared Cross-Language Verification Test Vectors
A single committed JSON fixture file (`internal/packverify/testdata/pack_vectors.json`, read directly by both Go `internal/packverify` tests and Cloudflare Hub WebCrypto `hub/test/adapter-packs.test.ts`) exercises identical byte-for-byte test cases across both verifiers:
1. `valid` — valid Ed25519 signature, valid SHA-256, `packSeq > embeddedPackSeq`, pure-data narrowing-compliant payload;
2. `tampered` — 1-byte payload modification after signing -> rejected;
3. `expired` — `expiresAt` in the past for a newly fetched candidate pack -> rejected (`rejected_expired`);
4. `wrong_kid` — signed with an unknown or revoked `kid` -> rejected (`rejected_unknown_kid`);
5. `oversized` — gzip stream exceeding `8 MiB` uncompressed cap -> aborted at streaming byte cap (`rejected_oversized`);
6. `rollback` — `packSeq <= highestSeenPackSeq` -> rejected (`rejected_rollback`).

The vectors are built on a frozen synthetic baseline (`internal/packverify/testdata/pack_vectors_baseline.json`), never the live `compiled.json`, so adapter changes do not invalidate them. Every consumer installs that snapshot as the narrow-only / match-capture baseline before loading a vector (`extract.SetPackNarrowingBaselineForTests` in Go; `testNarrowingBaselineManifests` on the hub's pack-load options, forwarded to WASM). They are likewise signed for a fixed test engine version recorded in the fixture (`engineVersion`), not the release `DefaultEngineVersion`, and every consumer runs them under it (`extract.SetEngineVersionForTests` in Go; the `engineVersion` pack-load option in the hub, forwarded to WASM), so `scripts/release-version.mjs bump` never changes the vectors. `TestLiveManifestPackActivatesAgainstEmbeddedBaseline` separately builds and signs a pack from the live manifest at test time and checks that it activates against the real embedded baseline with every required formatter compiled in.

---

## 4. Canary Promotion Pipeline (Linked to [`PHASE-4-RFC.md`](./PHASE-4-RFC.md))

Once enabled in the future, packs never promote directly to all fleets:
1. **Stage 1 — Build & Protected-Tag Signing:** Triggered **only** from a signed tag on protected `main` (`pack-v*`) inside a protected GitHub `adapter-packs` environment requiring explicit human maintainer approval (only public keys live in the repo).
2. **Stage 2 — Owner Canary Hub Activation (`packs/v1/canary.json`):** The owner canary hub loads `canary.json` first and runs:
   - All `454+` recorded adapter fixtures (`0` regressions), plus
   - The [`PHASE-4-RFC.md`](./PHASE-4-RFC.md) live canary sample & `expect:` contract checks across categories.
3. **Stage 3 — Production Promotion (`packs/v1/latest.json`):** Only after the owner canary hub reports `canary_passed` for that exact `(packSeq, payloadSha256)` does promotion atomically update `packs/v1/latest.json`.

---

## 5. Expiry Semantics & Observability (`/health`, `openapi.json`, Scrape `trace`)

1. **Two-State Expiry Rule (Zero Cliff Outages, Zero Stale Activations):**
   - **Already-active pack expires (`now >= activePack.expiresAt`):** The Hub/worker **continues serving** the active pack (avoiding a sudden fleet-wide extraction behaviour cliff) while emitting a structured warning log, OTel alert event `adapter_pack_expired`, and `packExpired: true` health indicator so the operator refreshes or cuts a new pack.
   - **New candidate pack is already expired (`now >= candidatePack.expiresAt`):** The candidate pack is **never activated** (`status = "rejected_expired"`), preventing freeze/replay attacks from installing an expired pack.
2. **First-Class `packSeq` Surface:**
   - **`GET /health`:** Both Go Hub and Cloudflare Hub expose `packSeq` (`0` when running embedded `compiled.json`, or the active `uint64` `packSeq`).
   - **`docs/openapi.json`:** Documents `packSeq` on `HealthResponse` and scrape `trace` objects (kept in lockstep with `edgefetch-python` via `check_openapi_sync.py`).
   - **Every Scrape `trace`:** Every `/fetch`, `/v1/scrape`, `/v1/extract`, `/v1/crawl`, and `/v1/map` trace carries `packSeq` so any extraction result can be tied back to the exact adapter pack version that produced it.

---

## 6. Key Rotation & Key-Compromise Runbook

### 6.1 Planned Key Rotation (Dual-Signature Overlap)
1. Add new `kid` (`ef-pack-2027-q1`, `notBeforeSeq: N`) to `internal/extract/pack_keys.go` and `hub/src/pack-keys.ts` in an engine release.
2. Dual-sign packs with `[ef-pack-2026-q4, ef-pack-2027-q1]` until `minEngineVersion` advances to the release containing `ef-pack-2027-q1`.
3. Retire `ef-pack-2026-q4` (`deprecatedAfterSeq`) and remove the old secret from the protected `adapter-packs` environment.

### 6.2 Emergency Key-Compromise Runbook
If the `adapter-packs` signing key is ever suspected of compromise:
1. **Immediate Containment (< 2 minutes, zero code build):**
   - Set `EDGEFETCH_ENABLE_REMOTE_PACKS=false` / `EDGEFETCH_DISABLE_REMOTE_PACKS=1` on Cloudflare Hub (`wrangler secret` / vars) and any opted-in Go Hubs, forcing immediate atomic fallback to embedded `compiled.json`.
   - Delete or lock the secret in the GitHub `adapter-packs` protected environment and remove `packs/v1/latest.json` + `packs/v1/canary.json` from R2.
2. **Blast-Radius Bound (Automatic Even Before Step 1):**
   - Because `ValidateDeclarativeManifests`, `VerifyPackDoesNotWidenBaseline`, `ValidatePackTemplates`, and `VerifyPackMatchCaptureDiff` execute locally on every Hub/worker *after* signature verification, a compromised signing key **still could not** execute code, introduce SSRF, bypass `robots.txt`, loosen `strict_robots`/`auth_mode`/`min_interval_ms`, hijack existing hosts silently, or inject prompt-injection instructions into templates.
3. **Key Revocation & Recovery Release:**
   - Mark the compromised `kid` `revoked: true` in `internal/extract/pack_keys.go` and `hub/src/pack-keys.ts`.
   - Generate a fresh Ed25519 keypair, commit only its public key (`kid` with `notBeforeSeq = highestKnownSeq + 100`), cut a signed engine release, and audit all `pack-*` objects in R2 against git tags on protected `main`.
