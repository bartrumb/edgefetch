# RFC: Signed, Versioned Adapter Packs (`PACKS-RFC`)

- **Status:** Paused — **Updated with Mandatory Security Review Invariants (Do Not Implement Before Explicit User Approval)**
- **Scope:** Decoupling pure-data declarative adapter updates (`compiled.json`) from Go binary and Cloudflare Worker WASM releases.
- **Prerequisites:** Completion of Phase 1 (route-level `uses:` & unified layout), Phase 2 (`dsl: 2` migration, >= 70% pure-data route share), and explicit user sign-off on this updated RFC.

---

## 1. Motivation & Goal

Today, `internal/extract/manifests/compiled.json` is embedded at compile time into both:
1. Native Go binaries (`cmd/edgefetch` worker nodes, standalone Go Hub, HAOS add-on) via `//go:embed manifests/compiled.json`, and
2. The Cloudflare Hub Worker bundle (`hub/src/edgefetch-core.wasm` + `hub/src/generated/compiled.json`).

Fixing a single broken CSS selector or JSON dot-path in a pure-data YAML manifest currently requires cutting a signed Go release, rebuilding multi-arch container images and `edgefetch-core.wasm`, and redeploying both the Hub and remote worker fleet.

Once Phase 2 converts >= 70% of routes to pure data (`dsl: 1` / `dsl: 2`), **Signed Adapter Packs** allow EdgeFetch Hubs and worker nodes to load verified pure-data manifest updates from object storage (Cloudflare R2 or an operator mirror) — **without rebuilding Go, recompiling WASM, widening any network/politeness trust boundary, or storing any signing private key in CI or the repository**, while falling back cleanly to the compiled-in `compiled.json` whenever remote storage is unreachable or incompatible.

---

## 2. Non-Negotiable Security & Architecture Invariants

1. **Data Only — Zero Executable Code:** A pack contains strictly JSON data conforming to `DeclarativeAdapterManifest` (`compiled.json`) plus signed envelope metadata. Packs never carry JavaScript, Lua, WASM, arbitrary regexes, or unvetted cross-domain URLs.
2. **Offline Signing Key Only (Zero Private Keys in CI or Repo):**
   - The pack-signing `Ed25519` private key is held **strictly offline** by the maintainer (hardware security key / air-gapped signing tool).
   - **Never** store a pack-signing private key in the git repository, GitHub Actions secrets/environments, Cloudflare Worker secrets, or Hub/worker nodes.
   - CI may build deterministic unsigned `.json.gz` candidates and verify existing signed packs using the **public key ring** baked into source code, while signing itself runs exclusively offline (`edgefetch-pack sign`) before uploading `.json.gz` + `.sig.json`.
3. **Packs Can Only Narrow Behaviour (Never Widen Robots, SSRF, or Politeness Rules):**
   - **SSRF & Network Restrictions Are Immutable:** Remote packs go through the exact same dial-time public-IP checks, DNS-rebinding guards, redirect IP checks, and `ValidateDeclarativeManifests` `H7` same-registrable-domain rules as compiled-in manifests. A pack **cannot** add entries to `APPROVED_CROSS_DOMAIN_TWIN_HOSTS` or `APPROVED_WILDCARD_DOMAIN_PATTERNS` (both lists remain frozen in compiled Go code).
   - **No New Hosts Skipping `robots.txt`:** Packs **cannot** grant `robots.txt` exemptions or modify `robots_bypass_hosts`. Every fetched URL and twin URL in a remote pack remains unconditionally subject to RFC 9309 `robots.txt` and `Content-Signal` enforcement.
   - **Monotonic Narrowing Against Embedded Baseline (`VerifyPackDoesNotWidenBaseline`):** Before activating any remote pack, the runtime compares each adapter against the binary's embedded `compiled.json` baseline and **rejects** the pack if any manifest attempts to:
     1. Change `strict_robots` from `true` to `false` (`strict_robots` may only stay unchanged or tighten `false -> true`);
     2. Decrease `min_interval_ms` below the embedded manifest's `min_interval_ms` floor;
     3. Increase `max_concurrent` above the embedded manifest's `max_concurrent` cap (when set);
     4. Increase `max_cache_ttl_ms` above the embedded manifest's `max_cache_ttl_ms` cap (when set);
     5. Expand an embedded adapter's `domains` from specific hostnames to a wildcard pattern, or claim a registrable domain owned by a `detect-only` embedded manifest (`auth_mode: detect-only` cannot be downgraded to an active crawler mode by a remote pack).
4. **Full Compiler-Equivalent Runtime Validation Before Activation:** Even with a valid offline cryptographic signature, every recipient runs `ValidateDeclarativeManifests` (strict ASCII keys, `DisallowUnknownFields`, PSL wildcard checks, frozen `APPROVED_WILDCARD_DOMAIN_PATTERNS` & `APPROVED_CROSS_DOMAIN_TWIN_HOSTS`, linear-time regex validation, and `VerifyPackDoesNotWidenBaseline`) before swapping the active registry pointer.
5. **Zero `crypto/*` Imports Inside `cmd/edgefetch-wasm`:** Per `hub/scripts/build-wasm.mjs` (`assertZeroStdlibCryptoDeps`), Go 1.26+ stdlib `crypto/*` pulls in `crypto/internal/fips140/drbg` (~32 MiB static BSS), which would breach the **12 MiB WASM startup memory budget**. Therefore:
   - **Cloudflare Hub Worker** verifies Ed25519 signatures and SHA-256 digests in **WebCrypto (`crypto.subtle.verify('Ed25519', ...)`)** in thin Worker glue before passing verified JSON bytes into WASM (where Go still runs `ValidateDeclarativeManifests` + `VerifyPackDoesNotWidenBaseline`).
   - **Native Go (`cmd/edgefetch` Hub & worker nodes)** verifies the identical Ed25519 signature and SHA-256 digest in Go (`crypto/ed25519`, outside WASM).
6. **Fail-Open to Built-In Embedded Pack:** Every binary and WASM module continues to embed a baseline `compiled.json`. Any network error, signature mismatch, unsupported `minEngineVersion`, missing Go formatter reference, baseline-widening violation, or validation error logs a structured warning and keeps the current (or embedded) pack active with zero downtime.

---

## 3. Pack Format & Envelope Specification

Each published pack consists of two immutable objects in R2 (plus an atomic pointer manifest `packs/v1/latest.json`):

- `packs/v1/pack-<packSeq>-<sha256[:12]>.json.gz` — canonical deterministic `compiled.json` compressed with gzip (bounded to `<= 8 MiB` uncompressed).
- `packs/v1/pack-<packSeq>-<sha256[:12]>.sig.json` — detached offline-signed envelope (`<= 16 KiB`):

```json
{
  "schemaVersion": 1,
  "packVersion": "2026.12.01.1",
  "packSeq": 1042,
  "issuedAt": "2026-12-01T20:00:00Z",
  "expiresAt": "2027-03-01T20:00:00Z",
  "minEngineVersion": "2.9.0",
  "maxDslVersion": 2,
  "requiredFormatters": [
    "engines/shopify_html",
    "shared/congress-gov-json"
  ],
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
To avoid JSON canonicalization ambiguity across Go and TypeScript, the offline Ed25519 signature is computed over a fixed line-delimited ASCII preimage with domain separation:

```text
edgefetch-adapter-pack-v1\n
packSeq:<uint64>\n
packVersion:<ascii>\n
issuedAt:<rfc3339>\n
expiresAt:<rfc3339>\n
minEngineVersion:<semver>\n
maxDslVersion:<uint32>\n
requiredFormattersSha256:<hex>\n
payloadBytes:<uint64>\n
payloadSha256:<hex>\n
```

---

## 4. Threat Model & Mitigations

| Threat | Attack Vector | Mitigation |
|---|---|---|
| **Compromised CI / GitHub Actions** | Attacker compromises a CI workflow and tries to mint a malicious pack. | **Zero signing keys in CI.** The offline Ed25519 private key never touches GitHub Actions, Worker secrets, or build servers; CI only holds public keys for `pack verify`. |
| **Compromised R2 bucket or CDN MITM** | Attacker overwrites `latest.json` or `.json.gz` in R2 to redirect `twin.fetchUrl` (`SSRF`) or weaken `robots.txt` / politeness. | 1. Offline Ed25519 signature verification against pinned public keys baked into the signed Go/Worker binary.<br>2. Full `ValidateDeclarativeManifests` + `VerifyPackDoesNotWidenBaseline` run locally even after signature verification — even a compromised offline key **cannot** bypass SSRF, skip `robots.txt`, add cross-domain twin hosts, downgrade `detect-only` / `strict_robots`, or lower politeness intervals! |
| **Rollback / Downgrade Attack** | Attacker serves an older validly signed pack that re-exposes a fixed adapter bug. | 1. Every engine release bakes in `embeddedPackSeq`; any remote pack with `packSeq <= embeddedPackSeq` is ignored.<br>2. Nodes/Hubs track `highestSeenPackSeq` and reject `packSeq < highestSeenPackSeq`. Rollbacks publish a **new forward `packSeq = prev + 1`** from the reverted YAML commit. |
| **Freeze Attack (Stale Pack Served Indefinitely)** | Attacker blocks updates by replaying an old `latest.json`. | `expiresAt` (90-day max TTL) is part of the signed preimage. Expired remote packs are rejected (`adapter_pack_expired`), keeping the last valid non-expired pack or embedded baseline active. |
| **Decompression Bomb / Memory Exhaustion** | Oversized `.json.gz` exhausts Worker 128 MiB memory or WASM linear memory. | Streaming gunzip bounded strictly by `io.LimitReader` / `DecompressionStream` byte counter (`maxUncompressedBytes = 8 MiB`, matching `payloadBytes`), verified against `payloadSha256` **before** JSON parsing or WASM transfer. |

---

## 5. Offline Signing-Key Handling, Rotation & Revocation

1. **Strict Offline Key Separation:**
   - **Offline Maintainer Signing Key (`Ed25519`):** Generated and stored offline (`age`-encrypted hardware-backed key / offline workstation; never uploaded to GitHub Actions, Cloudflare, or any server).
   - **Verifier Public Key Ring (in repo & CI):** A small constant table of `{kid, pubKeyHex, notBeforeSeq, deprecatedAfterSeq, revoked}` compiled into `internal/extract/pack_keys.go` (pure byte/hex literals — zero `crypto/*` imports) and mirrored in `hub/src/pack-keys.ts` (enforced identical by CI).
2. **Planned Zero-Downtime Key Rotation Path:**
   - **Phase A (Dual-Key Overlap):** Generate a new offline keypair (`ef-pack-2027-q1`) with `notBeforeSeq = N`. Ship an engine release adding `ef-pack-2027-q1` to the public key ring alongside `ef-pack-2026-q4`. Offline `edgefetch-pack sign` attaches **both** signatures (`signatures: [{kid: "ef-pack-2026-q4", ...}, {kid: "ef-pack-2027-q1", ...}]`) so both older and newer engine binaries verify the pack seamlessly.
   - **Phase B (Retire Old Key):** Once `minEngineVersion` advances to a release containing `ef-pack-2027-q1`, mark `ef-pack-2026-q4` retired (`deprecatedAfterSeq`) and sign subsequent packs solely with `ef-pack-2027-q1`.
3. **Emergency Key Compromise / Revocation Path:**
   - Immediate operator mitigation (zero rebuild): set `EDGEFETCH_DISABLE_REMOTE_PACKS=1` on the Hub/workers to force instant fallback to embedded `compiled.json`.
   - Permanent revocation: ship a patch release marking the compromised `kid` `revoked: true` in `pack_keys.go` / `pack-keys.ts` and promoting the pre-staged offline backup `kid` (or a newly generated offline `kid`) with a higher `notBeforeSeq`.
4. **Self-Hosted / Air-Gapped Operators:**
   - Remote pack polling is **off by default** on self-hosted binaries (`EDGEFETCH_PACK_URL` unset -> zero outbound pack fetches; uses embedded `compiled.json`).
   - Self-hosted Go Hubs that mirror packs internally may pin their own offline public key via root-locked startup env `EDGEFETCH_PACK_PUBLIC_KEY` (never modifiable via runtime HTTP API).

---

## 6. Engine / Pack Compatibility & Narrowing-Only Enforcement

A pack load is **all-or-nothing** (atomic registry pointer swap, never partial per-adapter merging) so cross-manifest domain-collision (`M2`/`H7`) and baseline-narrowing invariants hold across the entire active set:

1. **Engine Version Gate (`minEngineVersion`):** If `semver(engine.Version) < semver(pack.minEngineVersion)`, skip cleanly (`skipped_engine_too_old`).
2. **DSL Version Gate (`maxDslVersion`):** If `pack.maxDslVersion > engine.SupportedDSLVersion`, skip cleanly (`skipped_dsl_too_new`).
3. **Go Formatter Symbol Gate (`requiredFormatters`):** Every Go-backed route's `uses:` ID must appear in `requiredFormatters` AND exist in this binary's compiled static formatter registry; otherwise skip cleanly (`skipped_missing_formatter`).
4. **Narrowing-Only Baseline Gate (`VerifyPackDoesNotWidenBaseline`):** Reject (`rejected_widens_baseline`) if any manifest weakens `strict_robots`, `detect-only`, `min_interval_ms`, `max_concurrent`, `max_cache_ttl_ms`, wildcard domain scope, or cross-domain host restrictions relative to embedded `compiled.json`.
5. **Hub -> Worker Node Coordination:** On Cloudflare Hub + Go worker fleets, the Hub advertises its active `packSeq` on `/agent/ws` so opted-in worker nodes converge to the same verified `packSeq` (or fall back safely).

---

## 7. Approval Checklist Before Any Phase 3 Implementation

Implementation remains **paused** until explicit maintainer approval of:
1. Offline `Ed25519` signing workflow (`edgefetch-pack build` in CI/local -> `edgefetch-pack sign` strictly offline -> only public keys in repo/CI).
2. Dual-signature overlap rotation + `revoked` key ring & `EDGEFETCH_DISABLE_REMOTE_PACKS=1` emergency kill-switch.
3. Strict narrowing-only enforcement (`VerifyPackDoesNotWidenBaseline`: zero new `robots.txt` or SSRF exceptions, no weakening of `strict_robots`, `detect-only`, or politeness floors).
