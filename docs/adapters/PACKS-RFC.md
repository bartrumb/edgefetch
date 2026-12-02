# RFC: Signed, Versioned Adapter Packs (`PACKS-RFC`)

- **Status:** Draft — **Awaiting User Approval (Phase 3 Preview — Do Not Implement Yet)**
- **Scope:** Decoupling pure-data declarative adapter updates (`compiled.json`) from Go binary and Cloudflare Worker WASM releases.
- **Prerequisites:** Completion of Phase 1 (explicit formatter declarations & unified layout) and Phase 2 (`dsl: 2` migration, >= 70% pure-data route share).

---

## 1. Motivation & Goal

Today, `internal/extract/manifests/compiled.json` is embedded at compile time into both:
1. Native Go binaries (`cmd/edgefetch` worker nodes, standalone Go Hub, HAOS add-on) via `//go:embed manifests/compiled.json`, and
2. The Cloudflare Hub Worker bundle (`hub/src/edgefetch-core.wasm` + `hub/src/generated/compiled.json`).

Fixing a single broken CSS selector or JSON dot-path in a pure-data YAML manifest currently requires cutting a signed Go release, rebuilding multi-arch container images and `edgefetch-core.wasm`, and redeploying both the Hub and remote worker fleet.

Once Phase 2 converts >= 70% of routes to pure data (`dsl: 1` / `dsl: 2`), **Signed Adapter Packs** allow EdgeFetch Hubs and worker nodes to load verified pure-data manifest updates from object storage (Cloudflare R2 or an operator mirror) within minutes — **without rebuilding Go, recompiling WASM, or introducing any executable code into packs**, while falling back cleanly to the compiled-in `compiled.json` whenever remote storage is unreachable or incompatible.

---

## 2. Non-Negotiable Security & Architecture Invariants

1. **Data Only — Zero Executable Code:** A pack contains strictly JSON data conforming to `DeclarativeAdapterManifest` (`compiled.json`) plus signed envelope metadata. Packs never carry JavaScript, Lua, WASM, arbitrary regexes, or unvetted cross-domain URLs.
2. **Full Compiler-Equivalent Runtime Validation Before Activation:** Even with a valid cryptographic signature, every recipient runs `ValidateDeclarativeManifests` (strict ASCII keys, `DisallowUnknownFields`, PSL wildcard checks, `APPROVED_WILDCARD_DOMAIN_PATTERNS`, `APPROVED_CROSS_DOMAIN_TWIN_HOSTS`, and linear-time regex validation) before swapping the active registry pointer.
3. **Zero `crypto/*` Imports Inside `cmd/edgefetch-wasm`:** Per `hub/scripts/build-wasm.mjs` (`assertZeroStdlibCryptoDeps`), Go 1.26+ stdlib `crypto/*` pulls in `crypto/internal/fips140/drbg` (~32 MiB static BSS), which would breach the **12 MiB WASM startup memory budget**. Therefore:
   - **Cloudflare Hub Worker** verifies Ed25519 signatures and SHA-256 digests in **WebCrypto (`crypto.subtle.verify('Ed25519', ...)`)** in thin Worker glue before passing verified JSON bytes into WASM.
   - **Native Go (`cmd/edgefetch` Hub & worker nodes)** verifies the identical Ed25519 signature and SHA-256 digest in Go (`crypto/ed25519`, already linked via `internal/botauth` outside WASM).
4. **Fail-Open to Built-In Embedded Pack:** Every binary and WASM module continues to embed a baseline `compiled.json`. Any network error, signature mismatch, unsupported `minEngineVersion`, missing Go formatter reference, or validation error logs a structured warning and keeps the current (or embedded) pack active with zero downtime.

---

## 3. Pack Format & Envelope Specification

Each published pack consists of two immutable objects in R2 (plus an atomic pointer manifest `packs/v1/latest.json`):

- `packs/v1/pack-<packSeq>-<sha256[:12]>.json.gz` — canonical deterministic `compiled.json` compressed with gzip (bounded to `<= 8 MiB` uncompressed).
- `packs/v1/pack-<packSeq>-<sha256[:12]>.sig.json` — detached signed envelope (`<= 16 KiB`):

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
To avoid JSON canonicalization ambiguity across Go and TypeScript, the Ed25519 signature is computed over a fixed length-prefixed ASCII preimage with domain separation:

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
| **Compromised R2 bucket or CDN MITM** | Attacker overwrites `latest.json` or `.json.gz` in R2 to redirect `twin.fetchUrl` (`SSRF` / credential exfiltration) or poison extraction. |1. Ed25519 signature verification against pinned public keys baked into the signed Go/Worker binary.<br>2. Full `ValidateDeclarativeManifests` (same-registrable-domain `H7` check, frozen `APPROVED_CROSS_DOMAIN_TWIN_HOSTS`, `APPROVED_WILDCARD_DOMAIN_PATTERNS`) still runs locally even after signature check — a compromised signing key **still** cannot introduce SSRF or arbitrary cross-domain fetches! |
| **Rollback / Downgrade Attack** | Attacker serves an older validly signed pack that re-exposes a fixed adapter bug. |1. Every engine release bakes in `embeddedPackSeq` (`packSeq` of its embedded `compiled.json`); any remote pack with `packSeq <= embeddedPackSeq` is ignored.<br>2. Nodes/Hubs persist `highestSeenPackSeq` (in D1/DO storage on Cloudflare Hub; `/data/hub` or memory on nodes) and reject `packSeq < highestSeenPackSeq` unless an explicit signed rollback token (`allowRollbackFromSeq`) is present. |
| **Freeze Attack (Stale Pack Served Indefinitely)** | Attacker blocks updates by replaying an old `latest.json`. | `expiresAt` (90-day TTL) is part of the signed preimage. Expired remote packs are rejected, emitting an `adapter_pack_expired` metric/span while continuing to serve the last valid pack (or embedded baseline if newer). |
| **Decompression Bomb / Memory Exhaustion** | Oversized `.json.gz` exhausts Worker 128 MiB memory or WASM linear memory. | Streaming gunzip bounded strictly by `io.LimitReader` / `DecompressionStream` byte counter (`maxUncompressedBytes = 8 MiB`, matching `payloadBytes`), verified against `payloadSha256` **before** JSON parsing or WASM transfer. |
| **Signing Key Compromise** | CI pack-signing private key leaks. | Two-tier key design (below): pinned public key ring (`map[kid]ed25519.PublicKey`) with `deprecatedKids` / `revokedKids` in engine releases, plus operator config `EDGEFETCH_DISABLE_REMOTE_PACKS=1` emergency kill-switch that forces immediate fallback to embedded `compiled.json`. |

---

## 5. Signing-Key Handling & Rotation

1. **Key Separation:**
   - **Pack Signing Key (`Ed25519`, online CI release workflow only):** Stored exclusively in a protected GitHub Actions environment (`adapter-packs`, requiring maintainer approval) — never on developer workstations, never in Cloudflare Worker secrets, and never on Hub/worker nodes.
   - **Verifier Public Key Ring (baked into code):** A small constant table of `{kid, pubKeyHex, notBeforeSeq}` compiled into `internal/extract/pack_keys.go` (pure byte literals — zero `crypto/*` imports) and mirrored in `hub/src/pack-keys.ts`.
2. **Zero-Downtime Key Rotation:**
   - Step 1: Add new public key `ef-pack-2027-q1` to the verifier key ring in an engine release while dual-signing packs with both `ef-pack-2026-q4` and `ef-pack-2027-q1` (`signatures[]` array).
   - Step 2: Once `minEngineVersion` advances past the dual-key engine version, retire the old signing secret from GitHub Actions.
3. **Self-Hosted / Air-Gapped Operators:**
   - Default: trusts official EdgeFetch pack public keys, or disables remote pack polling cleanly when `EDGEFETCH_PACK_URL` is unset.
   - Custom key override: self-hosted Go Hubs may pass `EDGEFETCH_PACK_PUBLIC_KEY` only via explicit root-locked startup env/flag (never via runtime HTTP API).

---

## 6. Engine / Pack Compatibility Contract & Rollback

A pack load is **all-or-nothing** (per-pack atomic registry swap, never partial per-adapter merging) so cross-manifest domain-collision invariants (`M2`/`H7`) always hold across the complete active set:

1. **Engine Version Gate (`minEngineVersion`):**
   - If `semver(engine.Version) < semver(pack.minEngineVersion)`, the engine skips the pack cleanly (`status = "skipped_engine_too_old"`) and keeps its current registry.
2. **DSL Version Gate (`maxDslVersion`):**
   - If `pack.maxDslVersion > engine.SupportedDSLVersion`, the engine skips the pack before parsing.
3. **Go Formatter Symbol Gate (`requiredFormatters`):**
   - Every Go-backed adapter in the pack lists its `uses:` formatter IDs in `requiredFormatters`. Before parsing the 1.5 MB payload, the engine verifies `∀ id ∈ pack.requiredFormatters: staticFormatterTable.Has(id)`. If a pack references a newly added Go formatter not compiled into this binary, the engine skips the pack cleanly and stays on the prior compatible pack!
   - **Publishing implication:** Adding/editing *pure-data* (`dsl: 1` / `dsl: 2`) adapters bumps `packSeq` ONLY (keeping `minEngineVersion` unchanged so existing production fleets pick it up immediately). Adding a *new Go formatter* bumps `minEngineVersion` to the engine release that ships that Go function, while publishing a back-compatible pack on the previous `minEngineVersion` track if needed.
4. **Hub -> Worker Node Coordination:**
   - On Cloudflare Hub + Go worker fleets, pre-fetch `twin` resolution and post-fetch `ExtractHTML` run on the Hub/WASM or worker node depending on route. The Hub advertises its active `packSeq` + signed R2 URL on the `/agent/ws` hello handshake so worker nodes converge to the **exact same `packSeq`** (or fall back safely per the compatibility contract).
5. **Instant Rollback:**
   - To roll back a bad pure-data adapter change without waiting for an engine deploy, CI publishes a **new forward `packSeq` (`packSeq = prev + 1`)** built from the reverted git commit. Monotonic `packSeq` advances forward, so every Hub and worker node adopts the rollback on its next poll (or immediate admin `POST /admin/packs/refresh` trigger) without weakening anti-downgrade protection.

---

## 7. Open Decisions for User Approval (Before Any Phase 3 Work)

1. **Default Fetch Policy on Self-Hosted Nodes:** Should self-hosted `edgefetch` binaries keep remote pack polling **opt-in** (`EDGEFETCH_PACK_URL` unset by default, using embedded `compiled.json`), while the managed Cloudflare Hub enables R2 pack loading from its own `ARTIFACTS` R2 bucket? (**Recommended: Yes — zero surprise outbound calls for self-hosted users.**)
2. **Poll Cadence & Propagation:** On Cloudflare Hub, load verified pack from R2 (`packs/v1/latest.json`) cached in Worker isolate memory with a 5-minute TTL + instant admin refresh endpoint? (**Recommended: 5-minute TTL + admin refresh.**)
3. **Key Management:** Use GitHub Actions environment secret (`Ed25519`) with dual-signature overlap for rotation, or Sigstore keyless OIDC cosign bundles? (**Recommended: Raw Ed25519 with pinned `kid` key ring — 64-byte signatures, zero X.509/Fulcio ASN.1 parsing surface in Worker/Go, native WebCrypto `Ed25519` support.**)
