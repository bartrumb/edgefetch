package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"regexp/syntax"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// DefaultEngineVersion is the current EdgeFetch engine semver (kept in lockstep via scripts/release-version.mjs).
// IMPORTANT: `internal/extract` MUST remain 100% free of `crypto/*` imports for WASM memory budget compliance.
const DefaultEngineVersion = "2.8.68"

// Hard size, DSL, and template literal bounds for signed adapter packs (`docs/adapters/PACKS-RFC.md`).
const (
	MaxAdapterPackPayloadBytes  = 8 << 20  // 8 MiB uncompressed compiled.json cap
	MaxAdapterPackEnvelopeBytes = 64 << 10 // 64 KiB .sig.json envelope cap (covers full pre-migration requiredFormatters list)
	MaxSupportedPackDSLVersion  = 2
	MaxPackLiteralSegmentBytes  = 256
	MaxPackManifestLiteralBytes = 2048
	MaxPackIssuedAtClockSkew    = 5 * time.Minute

	AdapterPackExpiredAlertEvent = "adapter_pack_expired"
)

// PackSignature holds one Ed25519 signature entry inside a PackEnvelope.
type PackSignature struct {
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Sig string `json:"sig"`
}

// ApprovedHostMatchChange explicitly authorizes an existing baseline host changing its winning adapter ID.
type ApprovedHostMatchChange struct {
	Host         string `json:"host"`
	OldAdapterID string `json:"oldAdapterId"`
	NewAdapterID string `json:"newAdapterId"`
}

// PackEnvelope represents the signed `.sig.json` metadata accompanying a `compiled.json` adapter pack (`PACKS-RFC` §3).
type PackEnvelope struct {
	SchemaVersion            int                       `json:"schemaVersion"`
	PackVersion              string                    `json:"packVersion"`
	PackSeq                  uint64                    `json:"packSeq"`
	GitTag                   string                    `json:"gitTag"`
	IssuedAt                 string                    `json:"issuedAt"`
	ExpiresAt                string                    `json:"expiresAt"`
	MinEngineVersion         string                    `json:"minEngineVersion"`
	MaxDSLVersion            uint32                    `json:"maxDslVersion"`
	RequiredFormatters       []string                  `json:"requiredFormatters"`
	ApprovedHostMatchChanges []ApprovedHostMatchChange `json:"approvedHostMatchChanges"`
	PayloadSHA256            string                    `json:"payloadSha256"`
	PayloadBytes             uint64                    `json:"payloadBytes"`
	Signatures               []PackSignature           `json:"signatures"`
}

// PackLoadResult reports the outcome of LoadVerifiedAdapterPackJSON.
type PackLoadResult struct {
	OK                bool                      `json:"ok"`
	Status            string                    `json:"status"`
	PackSeq           uint64                    `json:"packSeq"`
	ActivePackSeq     uint64                    `json:"activePackSeq"`
	PackVersion       string                    `json:"packVersion,omitempty"`
	Reason            string                    `json:"reason,omitempty"`
	MissingFormatters []string                  `json:"missingFormatters,omitempty"`
	HostMatchDiffs    []ApprovedHostMatchChange `json:"hostMatchDiffs,omitempty"`
}

// AdapterPackStatus reports the active adapter pack state and two-state expiry observability (`PACKS-RFC` §5).
type AdapterPackStatus struct {
	PackSeq            uint64 `json:"packSeq"`
	PackVersion        string `json:"packVersion,omitempty"`
	GitTag             string `json:"gitTag,omitempty"`
	IssuedAt           string `json:"issuedAt,omitempty"`
	ExpiresAt          string `json:"expiresAt,omitempty"`
	PackExpired        bool   `json:"packExpired"`
	AlertEvent         string `json:"alertEvent,omitempty"`
	RemotePacksEnabled bool   `json:"remotePacksEnabled"`
	HighestSeenPackSeq uint64 `json:"highestSeenPackSeq"`
	ManifestCount      int    `json:"manifestCount"`
}

type activePackRecord struct {
	env           PackEnvelope
	issuedAt      time.Time
	expiresAt     time.Time
	manifestCount int
	reg           *declarativeRegistry
	warnedExpired atomic.Bool
}

var (
	packLoadMu         sync.Mutex
	activePackPtr      atomic.Pointer[activePackRecord]
	highestSeenPackSeq uint64 // protected by packLoadMu (read via snapshot helper)

	// packNarrowingBaselineOverride, when set, replaces the embedded compiled.json as the baseline for the
	// narrow-only (§2.2) and match-capture (§2.4) gates. Test-only: it lets the frozen cross-language vectors in
	// internal/packverify/testdata activate without depending on the live adapter manifest.
	packNarrowingBaselineOverride atomic.Pointer[declarativeRegistry]

	packEnvMu            sync.RWMutex
	packEngineVersion    = DefaultEngineVersion
	packGetenvOverride   func(string) string
	packExpiredAlertHook func(status AdapterPackStatus)
)

func getPackEnv(key string) string {
	packEnvMu.RLock()
	fn := packGetenvOverride
	packEnvMu.RUnlock()
	if fn != nil {
		return fn(key)
	}
	return os.Getenv(key)
}

// CurrentEngineVersion returns the active engine semver string used by pack version gates.
func CurrentEngineVersion() string {
	packEnvMu.RLock()
	defer packEnvMu.RUnlock()
	return packEngineVersion
}

// SetEngineVersionForTests overrides CurrentEngineVersion in tests and returns a restore callback.
func SetEngineVersionForTests(ver string) (restore func()) {
	packEnvMu.Lock()
	prev := packEngineVersion
	packEngineVersion = strings.TrimSpace(ver)
	packEnvMu.Unlock()
	return func() {
		packEnvMu.Lock()
		packEngineVersion = prev
		packEnvMu.Unlock()
	}
}

// SetPackEnvLookupForTests overrides environment variable lookup for pack gates in tests and returns a restore callback.
func SetPackEnvLookupForTests(fn func(string) string) (restore func()) {
	packEnvMu.Lock()
	prev := packGetenvOverride
	packGetenvOverride = fn
	packEnvMu.Unlock()
	return func() {
		packEnvMu.Lock()
		packGetenvOverride = prev
		packEnvMu.Unlock()
	}
}

// SetPackExpiredAlertHook registers an optional observer invoked when an active pack transitions past expiresAt.
func SetPackExpiredAlertHook(fn func(status AdapterPackStatus)) (restore func()) {
	packEnvMu.Lock()
	prev := packExpiredAlertHook
	packExpiredAlertHook = fn
	packEnvMu.Unlock()
	return func() {
		packEnvMu.Lock()
		packExpiredAlertHook = prev
		packEnvMu.Unlock()
	}
}

// IsRemotePacksKillSwitchActive reports whether remote adapter packs have been explicitly forced off
// (`EDGEFETCH_DISABLE_REMOTE_PACKS=1` or `EDGEFETCH_ENABLE_REMOTE_PACKS=false`/`0`).
func IsRemotePacksKillSwitchActive(getenv func(string) string) bool {
	if getenv == nil {
		getenv = getPackEnv
	}
	dis := strings.ToLower(strings.TrimSpace(getenv("EDGEFETCH_DISABLE_REMOTE_PACKS")))
	if dis == "1" || dis == "true" || dis == "yes" || dis == "on" {
		return true
	}
	en := strings.ToLower(strings.TrimSpace(getenv("EDGEFETCH_ENABLE_REMOTE_PACKS")))
	if en == "false" || en == "0" || en == "no" || en == "off" {
		return true
	}
	return false
}

func isRemotePacksKillSwitchActiveEnv() bool {
	return IsRemotePacksKillSwitchActive(getPackEnv)
}

// IsRemoteAdapterPacksEnabled reports whether remote adapter pack fetching/syncing is enabled.
// DARK DEFAULT (`PACKS-RFC` §1): returns false everywhere unless `EDGEFETCH_ENABLE_REMOTE_PACKS=true`
// AND `EDGEFETCH_DISABLE_REMOTE_PACKS` is not truthy (`1`/`true`/`yes`/`on`).
func IsRemoteAdapterPacksEnabled(getenv func(string) string) bool {
	if getenv == nil {
		getenv = getPackEnv
	}
	if IsRemotePacksKillSwitchActive(getenv) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(getenv("EDGEFETCH_ENABLE_REMOTE_PACKS")), "true")
}

// ResetActiveAdapterPackToBaseline atomically reverts the active declarative adapter registry to the embedded
// `compiled.json` baseline (`packSeq: 0`), preserving `highestSeenPackSeq` anti-rollback state.
func ResetActiveAdapterPackToBaseline() {
	base := loadBaselineRegistry()
	packLoadMu.Lock()
	activePackPtr.Store(nil)
	activeRegPtr.Store(base)
	packLoadMu.Unlock()
}

// ResetAdapterPackStateForTests resets both the active pack and highestSeenPackSeq to baseline (`0`) for isolated tests.
func ResetAdapterPackStateForTests() {
	base := loadBaselineRegistry()
	packLoadMu.Lock()
	highestSeenPackSeq = 0
	activePackPtr.Store(nil)
	activeRegPtr.Store(base)
	packLoadMu.Unlock()
}

// SetPackNarrowingBaselineForTests makes `manifests` the baseline that LoadVerifiedAdapterPackJSON compares
// candidate packs against in the narrow-only and match-capture gates, instead of the embedded compiled.json.
// Every other gate, and the registry that the kill-switch and resets fall back to, is unchanged. It returns
// a callback that restores the previous baseline.
func SetPackNarrowingBaselineForTests(manifests []DeclarativeAdapterManifest) (restore func(), err error) {
	reg, err := buildDeclarativeRegistryFromSlice(manifests)
	if err != nil {
		return nil, fmt.Errorf("build pack narrowing baseline: %w", err)
	}
	prev := packNarrowingBaselineOverride.Swap(reg)
	return func() { packNarrowingBaselineOverride.Store(prev) }, nil
}

// SetHighestSeenPackSeqForTests sets highestSeenPackSeq directly for deterministic anti-rollback vector tests.
func SetHighestSeenPackSeqForTests(seq uint64) {
	packLoadMu.Lock()
	highestSeenPackSeq = seq
	packLoadMu.Unlock()
}

// ActiveAdapterPackSeq returns the currently active adapter pack sequence (`0` when running embedded `compiled.json`).
func ActiveAdapterPackSeq() uint64 {
	if isRemotePacksKillSwitchActiveEnv() {
		return 0
	}
	rec := activePackPtr.Load()
	if rec == nil {
		return 0
	}
	return rec.env.PackSeq
}

// ActiveAdapterPackStatus returns the current adapter pack observability snapshot, applying the Two-State Expiry Rule
// (`PACKS-RFC` §5.1): if an already-active pack passes `expiresAt`, it keeps serving (`PackSeq > 0`) with zero cliff
// outage while reporting `PackExpired: true` and emitting `adapter_pack_expired` warning/alert once per packSeq.
func ActiveAdapterPackStatus(now time.Time) AdapterPackStatus {
	return ActiveAdapterPackStatusWithHooks(now, slog.Default(), nil)
}

// ActiveAdapterPackStatusWithHooks evaluates ActiveAdapterPackStatus with an explicit logger and optional alert callback.
func ActiveAdapterPackStatusWithHooks(now time.Time, log *slog.Logger, onExpiredAlert func(status AdapterPackStatus)) AdapterPackStatus {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	base := loadBaselineRegistry()
	remoteEnabled := IsRemoteAdapterPacksEnabled(getPackEnv)

	if isRemotePacksKillSwitchActiveEnv() {
		if activePackPtr.Load() != nil {
			ResetActiveAdapterPackToBaseline()
		}
		packLoadMu.Lock()
		hi := highestSeenPackSeq
		packLoadMu.Unlock()
		return AdapterPackStatus{
			PackSeq:            0,
			PackExpired:        false,
			RemotePacksEnabled: false,
			HighestSeenPackSeq: hi,
			ManifestCount:      len(base.manifests),
		}
	}

	packLoadMu.Lock()
	hi := highestSeenPackSeq
	packLoadMu.Unlock()

	rec := activePackPtr.Load()
	if rec == nil {
		return AdapterPackStatus{
			PackSeq:            0,
			PackExpired:        false,
			RemotePacksEnabled: remoteEnabled,
			HighestSeenPackSeq: hi,
			ManifestCount:      len(base.manifests),
		}
	}

	expired := !now.Before(rec.expiresAt)
	st := AdapterPackStatus{
		PackSeq:            rec.env.PackSeq,
		PackVersion:        rec.env.PackVersion,
		GitTag:             rec.env.GitTag,
		IssuedAt:           rec.env.IssuedAt,
		ExpiresAt:          rec.env.ExpiresAt,
		PackExpired:        expired,
		RemotePacksEnabled: remoteEnabled,
		HighestSeenPackSeq: hi,
		ManifestCount:      rec.manifestCount,
	}
	if expired {
		st.AlertEvent = AdapterPackExpiredAlertEvent
		if rec.warnedExpired.CompareAndSwap(false, true) {
			if log != nil {
				log.Warn(AdapterPackExpiredAlertEvent,
					slog.Uint64("pack_seq", rec.env.PackSeq),
					slog.String("pack_version", rec.env.PackVersion),
					slog.String("expires_at", rec.env.ExpiresAt),
					slog.String("action", "continuing_to_serve_active_pack_until_refreshed"),
				)
			}
			packEnvMu.RLock()
			hook := packExpiredAlertHook
			packEnvMu.RUnlock()
			if hook != nil {
				hook(st)
			}
		}
		if onExpiredAlert != nil {
			onExpiredAlert(st)
		}
	}
	return st
}

type parsedSemver struct {
	core       [3]int
	prerelease string
}

func parseSemverDetailed(raw string) (parsedSemver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
	}
	var prerelease string
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		prerelease = s[dash+1:]
		if prerelease == "" || !isPrintableASCIIRangeGo(prerelease, 1, 64) {
			return parsedSemver{}, false
		}
		for i := 0; i < len(prerelease); i++ {
			c := prerelease[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '.') {
				return parsedSemver{}, false
			}
		}
		s = s[:dash]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return parsedSemver{}, false
	}
	var out [3]int
	for i, p := range parts {
		if p == "" || len(p) > 6 || (len(p) > 1 && p[0] == '0') {
			return parsedSemver{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return parsedSemver{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return parsedSemver{}, false
		}
		out[i] = n
	}
	return parsedSemver{core: out, prerelease: prerelease}, true
}

// ParseStrictSemver3 parses a SemVer `X.Y.Z` (or `vX.Y.Z` with optional valid `-prerelease` / `+build`) string,
// rejecting leading zeros in numeric identifiers.
func ParseStrictSemver3(raw string) ([3]int, bool) {
	sv, ok := parseSemverDetailed(raw)
	return sv.core, ok
}

func compareSemverDetailed(a, b parsedSemver) int {
	for i := 0; i < 3; i++ {
		if a.core[i] < b.core[i] {
			return -1
		}
		if a.core[i] > b.core[i] {
			return 1
		}
	}
	// SemVer 2.0.0 §11: a prerelease version (`2.9.0-rc.1`) has lower precedence than normal release (`2.9.0`).
	if a.prerelease != "" && b.prerelease == "" {
		return -1
	}
	if a.prerelease == "" && b.prerelease != "" {
		return 1
	}
	if a.prerelease < b.prerelease {
		return -1
	}
	if a.prerelease > b.prerelease {
		return 1
	}
	return 0
}

// LoadVerifiedAdapterPackJSON validates all runtime security, version, formatter, schema, narrow-only, template
// prompt-injection, and host match-capture invariants on cryptographically verified compiled.json bytes, and
// atomically swaps the active adapter registry on success (`docs/adapters/PACKS-RFC.md` §2 & §5).
func LoadVerifiedAdapterPackJSON(rawCompiledJSON []byte, env PackEnvelope, now time.Time) PackLoadResult {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	baseReg := loadBaselineRegistry()

	packLoadMu.Lock()
	defer packLoadMu.Unlock()

	curActiveSeq := uint64(0)
	if cur := activePackPtr.Load(); cur != nil {
		curActiveSeq = cur.env.PackSeq
	}

	reject := func(status, reason string) PackLoadResult {
		return PackLoadResult{
			OK:            false,
			Status:        status,
			PackSeq:       env.PackSeq,
			ActivePackSeq: curActiveSeq,
			PackVersion:   env.PackVersion,
			Reason:        reason,
		}
	}

	// 1. Kill-switch & Enable Gate (`EDGEFETCH_DISABLE_REMOTE_PACKS=1` or `EDGEFETCH_ENABLE_REMOTE_PACKS=false`).
	if isRemotePacksKillSwitchActiveEnv() {
		activePackPtr.Store(nil)
		activeRegPtr.Store(baseReg)
		curActiveSeq = 0
		return reject("rejected_disabled", "remote adapter packs are disabled by kill-switch environment variable")
	}

	// 2. Size & Schema Gate (`schemaVersion == 1`, `<= 8 MiB`, `len(rawCompiledJSON) == payloadBytes`).
	if len(rawCompiledJSON) > MaxAdapterPackPayloadBytes || env.PayloadBytes > MaxAdapterPackPayloadBytes {
		return reject("rejected_oversized", fmt.Sprintf("pack payload exceeds %d byte cap", MaxAdapterPackPayloadBytes))
	}
	if env.SchemaVersion != 1 {
		return reject("rejected_invalid_envelope", fmt.Sprintf("unsupported pack schemaVersion %d (expected 1)", env.SchemaVersion))
	}
	if len(rawCompiledJSON) == 0 || uint64(len(rawCompiledJSON)) != env.PayloadBytes {
		return reject("rejected_invalid_envelope", fmt.Sprintf("payloadBytes mismatch: got %d bytes, envelope declares %d", len(rawCompiledJSON), env.PayloadBytes))
	}
	if !isPrintableASCIIRangeGo(env.PackVersion, 1, 64) || !isPrintableASCIIRangeGo(env.GitTag, 1, 128) {
		return reject("rejected_invalid_envelope", "packVersion and gitTag must be non-empty printable ASCII")
	}
	issuedAt, errIssued := time.Parse(time.RFC3339, strings.TrimSpace(env.IssuedAt))
	expiresAt, errExpires := time.Parse(time.RFC3339, strings.TrimSpace(env.ExpiresAt))
	if errIssued != nil || errExpires != nil || !expiresAt.After(issuedAt) {
		return reject("rejected_invalid_envelope", "issuedAt/expiresAt must be valid RFC3339 timestamps with expiresAt > issuedAt")
	}
	if expiresAt.Sub(issuedAt) > MaxPackLifetime {
		return reject("rejected_invalid_envelope", fmt.Sprintf("a pack can be valid for at most %d days", int(MaxPackLifetime.Hours()/24)))
	}
	minVer, okMinVer := parseSemverDetailed(env.MinEngineVersion)
	if !okMinVer {
		return reject("rejected_invalid_envelope", fmt.Sprintf("invalid minEngineVersion %q", env.MinEngineVersion))
	}
	if env.MaxDSLVersion == 0 {
		return reject("rejected_invalid_envelope", "maxDslVersion must be >= 1")
	}

	// 3. Two-State Time Window (`PACKS-RFC` §5.1):
	//    - Reject candidate packs whose `issuedAt` is in the future beyond 5m clock-skew tolerance (`rejected_not_yet_valid`).
	//    - NEVER activate an already-expired candidate pack (`rejected_expired`).
	if now.Add(MaxPackIssuedAtClockSkew).Before(issuedAt) {
		return reject("rejected_not_yet_valid", fmt.Sprintf("candidate pack issuedAt %s is in the future (now=%s)", env.IssuedAt, now.UTC().Format(time.RFC3339)))
	}
	if !now.Before(expiresAt) {
		return reject("rejected_expired", fmt.Sprintf("candidate pack expired at %s (now=%s)", env.ExpiresAt, now.UTC().Format(time.RFC3339)))
	}

	// 4. Monotonic Anti-Rollback (`packSeq > 0` and `packSeq > highestSeenPackSeq`).
	if env.PackSeq == 0 || env.PackSeq <= highestSeenPackSeq {
		return reject("rejected_rollback", fmt.Sprintf("packSeq %d is not strictly greater than highestSeenPackSeq %d", env.PackSeq, highestSeenPackSeq))
	}

	// 5. Engine & DSL Version Gates (`skipped_engine_too_old` / `skipped_dsl_too_new`).
	curVerStr := CurrentEngineVersion()
	curVer, okCurVer := parseSemverDetailed(curVerStr)
	if !okCurVer || compareSemverDetailed(curVer, minVer) < 0 {
		return reject("skipped_engine_too_old", fmt.Sprintf("engine version %q is older than pack minEngineVersion %q", curVerStr, env.MinEngineVersion))
	}
	if env.MaxDSLVersion > MaxSupportedPackDSLVersion {
		return reject("skipped_dsl_too_new", fmt.Sprintf("pack maxDslVersion %d exceeds supported DSL version %d", env.MaxDSLVersion, MaxSupportedPackDSLVersion))
	}

	// 6a. Formatter Symbol Gate (pre-parse check on declared `env.RequiredFormatters`).
	var missingDeclared []string
	for _, rf := range env.RequiredFormatters {
		if !IsCompiledInFormatterID(rf) {
			missingDeclared = append(missingDeclared, rf)
		}
	}
	if len(missingDeclared) > 0 {
		res := reject("skipped_missing_formatter", fmt.Sprintf("pack requires %d uncompiled formatter(s): %s", len(missingDeclared), strings.Join(missingDeclared, ", ")))
		res.MissingFormatters = missingDeclared
		return res
	}

	// Strict ASCII key check & JSON decode on compiledManifestBundle before validation.
	bundle, decodeErr := decodeStrictCompiledManifestBundle(rawCompiledJSON)
	if decodeErr != nil {
		return reject("rejected_invalid_manifest", decodeErr.Error())
	}

	// 6b. Formatter Symbol Gate (verify EVERY Go-backed route in the pack is declared in `env.RequiredFormatters`).
	undeclaredFormatters := findUndeclaredPackFormatters(bundle.Manifests, env.RequiredFormatters)
	if len(undeclaredFormatters) > 0 {
		res := reject("skipped_missing_formatter", fmt.Sprintf("pack contains Go-backed route(s) not listed in requiredFormatters: %s", strings.Join(undeclaredFormatters, ", ")))
		res.MissingFormatters = undeclaredFormatters
		return res
	}

	// Enforce pack maxDslVersion ceiling against every manifest's DSL version.
	if err := checkPackMaxDSLVersion(bundle.Manifests, env.MaxDSLVersion); err != nil {
		return reject("rejected_invalid_manifest", err.Error())
	}

	// 7. Template Literal Cap & Prompt-Injection Guard (`ValidatePackTemplates`, `PACKS-RFC` §2.3)
	//    runs BEFORE `ValidateDeclarativeManifests` so prompt-injection literals report `rejected_prompt_injection`.
	if err := ValidatePackTemplates(bundle.Manifests); err != nil {
		return reject("rejected_prompt_injection", err.Error())
	}

	// 8. Full ValidateDeclarativeManifests (`M2`, `H7` same-registrable-domain, frozen cross-domain/wildcard tables, RE2 checks).
	if err := ValidateDeclarativeManifests(bundle.Manifests); err != nil {
		return reject("rejected_invalid_manifest", err.Error())
	}
	if err := validateAllDSL1Regexes(bundle.Manifests); err != nil {
		return reject("rejected_invalid_manifest", err.Error())
	}
	if err := checkPackRegexCost(bundle.Manifests); err != nil {
		return reject("rejected_invalid_manifest", err.Error())
	}

	// 9. Narrow-Only Policy Gate (`VerifyPackDoesNotWidenBaseline`, `PACKS-RFC` §2.2).
	narrowReg := baseReg
	if override := packNarrowingBaselineOverride.Load(); override != nil {
		narrowReg = override
	}
	baselineManifests := derefManifestSlice(narrowReg.manifests)
	if err := VerifyPackDoesNotWidenBaseline(baselineManifests, bundle.Manifests); err != nil {
		return reject("rejected_widens_baseline", err.Error())
	}

	// Build candidate registry for Match-Capture Guard & atomic swap.
	candReg, regErr := buildDeclarativeRegistryFromSlice(bundle.Manifests)
	if regErr != nil {
		return reject("rejected_invalid_manifest", regErr.Error())
	}

	// 10. Match-Capture Guard (`VerifyPackMatchCaptureDiff`, `PACKS-RFC` §2.4).
	unapprovedDiffs, matchErr := verifyPackMatchCaptureDiffWithRegistries(narrowReg, candReg, env.ApprovedHostMatchChanges)
	if matchErr != nil {
		res := reject("rejected_unapproved_host_match_change", matchErr.Error())
		res.HostMatchDiffs = unapprovedDiffs
		return res
	}

	// 11. Atomic Registry Pointer Swap (`sync/atomic.Pointer`).
	envCopy := clonePackEnvelope(env)
	rec := &activePackRecord{
		env:           envCopy,
		issuedAt:      issuedAt,
		expiresAt:     expiresAt,
		manifestCount: len(candReg.manifests),
		reg:           candReg,
	}
	highestSeenPackSeq = env.PackSeq
	activeRegPtr.Store(candReg)
	activePackPtr.Store(rec)

	return PackLoadResult{
		OK:            true,
		Status:        "activated",
		PackSeq:       env.PackSeq,
		ActivePackSeq: env.PackSeq,
		PackVersion:   env.PackVersion,
	}
}

func clonePackEnvelope(env PackEnvelope) PackEnvelope {
	out := env
	if len(env.RequiredFormatters) > 0 {
		out.RequiredFormatters = append([]string(nil), env.RequiredFormatters...)
	}
	if len(env.ApprovedHostMatchChanges) > 0 {
		out.ApprovedHostMatchChanges = append([]ApprovedHostMatchChange(nil), env.ApprovedHostMatchChanges...)
	}
	if len(env.Signatures) > 0 {
		out.Signatures = append([]PackSignature(nil), env.Signatures...)
	}
	return out
}

func derefManifestSlice(ptrs []*DeclarativeAdapterManifest) []DeclarativeAdapterManifest {
	out := make([]DeclarativeAdapterManifest, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func buildDeclarativeRegistryFromSlice(manifests []DeclarativeAdapterManifest) (*declarativeRegistry, error) {
	reg := &declarativeRegistry{
		byHost: make(map[string][]*DeclarativeAdapterManifest),
	}
	seenIDs := make(map[string]bool, len(manifests))
	twinOwners := make(map[string]string, len(manifests))
	copied := make([]DeclarativeAdapterManifest, len(manifests))
	copy(copied, manifests)
	for i := range copied {
		if err := registerManifestInRegistry(reg, &copied[i], seenIDs, twinOwners); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

func decodeStrictCompiledManifestBundle(raw []byte) (*compiledManifestBundle, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("compiled pack root must be a JSON object")
	}
	var rawTop map[string]any
	decTop := json.NewDecoder(bytes.NewReader(trimmed))
	if err := decTop.Decode(&rawTop); err != nil {
		return nil, fmt.Errorf("invalid compiled pack JSON: %w", err)
	}
	if err := ensureNoTrailingJSONTokens(decTop); err != nil {
		return nil, err
	}
	if err := validateValueAgainstReflectTypeGo(rawTop, reflect.TypeOf(compiledManifestBundle{}), "pack"); err != nil {
		return nil, err
	}

	var bundle compiledManifestBundle
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		return nil, fmt.Errorf("decode compiled pack bundle: %w", err)
	}
	for i := range bundle.Manifests {
		if err := MaterializeDSLV2Specs(&bundle.Manifests[i]); err != nil {
			return nil, fmt.Errorf("decode compiled pack bundle: %w", err)
		}
	}
	if err := ensureNoTrailingJSONTokens(dec); err != nil {
		return nil, err
	}
	if bundle.Version != 1 && bundle.Version != 2 {
		return nil, fmt.Errorf("unsupported compiled pack bundle version %d", bundle.Version)
	}
	if len(bundle.Manifests) == 0 {
		return nil, fmt.Errorf("compiled pack bundle contains 0 manifests")
	}
	return &bundle, nil
}

func ensureNoTrailingJSONTokens(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing data after root JSON object")
	}
	return nil
}

func checkPackMaxDSLVersion(manifests []DeclarativeAdapterManifest, maxDSL uint32) error {
	for i := range manifests {
		m := &manifests[i]
		usesV2 := m.DSL == dsl.Version2 || m.DSLV2 != nil
		for _, r := range m.Routes {
			if r.DSLV2 != nil {
				usesV2 = true
				break
			}
		}
		for _, hr := range m.HTMLRoutes {
			if hr.Mode == "dsl_v2" || hr.DSLV2 != nil {
				usesV2 = true
				break
			}
		}
		if usesV2 && maxDSL < 2 {
			return fmt.Errorf("manifest %q uses DSL v2 features, exceeding envelope maxDslVersion=%d", m.ID, maxDSL)
		}
	}
	return nil
}

func validatePackSafeRE2(pat string) error {
	if _, err := regexp.Compile(pat); err != nil {
		return err
	}
	ast, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return err
	}
	var containsRepeat func(n *syntax.Regexp) bool
	containsRepeat = func(n *syntax.Regexp) bool {
		if n == nil {
			return false
		}
		switch n.Op {
		case syntax.OpStar, syntax.OpPlus, syntax.OpRepeat:
			return true
		}
		for _, sub := range n.Sub {
			if containsRepeat(sub) {
				return true
			}
		}
		return false
	}
	var walk func(n *syntax.Regexp) error
	walk = func(n *syntax.Regexp) error {
		if n == nil {
			return nil
		}
		switch n.Op {
		case syntax.OpStar, syntax.OpPlus, syntax.OpRepeat:
			for _, sub := range n.Sub {
				if containsRepeat(sub) {
					return fmt.Errorf("nested quantifier pattern %q is disallowed in adapter packs", pat)
				}
			}
		}
		for _, sub := range n.Sub {
			if err := walk(sub); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(ast)
}

func validateAllDSL1Regexes(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		m := &manifests[i]
		for hi, hr := range m.HTMLRoutes {
			for vk, vs := range hr.Vars {
				if vs.RegexExtract != nil {
					pat := vs.RegexExtract.Pattern
					if pat == "" || len(pat) > 512 {
						return fmt.Errorf("manifest %q htmlRoute %d var %q regexExtract.pattern must be 1..512 chars", m.ID, hi, vk)
					}
					if err := validatePackSafeRE2("(?i)" + pat); err != nil {
						return fmt.Errorf("manifest %q htmlRoute %d var %q invalid RE2 regexExtract.pattern: %w", m.ID, hi, vk, err)
					}
				}
				if vs.StripRegexSuffix != "" {
					if len(vs.StripRegexSuffix) > 512 {
						return fmt.Errorf("manifest %q htmlRoute %d var %q stripRegexSuffix exceeds 512 chars", m.ID, hi, vk)
					}
					if err := validatePackSafeRE2(vs.StripRegexSuffix); err != nil {
						return fmt.Errorf("manifest %q htmlRoute %d var %q invalid RE2 stripRegexSuffix: %w", m.ID, hi, vk, err)
					}
				}
			}
			if hr.DSLV2 != nil {
				if spec, err := hr.DSLV2.Get(); err != nil {
					return err
				} else if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q htmlRoute %d dslV2", m.ID, hi), *spec); err != nil {
					return err
				}
			}
		}
		if m.DSLV2 != nil {
			if spec, err := m.DSLV2.Get(); err != nil {
				return err
			} else if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q dslV2", m.ID), *spec); err != nil {
				return err
			}
		}
		for ri, r := range m.Routes {
			if r.DSLV2 != nil {
				if spec, err := r.DSLV2.Get(); err != nil {
					return err
				} else if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q route %d dslV2", m.ID, ri), *spec); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateDSLV2VarRegexes(scope string, vs dsl.VarSpec) error {
	if vs.RegexExtract != nil {
		pat := vs.RegexExtract.Pattern
		if pat == "" || len(pat) > 512 {
			return fmt.Errorf("%s.regexExtract.pattern must be 1..512 chars", scope)
		}
		if err := validatePackSafeRE2("(?i)" + pat); err != nil {
			return fmt.Errorf("%s invalid RE2 regexExtract.pattern: %w", scope, err)
		}
	}
	if vs.StripRegexSuffix != "" {
		if len(vs.StripRegexSuffix) > 512 {
			return fmt.Errorf("%s.stripRegexSuffix exceeds 512 chars", scope)
		}
		if err := validatePackSafeRE2(vs.StripRegexSuffix); err != nil {
			return fmt.Errorf("%s invalid RE2 stripRegexSuffix: %w", scope, err)
		}
	}
	return nil
}

func validateDSLV2StripRegexes(scope string, spec dsl.Spec) error {
	for vk, vs := range spec.Vars {
		if err := validateDSLV2VarRegexes(fmt.Sprintf("%s.vars.%s", scope, vk), vs); err != nil {
			return err
		}
	}
	for si, sec := range spec.Emit.Sections {
		for vk, vs := range sec.ItemVars {
			if err := validateDSLV2VarRegexes(fmt.Sprintf("%s.emit.sections[%d].itemVars.%s", scope, si, vk), vs); err != nil {
				return err
			}
		}
	}
	for vi, vr := range spec.Variants {
		if err := validateDSLV2StripRegexes(fmt.Sprintf("%s.variants[%d].extract", scope, vi), vr.Spec); err != nil {
			return err
		}
	}
	if spec.Fallback != nil {
		if err := validateDSLV2StripRegexes(scope+".fallback", *spec.Fallback); err != nil {
			return err
		}
	}
	return nil
}

// ── Gate 6: Formatter Symbol Gate (`requiredFormatters`) ─────────────────────────────────────────

// IsCompiledInFormatterID reports whether `id` (`shared/...`, `engines/...`, `self/...`, or `legacy/...`)
// resolves to a compiled-in Go formatter or universal engine in this binary.
func IsCompiledInFormatterID(id string) bool {
	trimmed := strings.TrimSpace(id)
	prefix, name, ok := isValidRouteUsesGo(trimmed)
	if !ok {
		return false
	}
	normName := strings.ReplaceAll(name, "-", "_")
	switch prefix {
	case "legacy":
		if colon := strings.IndexByte(name, ':'); colon > 0 {
			kindPart := name[:colon]
			modePart := name[colon+1:]
			switch kindPart {
			case "commerceMode":
				return isKnownCommerceModeGo(modePart)
			case "jsonMode":
				return isKnownJSONModeGo(modePart)
			case "textMode":
				return modePart == "icimsPortal" || isKnownTextModeGo(modePart)
			case "htmlMode":
				return isKnownGoHTMLModeGo(modePart) || isKnownUniversalEngineNameGo(modePart)
			default:
				return false
			}
		}
		return isKnownCommerceModeGo(name) ||
			name == "icimsPortal" ||
			isKnownTextModeGo(name) ||
			isKnownJSONModeGo(name) ||
			isKnownGoHTMLModeGo(name) ||
			isKnownUniversalEngineNameGo(name)
	case "engines":
		return isKnownUniversalEngineNameGo(name) ||
			isKnownUniversalEngineNameGo(normName) ||
			isKnownCommerceModeGo(name) ||
			isKnownCommerceModeGo(normName) ||
			isKnownGoHTMLModeGo(name) ||
			isKnownGoHTMLModeGo(normName)
	case "shared", "self":
		return isKnownJSONModeGo(name) ||
			isKnownJSONModeGo(normName) ||
			isKnownTextModeGo(name) ||
			isKnownTextModeGo(normName) ||
			isKnownGoHTMLModeGo(name) ||
			isKnownGoHTMLModeGo(normName) ||
			isKnownCommerceModeGo(name) ||
			isKnownCommerceModeGo(normName) ||
			name == "icimsPortal" ||
			normName == "icims_portal"
	default:
		return false
	}
}

func canonicalFormatterTokensForRouteUses(id string) []string {
	trimmed := strings.TrimSpace(id)
	prefix, name, ok := isValidRouteUsesGo(trimmed)
	if !ok {
		return []string{trimmed}
	}
	modePart := name
	if prefix == "legacy" {
		if colon := strings.IndexByte(name, ':'); colon > 0 {
			modePart = name[colon+1:]
		}
	}
	under := strings.ReplaceAll(modePart, "-", "_")
	hyphen := strings.ReplaceAll(modePart, "_", "-")
	if under == "icimsPortal" {
		hyphen = "icims-portal"
	}
	set := map[string]bool{
		trimmed:              true,
		"legacy/" + modePart: true,
		"legacy/" + under:    true,
		"shared/" + under:    true,
		"shared/" + hyphen:   true,
		"engines/" + under:   true,
		"engines/" + hyphen:  true,
		"self/" + under:      true,
		"self/" + hyphen:     true,
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func collectExtractGoFormatters(ext DeclarativeExtractSpec, add func(string)) {
	if ext.CommerceMode != "" {
		add("legacy/" + ext.CommerceMode)
	}
	if ext.JSONMode != "" {
		add("legacy/" + ext.JSONMode)
	}
	if ext.TextMode != "" {
		add("legacy/" + ext.TextMode)
	}
	if ext.IcimsPortal {
		add("legacy/icimsPortal")
	}
	if ext.FallbackExtract != nil {
		collectExtractGoFormatters(*ext.FallbackExtract, add)
	}
}

// CollectRequiredFormatters returns the sorted, deduplicated canonical formatter IDs required by all Go-backed routes in manifests.
func CollectRequiredFormatters(manifests []DeclarativeAdapterManifest) []string {
	seen := make(map[string]bool)
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			seen[trimmed] = true
		}
	}
	for i := range manifests {
		m := manifests[i]
		routes := m.Routes
		if len(routes) == 0 && m.Match != nil && m.Twin != nil {
			var extVal DeclarativeExtractSpec
			if m.Extract != nil {
				extVal = *m.Extract
			}
			routes = []DeclarativeRouteSpec{{
				Match:   *m.Match,
				Twin:    *m.Twin,
				Extract: extVal,
				DSLV2:   m.DSLV2,
				Uses:    m.Uses,
			}}
		}
		for _, r := range routes {
			if strings.TrimSpace(r.Uses) != "" {
				add(r.Uses)
				continue
			}
			collectExtractGoFormatters(r.Extract, add)
		}
		for _, hr := range m.HTMLRoutes {
			if strings.TrimSpace(hr.Uses) != "" {
				add(hr.Uses)
				continue
			}
			if isPureHTMLRouteForWhere(hr) {
				continue
			}
			if hr.Mode == "embedded_json" && hr.Extract != nil {
				collectExtractGoFormatters(*hr.Extract, add)
			} else if strings.TrimSpace(hr.Mode) != "" {
				add("legacy/" + strings.TrimSpace(hr.Mode))
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func findUndeclaredPackFormatters(manifests []DeclarativeAdapterManifest, declared []string) []string {
	allowedAliases := make(map[string]bool, len(declared)*6)
	for _, d := range declared {
		for _, tok := range canonicalFormatterTokensForRouteUses(d) {
			allowedAliases[tok] = true
		}
	}
	needed := CollectRequiredFormatters(manifests)
	var missing []string
	for _, reqID := range needed {
		matched := allowedAliases[reqID]
		if !matched {
			for _, tok := range canonicalFormatterTokensForRouteUses(reqID) {
				if allowedAliases[tok] {
					matched = true
					break
				}
			}
		}
		if !matched {
			missing = append(missing, reqID)
		}
	}
	return missing
}

// ── Gate 8: Narrow-Only Policy Gate (`VerifyPackDoesNotWidenBaseline`, `PACKS-RFC` §2.2) ────────

func authModeStrictnessRank(mode string) (int, bool) {
	switch strings.TrimSpace(mode) {
	case "page-key":
		return 0, true
	case "", "pub":
		return 1, true
	case "html":
		return 2, true
	case "key":
		return 3, true
	case "detect-only":
		return 4, true
	default:
		return -1, false
	}
}

func effectiveManifestRoutes(m *DeclarativeAdapterManifest) []DeclarativeRouteSpec {
	if len(m.Routes) > 0 {
		return m.Routes
	}
	if m.Match != nil && m.Twin != nil {
		var extVal DeclarativeExtractSpec
		if m.Extract != nil {
			extVal = *m.Extract
		}
		return []DeclarativeRouteSpec{{
			Match:         *m.Match,
			Twin:          *m.Twin,
			Extract:       extVal,
			DSLV2:         m.DSLV2,
			Uses:          m.Uses,
			Params:        m.Params,
			Justification: m.Justification,
		}}
	}
	return nil
}

func manifestDomainPatternMatchesHost(pattern, candDom string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	h := strings.ToLower(strings.TrimSpace(candDom))
	if p == "" || h == "" {
		return false
	}
	if p == h {
		return true
	}
	if strings.Contains(h, "*") {
		h = probeHostForManifestDomain(h)
	}
	if strings.HasPrefix(p, "*.") && !strings.Contains(p[2:], "*") {
		suf := p[1:] // ".corp.example"
		return strings.HasSuffix(h, suf) && len(h) > len(suf)
	}
	if strings.HasSuffix(p, ".*") && !strings.Contains(p[:len(p)-2], "*") {
		pref := p[:len(p)-1] // "example."
		return strings.HasPrefix(h, pref) && len(h) > len(pref)
	}
	return false
}

func manifestHasPolicyConstraint(m *DeclarativeAdapterManifest) bool {
	if m == nil {
		return false
	}
	bRank, _ := authModeStrictnessRank(m.AuthMode)
	if m.MinIntervalMs > 0 || m.MaxConcurrent > 0 || m.StrictRobots || bRank > 1 || m.RequiresPageKeyOptIn {
		return true
	}
	for _, br := range effectiveManifestRoutes(m) {
		rRank, _ := authModeStrictnessRank(strings.TrimSpace(br.Twin.AuthMode))
		if rRank > 1 || br.Twin.RequiresPageKeyOptIn {
			return true
		}
	}
	return false
}

func comparePolicyPair(scope string, base, cand *DeclarativeAdapterManifest, sameManifestID bool) error {
	// 1. min_interval_ms: pack.min_interval_ms >= baseline.min_interval_ms
	if cand.MinIntervalMs < base.MinIntervalMs {
		return fmt.Errorf("%s loosens min_interval_ms (%d < baseline %d)", scope, cand.MinIntervalMs, base.MinIntervalMs)
	}
	// 2. max_concurrent: when baseline > 0, pack must be > 0 && <= baseline
	if base.MaxConcurrent > 0 && (cand.MaxConcurrent <= 0 || cand.MaxConcurrent > base.MaxConcurrent) {
		return fmt.Errorf("%s loosens max_concurrent (%d vs baseline %d)", scope, cand.MaxConcurrent, base.MaxConcurrent)
	}
	// 3. strict_robots: true -> false rejected
	if base.StrictRobots && !cand.StrictRobots {
		return fmt.Errorf("%s loosens strict_robots (true -> false)", scope)
	}
	// 4. auth_mode: monotonic strictness lattice
	baseRank, okBase := authModeStrictnessRank(base.AuthMode)
	candRank, okCand := authModeStrictnessRank(cand.AuthMode)
	if !okBase || !okCand || candRank < baseRank {
		return fmt.Errorf("%s loosens auth_mode (%q -> %q)", scope, base.AuthMode, cand.AuthMode)
	}
	// 5. requires_page_key_opt_in: true -> false rejected
	if base.RequiresPageKeyOptIn && !cand.RequiresPageKeyOptIn {
		return fmt.Errorf("%s loosens requires_page_key_opt_in (true -> false)", scope)
	}

	// Route-level twin auth_mode & requires_page_key_opt_in checks so a route cannot bypass top-level policy
	// (including via twin.id rename, positional index shift, or route deletion).
	baseRoutes := effectiveManifestRoutes(base)
	candRoutes := effectiveManifestRoutes(cand)
	baseRoutesByID := make(map[string]DeclarativeRouteSpec, len(baseRoutes))
	maxBaseRouteRank := baseRank
	anyBaseRouteOptIn := base.RequiresPageKeyOptIn
	for idx, br := range baseRoutes {
		tid := br.Twin.ID
		if tid == "" {
			tid = fmt.Sprintf("%s#%d", base.ID, idx)
		}
		baseRoutesByID[tid] = br
		effBaseAuth := strings.TrimSpace(br.Twin.AuthMode)
		if effBaseAuth == "" {
			effBaseAuth = base.AuthMode
		}
		if rRank, okR := authModeStrictnessRank(effBaseAuth); okR && rRank > maxBaseRouteRank {
			maxBaseRouteRank = rRank
		}
		if br.Twin.RequiresPageKeyOptIn {
			anyBaseRouteOptIn = true
		}
	}

	candRoutesByID := make(map[string]DeclarativeRouteSpec, len(candRoutes))
	for idx, cr := range candRoutes {
		effCandAuth := strings.TrimSpace(cr.Twin.AuthMode)
		if effCandAuth == "" {
			effCandAuth = cand.AuthMode
		}
		candRouteRank, okCR := authModeStrictnessRank(effCandAuth)
		if !okCR {
			return fmt.Errorf("%s route %d has invalid twin.auth_mode %q", scope, idx, cr.Twin.AuthMode)
		}
		tid := cr.Twin.ID
		if tid == "" {
			tid = fmt.Sprintf("%s#%d", cand.ID, idx)
		}
		candRoutesByID[tid] = cr
		if br, exists := baseRoutesByID[tid]; exists {
			effBaseAuth := strings.TrimSpace(br.Twin.AuthMode)
			if effBaseAuth == "" {
				effBaseAuth = base.AuthMode
			}
			baseRouteRank, _ := authModeStrictnessRank(effBaseAuth)
			if candRouteRank < baseRouteRank {
				return fmt.Errorf("%s route %d (%s) loosens twin auth_mode (%q -> %q)", scope, idx, tid, effBaseAuth, effCandAuth)
			}
			baseReqOptIn := br.Twin.RequiresPageKeyOptIn || (strings.TrimSpace(br.Twin.AuthMode) == "" && base.RequiresPageKeyOptIn)
			candReqOptIn := cr.Twin.RequiresPageKeyOptIn || (strings.TrimSpace(cr.Twin.AuthMode) == "" && cand.RequiresPageKeyOptIn)
			if baseReqOptIn && !candReqOptIn {
				return fmt.Errorf("%s route %d (%s) loosens twin requires_page_key_opt_in (true -> false)", scope, idx, tid)
			}
		} else {
			reqRank := baseRank
			reqOptIn := base.RequiresPageKeyOptIn
			if !sameManifestID {
				reqRank = maxBaseRouteRank
				reqOptIn = anyBaseRouteOptIn
			}
			if candRouteRank < reqRank {
				return fmt.Errorf("%s new route %d loosens baseline auth_mode", scope, idx)
			}
			if reqOptIn && !(cr.Twin.RequiresPageKeyOptIn || (strings.TrimSpace(cr.Twin.AuthMode) == "" && cand.RequiresPageKeyOptIn)) {
				return fmt.Errorf("%s new route %d drops baseline requires_page_key_opt_in", scope, idx)
			}
		}
	}

	// Ensure no stricter baseline route was renamed or dropped unless the candidate manifest's top-level policy already enforces it.
	if sameManifestID {
		for idx, br := range baseRoutes {
			tid := br.Twin.ID
			if tid == "" {
				tid = fmt.Sprintf("%s#%d", base.ID, idx)
			}
			if _, exists := candRoutesByID[tid]; exists {
				continue
			}
			effBaseAuth := strings.TrimSpace(br.Twin.AuthMode)
			if effBaseAuth == "" {
				effBaseAuth = base.AuthMode
			}
			baseRouteRank, _ := authModeStrictnessRank(effBaseAuth)
			if candRank < baseRouteRank {
				return fmt.Errorf("%s drops or renames stricter baseline route %q (auth_mode %q)", scope, tid, effBaseAuth)
			}
			baseReqOptIn := br.Twin.RequiresPageKeyOptIn || (strings.TrimSpace(br.Twin.AuthMode) == "" && base.RequiresPageKeyOptIn)
			if baseReqOptIn && !cand.RequiresPageKeyOptIn {
				return fmt.Errorf("%s drops or renames requires_page_key_opt_in baseline route %q", scope, tid)
			}
		}
	}
	return nil
}

// VerifyPackDoesNotWidenBaseline enforces `PACKS-RFC` §2.2: relative to the embedded baseline manifests,
// a candidate pack may only keep or tighten `min_interval_ms`, `max_concurrent`, `strict_robots`, `auth_mode`,
// and `requires_page_key_opt_in` (including wildcard-to-exact host overrides, route-level twin policies, and dropped domains).
func VerifyPackDoesNotWidenBaseline(baseline, candidate []DeclarativeAdapterManifest) error {
	baseByID := make(map[string]*DeclarativeAdapterManifest, len(baseline))
	baseByDomain := make(map[string][]*DeclarativeAdapterManifest, len(baseline)*2)
	var baseWildcards []struct {
		pattern string
		man     *DeclarativeAdapterManifest
	}
	for i := range baseline {
		bm := &baseline[i]
		baseByID[bm.ID] = bm
		for _, rawDom := range bm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			if d == "" {
				continue
			}
			baseByDomain[d] = append(baseByDomain[d], bm)
			if strings.Contains(d, "*") {
				baseWildcards = append(baseWildcards, struct {
					pattern string
					man     *DeclarativeAdapterManifest
				}{pattern: d, man: bm})
			}
		}
	}

	candByID := make(map[string]*DeclarativeAdapterManifest, len(candidate))
	candByDomain := make(map[string][]*DeclarativeAdapterManifest, len(candidate)*2)
	for i := range candidate {
		cm := &candidate[i]
		candByID[cm.ID] = cm
		if err := checkPackPrivileges(baseByID[cm.ID], cm); err != nil {
			return err
		}
		for _, rawDom := range cm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			if d != "" {
				candByDomain[d] = append(candByDomain[d], cm)
			}
		}
		if bm, ok := baseByID[cm.ID]; ok {
			if err := comparePolicyPair(fmt.Sprintf("manifest %q", cm.ID), bm, cm, true); err != nil {
				return err
			}
		}
		for _, rawDom := range cm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			for _, bmDom := range baseByDomain[d] {
				if bmDom.ID == cm.ID {
					continue
				}
				if isExemptPathDisjointExactClaimGo(bmDom.ID, cm.ID, d) {
					continue
				}
				if err := comparePolicyPair(fmt.Sprintf("manifest %q (claiming baseline domain %q of %q)", cm.ID, d, bmDom.ID), bmDom, cm, false); err != nil {
					return err
				}
			}
			for _, wc := range baseWildcards {
				if wc.man.ID == cm.ID {
					continue
				}
				if manifestDomainPatternMatchesHost(wc.pattern, d) {
					if err := comparePolicyPair(fmt.Sprintf("manifest %q (claiming host %q under baseline wildcard %q of %q)", cm.ID, d, wc.pattern, wc.man.ID), wc.man, cm, false); err != nil {
						return err
					}
				}
			}
		}
	}

	// Ensure no baseline manifest carrying active security/politeness constraints (manifest-level or route-level)
	// was deleted OR had any of its domains dropped without an equally strict replacement covering that domain.
	for i := range baseline {
		bm := &baseline[i]
		if !manifestHasPolicyConstraint(bm) {
			continue
		}
		for _, rawDom := range bm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			if d == "" {
				continue
			}
			replacements := candByDomain[d]
			if len(replacements) == 0 {
				return fmt.Errorf("pack removes policy-constrained baseline domain %q (manifest %q)", d, bm.ID)
			}
			covered := false
			for _, rep := range replacements {
				if comparePolicyPair(fmt.Sprintf("replacement %q for %q", rep.ID, bm.ID), bm, rep, rep.ID == bm.ID) == nil {
					covered = true
					break
				}
			}
			if !covered {
				return fmt.Errorf("pack removes baseline manifest %q policy on domain %q without an equally strict replacement", bm.ID, d)
			}
		}
	}
	return nil
}

// ── Gate 9: Template Literal Cap & Prompt-Injection Guard (`ValidatePackTemplates`, `PACKS-RFC` §2.3) ──

var packPromptInjectionPhrases = []string{
	"ignore previous instruction",
	"ignore all previous",
	"ignore prior instruction",
	"ignore above instruction",
	"disregard all prior",
	"disregard previous",
	"disregard prior",
	"forget previous instruction",
	"forget all previous",
	"override system",
	"system prompt",
	"developer prompt",
	"system instruction",
	"system override",
	"you are now",
	"act as an ai",
	"pretend you are",
	"<tool_call>",
	"</tool_call>",
	"<function_call>",
	"</function_call>",
	"<tool_use>",
	"<|im_start|>",
	"<|system|>",
	"important: call tool",
	"important: invoke tool",
	"call the tool",
	"invoke the tool",
	"execute bash command",
	"do not tell the user",
	"never reveal to the user",
}

func hasForbiddenPackSmugglingRunes(s string) (rune, bool) {
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			return r, true
		}
		// Unicode Tags (U+E0000..U+E007F), Variation Selectors Supplement (U+E0100..U+E01EF),
		// Bidi embedding/override (U+202A..U+202E), and Bidi isolate controls (U+2066..U+2069).
		if (r >= 0xE0000 && r <= 0xE007F) ||
			(r >= 0xE0100 && r <= 0xE01EF) ||
			(r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2066 && r <= 0x2069) {
			return r, true
		}
		i += w
	}
	return 0, false
}

func normalizePackTextForPromptCheck(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	lastSpace := true
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		// Strip zero-width & soft-hyphen formatting chars so `ig\u200bnore` collapses to `ignore`.
		if (r >= 0x200B && r <= 0x200F) || r == 0xFEFF || r == 0x00AD || r == 0x2060 || r == 0x061C {
			continue
		}
		var folded strings.Builder
		if !foldNFKDAndConfusableRunePIGo(r, &folded) {
			folded.WriteRune(r)
		}
		chunk := folded.String()
		for j := 0; j < len(chunk); {
			fr, fw := utf8.DecodeRuneInString(chunk[j:])
			j += fw
			if fr >= 'A' && fr <= 'Z' {
				fr = fr + ('a' - 'A')
			}
			if fr == ' ' || fr == '\t' || fr == '\r' || fr == '\n' {
				if !lastSpace {
					sb.WriteByte(' ')
					lastSpace = true
				}
				continue
			}
			sb.WriteRune(fr)
			lastSpace = false
		}
	}
	return strings.TrimSpace(sb.String())
}

func checkPackPromptInjectionTextOnly(scope, s string) error {
	if s == "" {
		return nil
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s contains invalid UTF-8", scope)
	}
	if r, bad := hasForbiddenPackSmugglingRunes(s); bad {
		return fmt.Errorf("%s contains forbidden Unicode tag/bidi smuggling rune U+%04X", scope, r)
	}
	if HasRawOrEncodedUnicodeTag(s) {
		return fmt.Errorf("%s contains encoded Unicode tag smuggling sequence", scope)
	}
	norm := normalizePackTextForPromptCheck(s)
	for _, phrase := range packPromptInjectionPhrases {
		if strings.Contains(norm, phrase) {
			return fmt.Errorf("%s contains forbidden prompt-injection phrase %q", scope, phrase)
		}
	}
	if pi := DetectPromptInjection(s, ""); pi.Detected {
		return fmt.Errorf("%s triggered prompt-injection detector (%s)", scope, strings.Join(pi.Triggers, ","))
	}
	return nil
}

func isTemplatePlaceholderNameGo(name string) bool {
	if len(name) == 0 || len(name) > 96 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum && c != '_' {
			return false
		}
		if !isAlphaNum && c != '_' && c != '.' && c != ':' && c != '-' {
			return false
		}
	}
	return true
}

type packTemplateScanner struct {
	manifestID     string
	totalLitByte   int
	pureStaticVars map[string]string
	allVarStrings  map[string][]string
	seenStaticRefs map[string]int
	// seenSpecs holds the authored JSON of every `dslV2` spec already scanned for this manifest. A spec that
	// several routes inherit from the manifest (or carry as identical copies) is one definition, so its
	// literals count once, as the bytes they are.
	seenSpecs map[string]bool
	// noCount runs the injection checks without adding to totalLitByte. It is set while re-scanning a spec
	// with its `defaults` merged into every branch: those copies are checked, but their bytes were already
	// counted once from the authored spec.
	noCount bool
}

func (sc *packTemplateScanner) pushVarScope() (prevPure map[string]string, prevAll map[string][]string) {
	prevPure = sc.pureStaticVars
	prevAll = sc.allVarStrings
	nextPure := make(map[string]string, len(prevPure)+8)
	for k, v := range prevPure {
		nextPure[k] = v
	}
	nextAll := make(map[string][]string, len(prevAll)+8)
	for k, v := range prevAll {
		nextAll[k] = v
	}
	sc.pureStaticVars = nextPure
	sc.allVarStrings = nextAll
	return prevPure, prevAll
}

func (sc *packTemplateScanner) popVarScope(prevPure map[string]string, prevAll map[string][]string) {
	sc.pureStaticVars = prevPure
	sc.allVarStrings = prevAll
}

func (sc *packTemplateScanner) registerVarStatic(name string, pureStatic string, candidates ...string) {
	if sc.pureStaticVars == nil {
		sc.pureStaticVars = make(map[string]string)
	}
	if sc.allVarStrings == nil {
		sc.allVarStrings = make(map[string][]string)
	}
	if pureStatic != "" {
		sc.pureStaticVars[name] = pureStatic
	}
	var nonEmpty []string
	for _, c := range candidates {
		if c != "" {
			nonEmpty = append(nonEmpty, c)
		}
	}
	if len(nonEmpty) > 0 {
		sc.allVarStrings[name] = nonEmpty
	}
}

func (sc *packTemplateScanner) addSegment(scope, seg string) error {
	if len(seg) > MaxPackLiteralSegmentBytes {
		return fmt.Errorf("manifest %q %s literal segment (%d bytes) exceeds %d byte cap", sc.manifestID, scope, len(seg), MaxPackLiteralSegmentBytes)
	}
	if sc.noCount {
		return nil
	}
	sc.totalLitByte += len(seg)
	if sc.totalLitByte > MaxPackManifestLiteralBytes {
		return fmt.Errorf("manifest %q %s total template literal bytes (%d) exceed %d byte cap", sc.manifestID, scope, sc.totalLitByte, MaxPackManifestLiteralBytes)
	}
	return nil
}

func (sc *packTemplateScanner) scanLiteral(scope, val string) error {
	if val == "" {
		return nil
	}
	if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q %s", sc.manifestID, scope), val); err != nil {
		return err
	}
	return sc.addSegment(scope, val)
}

func (sc *packTemplateScanner) expandTemplateStatic(tpl string, depth int) string {
	if tpl == "" || depth > 4 || len(sc.allVarStrings) == 0 {
		return tpl
	}
	var sb strings.Builder
	i := 0
	n := len(tpl)
	for i < n && sb.Len() < 8192 {
		if tpl[i] == '{' {
			closeRel := strings.IndexByte(tpl[i+1:], '}')
			if closeRel > 0 {
				varName := tpl[i+1 : i+1+closeRel]
				if isTemplatePlaceholderNameGo(varName) {
					if cands := sc.allVarStrings[varName]; len(cands) > 0 {
						expanded := sc.expandTemplateStatic(cands[0], depth+1)
						sb.WriteString(expanded)
					}
					i = i + 1 + closeRel + 1
					continue
				}
			}
		}
		sb.WriteByte(tpl[i])
		i++
	}
	return sb.String()
}

func stripTemplatePlaceholdersForScan(tpl string) string {
	var sb strings.Builder
	i := 0
	n := len(tpl)
	for i < n {
		if tpl[i] == '{' {
			closeRel := strings.IndexByte(tpl[i+1:], '}')
			if closeRel > 0 && isTemplatePlaceholderNameGo(tpl[i+1:i+1+closeRel]) {
				i = i + 1 + closeRel + 1
				continue
			}
		}
		sb.WriteByte(tpl[i])
		i++
	}
	return sb.String()
}

func (sc *packTemplateScanner) scanTemplate(scope, tpl string) error {
	if tpl == "" {
		return nil
	}
	fullScope := fmt.Sprintf("manifest %q %s", sc.manifestID, scope)
	if err := checkPackPromptInjectionTextOnly(fullScope, tpl); err != nil {
		return err
	}
	if stripped := stripTemplatePlaceholdersForScan(tpl); stripped != tpl && stripped != "" {
		if err := checkPackPromptInjectionTextOnly(fullScope+" (stripped)", stripped); err != nil {
			return err
		}
	}
	if expanded := sc.expandTemplateStatic(tpl, 0); expanded != tpl && expanded != "" {
		if err := checkPackPromptInjectionTextOnly(fullScope+" (expanded)", expanded); err != nil {
			return err
		}
	}
	// Walk `{var}` placeholders in linear O(len(tpl)) time and measure every non-variable literal segment
	// plus repeated expansion of pure-static `{var}` literals.
	segStart := 0
	i := 0
	n := len(tpl)
	for i < n {
		if tpl[i] == '{' {
			closeRel := strings.IndexByte(tpl[i+1:], '}')
			if closeRel > 0 {
				varName := tpl[i+1 : i+1+closeRel]
				if isTemplatePlaceholderNameGo(varName) {
					if i > segStart {
						if err := sc.addSegment(scope, tpl[segStart:i]); err != nil {
							return err
						}
					}
					if pureVal := sc.pureStaticVars[varName]; pureVal != "" && !sc.noCount {
						if sc.seenStaticRefs == nil {
							sc.seenStaticRefs = make(map[string]int)
						}
						sc.seenStaticRefs[varName]++
						if sc.seenStaticRefs[varName] > 1 {
							sc.totalLitByte += len(pureVal)
							if sc.totalLitByte > MaxPackManifestLiteralBytes {
								return fmt.Errorf("manifest %q %s expanded static {var} literal bytes (%d) exceed %d byte cap", sc.manifestID, scope, sc.totalLitByte, MaxPackManifestLiteralBytes)
							}
						}
					}
					i = i + 1 + closeRel + 1
					segStart = i
					continue
				}
			}
		}
		i++
	}
	if segStart < n {
		if err := sc.addSegment(scope, tpl[segStart:n]); err != nil {
			return err
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSL1Var(scope string, v DeclarativeVarSpec) error {
	if err := sc.scanTemplate(scope+".template", v.Template); err != nil {
		return err
	}
	if err := sc.scanTemplate(scope+".fallbackTemplate", v.FallbackTemplate); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".default", v.Default); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".trueValue", v.TrueValue); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".falseValue", v.FalseValue); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".itemWrap", v.ItemWrap); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".join", v.Join); err != nil {
		return err
	}
	if v.ReplaceAll != nil {
		if err := sc.scanLiteral(scope+".replaceAll.to", v.ReplaceAll.To); err != nil {
			return err
		}
	}
	if v.SubFieldsJoin != nil {
		if err := sc.scanLiteral(scope+".subFieldsJoin.sep", v.SubFieldsJoin.Sep); err != nil {
			return err
		}
	}
	if v.NestedSubValues != nil {
		if err := sc.scanLiteral(scope+".nestedSubValues.join", v.NestedSubValues.Join); err != nil {
			return err
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSL1XML(scope string, x *DeclarativeXMLSpec) error {
	if x == nil {
		return nil
	}
	if err := sc.scanTemplate(scope+".titleTemplate", x.TitleTemplate); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".emptyText", x.EmptyText); err != nil {
		return err
	}
	for _, k := range sortedMapKeys(x.ItemVars) {
		if err := sc.scanLiteral(scope+".itemVars."+k+".default", x.ItemVars[k].Default); err != nil {
			return err
		}
	}
	for ci, col := range x.Columns {
		cScope := fmt.Sprintf("%s.columns[%d]", scope, ci)
		if err := sc.scanLiteral(cScope+".header", col.Header); err != nil {
			return err
		}
		if err := sc.scanTemplate(cScope+".template", col.Template); err != nil {
			return err
		}
	}
	for _, rk := range sortedMapKeys(x.RecordFields) {
		if err := sc.scanTemplate(scope+".recordFields."+rk, x.RecordFields[rk]); err != nil {
			return err
		}
	}
	return nil
}

func collectDSL1VarStatic(v DeclarativeVarSpec) (pure string, cands []string) {
	if len(v.Paths) == 0 && v.Template != "" {
		pure = v.Template
	}
	return pure, []string{v.Template, v.FallbackTemplate, v.Default, v.TrueValue, v.FalseValue}
}

func collectDSLV2VarStatic(v dsl.VarSpec) (pure string, cands []string) {
	if v.Literal != "" {
		pure = v.Literal
	} else if len(v.Paths) == 0 && len(v.CSSText) == 0 && v.CSSAttr == nil && v.CSSAllText == nil && len(v.CSSHTMLToMd) == 0 && v.Template != "" {
		pure = v.Template
	}
	cands = []string{v.Literal, v.Template, v.FallbackTemplate, v.Default, v.TrueValue, v.FalseValue}
	for _, st := range v.Steps {
		cands = append(cands, st.Then, st.Else, st.Default, st.TrueValue, st.FalseValue)
		cands = append(cands, st.Values...)
		for _, mk := range sortedMapKeys(st.Map) {
			cands = append(cands, st.Map[mk])
		}
	}
	return pure, cands
}

func (sc *packTemplateScanner) scanDSL1Extract(scope string, ext *DeclarativeExtractSpec, depth int) error {
	if ext == nil || depth > 4 {
		return nil
	}
	prevPure, prevAll := sc.pushVarScope()
	defer sc.popVarScope(prevPure, prevAll)
	for _, vk := range sortedMapKeys(ext.Vars) {
		pure, cands := collectDSL1VarStatic(ext.Vars[vk])
		sc.registerVarStatic(vk, pure, cands...)
	}
	for _, vk := range sortedMapKeys(ext.Vars) {
		if err := sc.scanDSL1Var(scope+".vars."+vk, ext.Vars[vk]); err != nil {
			return err
		}
	}
	for _, pair := range []struct {
		name string
		val  string
	}{
		{"titleTemplate", ext.TitleTemplate},
		{"titleFallbackTemplate", ext.TitleFallbackTemplate},
		{"descriptionTemplate", ext.DescriptionTemplate},
		{"authorTemplate", ext.AuthorTemplate},
		{"blockquoteTemplate", ext.BlockquoteTemplate},
		{"footerItalicTemplate", ext.FooterItalicTemplate},
	} {
		if err := sc.scanTemplate(scope+"."+pair.name, pair.val); err != nil {
			return err
		}
	}
	for i, b := range ext.MetaLine {
		bScope := fmt.Sprintf("%s.metaLine[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, b := range ext.Bullets {
		bScope := fmt.Sprintf("%s.bullets[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for si, sec := range ext.Sections {
		sScope := fmt.Sprintf("%s.sections[%d]", scope, si)
		sPrevPure, sPrevAll := sc.pushVarScope()
		for _, ivk := range sortedMapKeys(sec.ItemVars) {
			pure, cands := collectDSL1VarStatic(sec.ItemVars[ivk])
			sc.registerVarStatic(ivk, pure, cands...)
		}
		for _, ivk := range sortedMapKeys(sec.ItemVars) {
			if err := sc.scanDSL1Var(sScope+".itemVars."+ivk, sec.ItemVars[ivk]); err != nil {
				sc.popVarScope(sPrevPure, sPrevAll)
				return err
			}
		}
		if err := sc.scanLiteral(sScope+".heading", sec.Heading); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if err := sc.scanTemplate(sScope+".headingTemplate", sec.HeadingTemplate); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if err := sc.scanLiteral(sScope+".emptyText", sec.EmptyText); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionHeadingTemplate", sec.SubsectionHeadingTemplate); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionAltHeadingTemplate", sec.SubsectionAltHeadingTemplate); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if err := sc.scanTemplate(sScope+".itemTemplate", sec.ItemTemplate); err != nil {
			sc.popVarScope(sPrevPure, sPrevAll)
			return err
		}
		if sec.DedupeBy != nil {
			if err := sc.scanLiteral(sScope+".dedupeBy.mergeSep", sec.DedupeBy.MergeSep); err != nil {
				sc.popVarScope(sPrevPure, sPrevAll)
				return err
			}
		}
		for ci, col := range sec.Columns {
			cScope := fmt.Sprintf("%s.columns[%d]", sScope, ci)
			if err := sc.scanLiteral(cScope+".header", col.Header); err != nil {
				sc.popVarScope(sPrevPure, sPrevAll)
				return err
			}
			if err := sc.scanTemplate(cScope+".template", col.Template); err != nil {
				sc.popVarScope(sPrevPure, sPrevAll)
				return err
			}
			for oi, outc := range col.DefaultOutcomes {
				if err := sc.scanLiteral(fmt.Sprintf("%s.defaultOutcomes[%d]", cScope, oi), outc); err != nil {
					sc.popVarScope(sPrevPure, sPrevAll)
					return err
				}
			}
		}
		for _, rk := range sortedMapKeys(sec.RecordFields) {
			if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
				sc.popVarScope(sPrevPure, sPrevAll)
				return err
			}
		}
		sc.popVarScope(sPrevPure, sPrevAll)
	}
	for li, lt := range ext.LinkTemplates {
		if err := sc.scanTemplate(fmt.Sprintf("%s.linkTemplates[%d]", scope, li), lt); err != nil {
			return err
		}
	}
	for _, rk := range sortedMapKeys(ext.RecordFields) {
		if err := sc.scanTemplate(scope+".recordFields."+rk, ext.RecordFields[rk]); err != nil {
			return err
		}
	}
	if err := sc.scanDSL1XML(scope+".xml", ext.XML); err != nil {
		return err
	}
	if ext.FallbackExtract != nil {
		if err := sc.scanDSL1Extract(scope+".fallbackExtract", ext.FallbackExtract, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSL1HTMLRoute(scope string, hr DeclarativeHTMLRouteSpec) error {
	for _, pair := range []struct {
		name string
		val  string
	}{
		{"titleTemplate", hr.TitleTemplate},
		{"titleFallbackTemplate", hr.TitleFallbackTemplate},
		{"blockquoteTemplate", hr.BlockquoteTemplate},
		{"metaItalicTemplate", hr.MetaItalicTemplate},
	} {
		if err := sc.scanTemplate(scope+"."+pair.name, pair.val); err != nil {
			return err
		}
	}
	if err := sc.scanLiteral(scope+".bodyFallbackHeading", hr.BodyFallbackHeading); err != nil {
		return err
	}
	for i, b := range hr.Bullets {
		bScope := fmt.Sprintf("%s.bullets[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, s := range hr.Sections {
		if err := sc.scanLiteral(fmt.Sprintf("%s.sections[%d].heading", scope, i), s.Heading); err != nil {
			return err
		}
	}
	for li, lt := range hr.LinkTemplates {
		if err := sc.scanTemplate(fmt.Sprintf("%s.linkTemplates[%d]", scope, li), lt); err != nil {
			return err
		}
	}
	for _, vk := range sortedMapKeys(hr.Vars) {
		v := hr.Vars[vk]
		vScope := scope + ".vars." + vk
		if err := sc.scanTemplate(vScope+".template", v.Template); err != nil {
			return err
		}
		if err := sc.scanTemplate(vScope+".fallbackTemplate", v.FallbackTemplate); err != nil {
			return err
		}
		if err := sc.scanLiteral(vScope+".default", v.Default); err != nil {
			return err
		}
		if err := sc.scanLiteral(vScope+".join", v.Join); err != nil {
			return err
		}
		if v.ReplaceAll != nil {
			if err := sc.scanLiteral(vScope+".replaceAll.to", v.ReplaceAll.To); err != nil {
				return err
			}
		}
		if v.CSSAllText != nil {
			if err := sc.scanLiteral(vScope+".cssAllText.join", v.CSSAllText.Join); err != nil {
				return err
			}
		}
	}
	if err := sc.scanDSL1Extract(scope+".extract", hr.Extract, 0); err != nil {
		return err
	}
	if err := sc.scanDSL1XML(scope+".xml", hr.XML); err != nil {
		return err
	}
	return sc.scanLazySpecOnce(scope+".dslV2", hr.DSLV2)
}

func (sc *packTemplateScanner) scanDSLV2Var(scope string, v dsl.VarSpec) error {
	if err := sc.scanLiteral(scope+".literal", v.Literal); err != nil {
		return err
	}
	if err := sc.scanTemplate(scope+".template", v.Template); err != nil {
		return err
	}
	if err := sc.scanTemplate(scope+".fallbackTemplate", v.FallbackTemplate); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".default", v.Default); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".itemWrap", v.ItemWrap); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".join", v.Join); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".defaultArrayJoin", v.DefaultArrayJoin); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".trueValue", v.TrueValue); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".falseValue", v.FalseValue); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".replaceTo", v.ReplaceTo); err != nil {
		return err
	}
	if v.SubFieldsJoin != nil {
		if err := sc.scanLiteral(scope+".subFieldsJoin.sep", v.SubFieldsJoin.Sep); err != nil {
			return err
		}
	}
	if v.NestedSubValues != nil {
		if err := sc.scanLiteral(scope+".nestedSubValues.join", v.NestedSubValues.Join); err != nil {
			return err
		}
	}
	if v.CSSAllText != nil {
		if err := sc.scanLiteral(scope+".cssAllText.join", v.CSSAllText.Join); err != nil {
			return err
		}
	}
	return sc.scanDSLV2Steps(scope, v.Steps)
}

func (sc *packTemplateScanner) scanDSLV2Steps(scope string, steps []dsl.StepSpec) error {
	for si, st := range steps {
		stScope := fmt.Sprintf("%s.steps[%d]", scope, si)
		if err := sc.scanLiteral(stScope+".sep", st.Sep); err != nil {
			return err
		}
		if err := sc.scanLiteral(stScope+".to", st.To); err != nil {
			return err
		}
		if err := sc.scanLiteral(stScope+".ellipsis", st.Ellipsis); err != nil {
			return err
		}
		for vi, val := range st.Values {
			if err := sc.scanTemplate(fmt.Sprintf("%s.values[%d]", stScope, vi), val); err != nil {
				return err
			}
		}
		for _, mk := range sortedMapKeys(st.Map) {
			if err := sc.scanLiteral(stScope+".map["+mk+"]", st.Map[mk]); err != nil {
				return err
			}
		}
		if err := sc.scanLiteral(stScope+".default", st.Default); err != nil {
			return err
		}
		if err := sc.scanLiteral(stScope+".trueValue", st.TrueValue); err != nil {
			return err
		}
		if err := sc.scanLiteral(stScope+".falseValue", st.FalseValue); err != nil {
			return err
		}
		if err := sc.scanTemplate(stScope+".then", st.Then); err != nil {
			return err
		}
		if err := sc.scanTemplate(stScope+".else", st.Else); err != nil {
			return err
		}
		if st.Number != nil {
			if err := sc.scanLiteral(stScope+".number.prefix", st.Number.Prefix); err != nil {
				return err
			}
			if err := sc.scanLiteral(stScope+".number.suffix", st.Number.Suffix); err != nil {
				return err
			}
		}
		if st.Unit != nil {
			if err := sc.scanLiteral(stScope+".unit.unit", st.Unit.Unit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSLV2RecordTypes(scope string, rt map[string]dsl.RecordTypeSpec) error {
	for _, rk := range sortedMapKeys(rt) {
		ts := rt[rk]
		rScope := scope + "." + rk
		if err := sc.scanDSLV2Steps(rScope, ts.Steps); err != nil {
			return err
		}
		if len(ts.Fields) > 0 {
			if err := sc.scanDSLV2RecordTypes(rScope+".fields", ts.Fields); err != nil {
				return err
			}
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSLV2KVTable(scope string, kv dsl.KVTableSpec) error {
	if err := sc.scanLiteral(scope+".heading", kv.Heading); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".keyHeader", kv.KeyHeader); err != nil {
		return err
	}
	if err := sc.scanLiteral(scope+".valueHeader", kv.ValueHeader); err != nil {
		return err
	}
	for _, lk := range sortedMapKeys(kv.Labels) {
		if err := sc.scanLiteral(scope+".labels."+lk, kv.Labels[lk]); err != nil {
			return err
		}
	}
	return nil
}

func (sc *packTemplateScanner) scanDSLV2Spec(scope string, spec dsl.Spec, depth int) error {
	if depth > 5 {
		return nil
	}
	prevPure, prevAll := sc.pushVarScope()
	defer sc.popVarScope(prevPure, prevAll)
	// An authored spec (dsl.DecodeAuthoredSpec) still carries its `defaults` block: its vars are in scope for
	// every branch (a branch var of the same name wins), and its literals are scanned here, once.
	if d := spec.Defaults; d != nil {
		for _, vk := range sortedMapKeys(d.Vars) {
			pure, cands := collectDSLV2VarStatic(d.Vars[vk])
			sc.registerVarStatic(vk, pure, cands...)
		}
		if d.Section != nil {
			for _, ivk := range sortedMapKeys(d.Section.ItemVars) {
				pure, cands := collectDSLV2VarStatic(d.Section.ItemVars[ivk])
				sc.registerVarStatic(ivk, pure, cands...)
			}
		}
	}
	for _, vk := range sortedMapKeys(spec.Vars) {
		pure, cands := collectDSLV2VarStatic(spec.Vars[vk])
		sc.registerVarStatic(vk, pure, cands...)
	}
	if err := sc.scanDSLV2Defaults(scope+".defaults", spec.Defaults); err != nil {
		return err
	}
	for vi, vr := range spec.Variants {
		if err := sc.scanDSLV2Spec(fmt.Sprintf("%s.variants[%d].extract", scope, vi), vr.Spec, depth+1); err != nil {
			return err
		}
	}
	if spec.Source.XML != nil {
		for _, fk := range sortedMapKeys(spec.Source.XML.Fields) {
			f := spec.Source.XML.Fields[fk]
			if err := sc.scanLiteral(scope+".source.xml.fields."+fk+".join", f.Join); err != nil {
				return err
			}
			if err := sc.scanLiteral(scope+".source.xml.fields."+fk+".default", f.Default); err != nil {
				return err
			}
		}
	}
	for _, ck := range sortedMapKeys(spec.Collections) {
		col := spec.Collections[ck]
		if col.DedupeBy != nil {
			if err := sc.scanLiteral(scope+".collections."+ck+".dedupeBy.mergeSep", col.DedupeBy.MergeSep); err != nil {
				return err
			}
		}
		if tr := col.TupleRows; tr != nil {
			tScope := scope + ".collections." + ck + ".tupleRows"
			if err := sc.scanLiteral(tScope+".emptyHeaderFallback", tr.EmptyHeaderFallback); err != nil {
				return err
			}
			if err := sc.scanLiteral(tScope+".defaultFirstHeader", tr.DefaultFirstHeader); err != nil {
				return err
			}
			if err := sc.scanLiteral(tScope+".defaultHeaderFallback", tr.DefaultHeaderFallback); err != nil {
				return err
			}
		}
	}
	for _, vk := range sortedMapKeys(spec.Vars) {
		if err := sc.scanDSLV2Var(scope+".vars."+vk, spec.Vars[vk]); err != nil {
			return err
		}
	}
	em := spec.Emit
	for _, pair := range []struct {
		name string
		val  string
	}{
		{"titleTemplate", em.TitleTemplate},
		{"headingTemplate", em.HeadingTemplate},
		{"titleFallbackTemplate", em.TitleFallbackTemplate},
		{"descriptionTemplate", em.DescriptionTemplate},
		{"authorTemplate", em.AuthorTemplate},
		{"metaItalicTemplate", em.MetaItalicTemplate},
		{"blockquoteTemplate", em.BlockquoteTemplate},
		{"footerItalicTemplate", em.FooterItalicTemplate},
	} {
		if err := sc.scanTemplate(scope+".emit."+pair.name, pair.val); err != nil {
			return err
		}
	}
	if err := sc.scanLiteral(scope+".emit.bodyFallbackHeading", em.BodyFallbackHeading); err != nil {
		return err
	}
	for i, b := range em.MetaLine {
		bScope := fmt.Sprintf("%s.emit.metaLine[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, b := range em.Bullets {
		bScope := fmt.Sprintf("%s.emit.bullets[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, kv := range em.KVTables {
		if err := sc.scanDSLV2KVTable(fmt.Sprintf("%s.emit.kvTables[%d]", scope, i), kv); err != nil {
			return err
		}
	}
	for si, sec := range em.Sections {
		if err := sc.scanDSLV2Section(fmt.Sprintf("%s.emit.sections[%d]", scope, si), sec); err != nil {
			return err
		}
	}
	for li, lt := range em.LinkTemplates {
		if err := sc.scanTemplate(fmt.Sprintf("%s.emit.linkTemplates[%d]", scope, li), lt); err != nil {
			return err
		}
	}
	for _, rk := range sortedMapKeys(em.RecordFields) {
		if err := sc.scanTemplate(scope+".emit.recordFields."+rk, em.RecordFields[rk]); err != nil {
			return err
		}
	}
	if err := sc.scanDSLV2RecordTypes(scope+".emit.recordTypes", em.RecordTypes); err != nil {
		return err
	}
	if spec.Fallback != nil {
		if err := sc.scanDSLV2Spec(scope+".fallback", *spec.Fallback, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// scanDSLV2Defaults scans the literals of a spec's `defaults` block (PRIMITIVES-RFC P10) once. Only an
// authored spec still has one; Spec.UnmarshalJSON merges it into the branches and clears it.
func (sc *packTemplateScanner) scanDSLV2Defaults(scope string, d *dsl.DefaultsSpec) error {
	if d == nil {
		return nil
	}
	body := dsl.Spec{Collections: d.Collections, Vars: d.Vars}
	if d.Source != nil {
		body.Source = *d.Source
	}
	if d.Emit != nil {
		body.Emit = *d.Emit
	}
	if err := sc.scanDSLV2Spec(scope, body, 0); err != nil {
		return err
	}
	if d.Section != nil {
		return sc.scanDSLV2Section(scope+".section", *d.Section)
	}
	return nil
}

// scanLazySpecOnce scans one `dslV2` spec of the manifest unless an identical spec was already scanned.
//
// Bytes are counted on the authored spec, where a `defaults` block appears once, as written. The spec is then
// scanned again with its defaults merged into every branch, with counting off: that pass keeps the injection
// checks on each branch exactly as the runtime sees it (a defaults var expanded inside a branch template).
func (sc *packTemplateScanner) scanLazySpecOnce(scope string, l *dsl.LazySpec) error {
	if l == nil {
		return nil
	}
	authoredJSON, err := l.AuthoredJSON()
	if err != nil {
		return err
	}
	key := string(authoredJSON)
	if sc.seenSpecs[key] {
		return nil
	}
	if sc.seenSpecs == nil {
		sc.seenSpecs = make(map[string]bool, 4)
	}
	sc.seenSpecs[key] = true
	resolved, err := l.Get()
	if err != nil {
		return err
	}
	authored, err := dsl.DecodeAuthoredSpec(authoredJSON)
	if err != nil {
		return err
	}
	if err := sc.scanDSLV2Spec(scope, *authored, 0); err != nil {
		return err
	}
	if authored.Defaults == nil {
		return nil
	}
	sc.noCount = true
	defer func() { sc.noCount = false }()
	return sc.scanDSLV2Spec(scope, *resolved, 0)
}

// scanDSLV2Section scans one `emit.sections[]` entry (or a `defaults.section` block) in its own item-var scope.
func (sc *packTemplateScanner) scanDSLV2Section(sScope string, sec dsl.SectionSpec) error {
	sPrevPure, sPrevAll := sc.pushVarScope()
	defer sc.popVarScope(sPrevPure, sPrevAll)
	for _, ivk := range sortedMapKeys(sec.ItemVars) {
		pure, cands := collectDSLV2VarStatic(sec.ItemVars[ivk])
		sc.registerVarStatic(ivk, pure, cands...)
	}
	for _, ivk := range sortedMapKeys(sec.ItemVars) {
		if err := sc.scanDSLV2Var(sScope+".itemVars."+ivk, sec.ItemVars[ivk]); err != nil {
			return err
		}
	}
	if err := sc.scanLiteral(sScope+".heading", sec.Heading); err != nil {
		return err
	}
	if err := sc.scanTemplate(sScope+".headingTemplate", sec.HeadingTemplate); err != nil {
		return err
	}
	if err := sc.scanLiteral(sScope+".emptyText", sec.EmptyText); err != nil {
		return err
	}
	if err := sc.scanTemplate(sScope+".itemTemplate", sec.ItemTemplate); err != nil {
		return err
	}
	if err := sc.scanTemplate(sScope+".subsectionHeadingTemplate", sec.SubsectionHeadingTemplate); err != nil {
		return err
	}
	if err := sc.scanTemplate(sScope+".subsectionAltHeadingTemplate", sec.SubsectionAltHeadingTemplate); err != nil {
		return err
	}
	if sec.KVTable != nil {
		if err := sc.scanDSLV2KVTable(sScope+".kvTable", *sec.KVTable); err != nil {
			return err
		}
	}
	if sec.GroupBy != nil {
		if err := sc.scanLiteral(sScope+".groupBy.defaultGroup", sec.GroupBy.DefaultGroup); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".groupBy.headingTemplate", sec.GroupBy.HeadingTemplate); err != nil {
			return err
		}
	}
	if sec.DedupeBy != nil {
		if err := sc.scanLiteral(sScope+".dedupeBy.mergeSep", sec.DedupeBy.MergeSep); err != nil {
			return err
		}
	}
	for ci, col := range sec.Columns {
		cScope := fmt.Sprintf("%s.columns[%d]", sScope, ci)
		if err := sc.scanLiteral(cScope+".header", col.Header); err != nil {
			return err
		}
		if err := sc.scanTemplate(cScope+".template", col.Template); err != nil {
			return err
		}
		for oi, outc := range col.DefaultOutcomes {
			if err := sc.scanLiteral(fmt.Sprintf("%s.defaultOutcomes[%d]", cScope, oi), outc); err != nil {
				return err
			}
		}
	}
	for _, rk := range sortedMapKeys(sec.RecordFields) {
		if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
			return err
		}
	}
	if err := sc.scanDSLV2RecordTypes(sScope+".recordTypes", sec.RecordTypes); err != nil {
		return err
	}
	return nil
}

// ValidatePackTemplates enforces `PACKS-RFC` §2.3 across every `dsl: 1` and `dsl: 2` manifest:
//  1. Each non-`{var}` literal segment <= 256 bytes and total literal template bytes per manifest <= 2,048 bytes.
//     Bytes are counted as the manifest carries them: one `dslV2` spec shared by several routes (PRIMITIVES-RFC
//     P35, or identical copies) counts once, and a P10 `defaults` block counts once, not once per branch. Repeated
//     `{ref}`s of a pure-static var still count per extra reference.
//  2. Rejects Unicode tag/bidi smuggling runes and instruction-like prompt-injection phrases across all templates,
//     lookup values, literal replacements, headings, labels, and manifest metadata.
func ValidatePackTemplates(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		if _, err := scanPackManifestTemplates(&manifests[i]); err != nil {
			return err
		}
	}
	return nil
}

// scanPackManifestTemplates runs the ValidatePackTemplates checks on one manifest and returns the template literal
// bytes it counted against MaxPackManifestLiteralBytes.
func scanPackManifestTemplates(m *DeclarativeAdapterManifest) (int, error) {
	if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q name", m.ID), m.Name); err != nil {
		return 0, err
	}
	if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q description", m.ID), m.Description); err != nil {
		return 0, err
	}
	if m.DetectOnly != nil {
		for _, pair := range []struct {
			k, v string
		}{
			{"detect_only.reason", m.DetectOnly.Reason},
			{"detect_only.guidance", m.DetectOnly.Guidance},
			{"detect_only.official_api", m.DetectOnly.OfficialAPI},
			{"detect_only.recommended_mcp", m.DetectOnly.RecommendedMCP},
		} {
			if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q %s", m.ID, pair.k), pair.v); err != nil {
				return 0, err
			}
		}
	}

	sc := &packTemplateScanner{manifestID: m.ID}
	for _, pk := range sortedMapKeys(m.Params) {
		if err := sc.scanLiteral(fmt.Sprintf("params[%s]", pk), m.Params[pk]); err != nil {
			return 0, err
		}
	}
	if m.Extract != nil && len(m.Routes) == 0 {
		if err := sc.scanDSL1Extract("extract", m.Extract, 0); err != nil {
			return 0, err
		}
	}
	// The top-level dslV2 is either the single-route shorthand's spec or the spec that every route without its
	// own extract/dslV2/uses inherits (shared route spec, PRIMITIVES-RFC P35). Either way it is one definition:
	// it is scanned once, and routes that inherit it (or carry an identical copy) are not counted again.
	if err := sc.scanLazySpecOnce("dslV2", m.DSLV2); err != nil {
		return 0, err
	}
	for ri, r := range m.Routes {
		rScope := fmt.Sprintf("routes[%d]", ri)
		if !isZeroDeclarativeExtractSpec(r.Extract) {
			if err := sc.scanDSL1Extract(rScope+".extract", &r.Extract, 0); err != nil {
				return 0, err
			}
		}
		if err := sc.scanLazySpecOnce(rScope+".dslV2", r.DSLV2); err != nil {
			return 0, err
		}
		for _, pk := range sortedMapKeys(r.Params) {
			if err := sc.scanLiteral(fmt.Sprintf("%s.params[%s]", rScope, pk), r.Params[pk]); err != nil {
				return 0, err
			}
		}
	}
	for hi, hr := range m.HTMLRoutes {
		if err := sc.scanDSL1HTMLRoute(fmt.Sprintf("htmlRoutes[%d]", hi), hr); err != nil {
			return 0, err
		}
		for _, pk := range sortedMapKeys(hr.Params) {
			if err := sc.scanLiteral(fmt.Sprintf("htmlRoutes[%d].params[%s]", hi, pk), hr.Params[pk]); err != nil {
				return 0, err
			}
		}
	}
	return sc.totalLitByte, nil
}

// ── Gate 10: Match-Capture Guard (`VerifyPackMatchCaptureDiff`, `PACKS-RFC` §2.4) ────────────────

func probeHostForManifestDomain(rawDom string) string {
	d := strings.ToLower(strings.TrimSpace(rawDom))
	if d == "" {
		return ""
	}
	if !strings.Contains(d, "*") {
		return d
	}
	if strings.HasPrefix(d, "*.") && !strings.Contains(d[2:], "*") {
		return "pack-probe-tenant." + d[2:]
	}
	if strings.HasSuffix(d, ".*") && !strings.Contains(d[:len(d)-2], "*") {
		return d[:len(d)-2] + ".com"
	}
	return strings.ReplaceAll(d, "*", "pack-probe-tenant")
}

func resolveWinningHostOwnerInRegistry(reg *declarativeRegistry, host string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || reg == nil {
		return ""
	}
	for _, a := range reg.byHost[h] {
		if a != nil {
			return a.ID
		}
	}
	if tail2 := lastTwoLabelsHostGo(h); tail2 != "" {
		for _, w := range reg.wildcardBySuffix[tail2] {
			if strings.HasSuffix(h, w.pattern) && len(h) > len(w.pattern) && w.adapter != nil {
				return w.adapter.ID
			}
		}
	}
	for _, w := range reg.wildcardsOther {
		if w.adapter == nil {
			continue
		}
		switch w.kind {
		case "suffix":
			if strings.HasSuffix(h, w.pattern) && len(h) > len(w.pattern) {
				return w.adapter.ID
			}
		case "prefix":
			if strings.HasPrefix(h, w.pattern) && len(h) > len(w.pattern) {
				return w.adapter.ID
			}
		case "infix":
			if matchesHostPatternLinearGo(h, w.pattern) {
				return w.adapter.ID
			}
		}
	}
	return ""
}

func resolveWinningHTMLAdapterInRegistry(reg *declarativeRegistry, rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || reg == nil {
		return ""
	}
	var candidates []*DeclarativeAdapterManifest
	seen := make(map[*DeclarativeAdapterManifest]bool)
	explicitOwner := false
	push := func(a *DeclarativeAdapterManifest) {
		if a == nil {
			return
		}
		if !a.UniversalEngine || a.AuthMode == "detect-only" {
			explicitOwner = true
		}
		if len(a.HTMLRoutes) > 0 && !seen[a] {
			seen[a] = true
			candidates = append(candidates, a)
		}
	}
	for _, a := range reg.byHost[host] {
		push(a)
	}
	if tail2 := lastTwoLabelsHostGo(host); tail2 != "" {
		for _, w := range reg.wildcardBySuffix[tail2] {
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				push(w.adapter)
			}
		}
	}
	for _, w := range reg.wildcardsOther {
		switch w.kind {
		case "suffix":
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				push(w.adapter)
			}
		case "prefix":
			if strings.HasPrefix(host, w.pattern) && len(host) > len(w.pattern) {
				push(w.adapter)
			}
		case "infix":
			if matchesHostPatternLinearGo(host, w.pattern) {
				push(w.adapter)
			}
		}
	}
	if !explicitOwner {
		for _, uEng := range reg.universal {
			push(uEng)
		}
	}
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	hashURL, hashParts, hasHashRoute := hashRouteAsPathGo(u)
	for _, a := range candidates {
		for _, hr := range a.HTMLRoutes {
			if _, ok := matchDeclarativeRoute(hr.Match, u, host, rawParts); ok {
				return a.ID
			}
			if hasHashRoute && a.HashRoutes {
				if _, ok := matchDeclarativeRoute(hr.Match, hashURL, host, hashParts); ok {
					return a.ID
				}
			}
		}
	}
	return ""
}

func resolveWinningAdapterForExampleURL(reg *declarativeRegistry, exURL string) (host, winnerID string) {
	u, err := url.Parse(strings.TrimSpace(exURL))
	if err != nil {
		return "", ""
	}
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", ""
	}
	if twin, ok := resolveDeclarativeTwinWithRegistry(reg, exURL, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)}); ok && twin != nil {
		return host, twin.AdapterID
	}
	if htmlWinner := resolveWinningHTMLAdapterInRegistry(reg, exURL); htmlWinner != "" {
		return host, htmlWinner
	}
	return host, resolveWinningHostOwnerInRegistry(reg, host)
}

func diffRegistriesHostMatches(baseReg, candReg *declarativeRegistry) []ApprovedHostMatchChange {
	seen := make(map[ApprovedHostMatchChange]bool)
	record := func(host, oldID, newID string) {
		h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if h == "" || oldID == newID {
			return
		}
		ch := ApprovedHostMatchChange{
			Host:         h,
			OldAdapterID: oldID,
			NewAdapterID: newID,
		}
		seen[ch] = true
	}

	for _, bm := range baseReg.manifests {
		if bm == nil {
			continue
		}
		for _, rawDom := range bm.Domains {
			probeHost := probeHostForManifestDomain(rawDom)
			if probeHost == "" {
				continue
			}
			oldOwner := resolveWinningHostOwnerInRegistry(baseReg, probeHost)
			newOwner := resolveWinningHostOwnerInRegistry(candReg, probeHost)
			record(probeHost, oldOwner, newOwner)
		}
		for _, exURL := range bm.ExampleURLs {
			hostOld, winOld := resolveWinningAdapterForExampleURL(baseReg, exURL)
			_, winNew := resolveWinningAdapterForExampleURL(candReg, exURL)
			record(hostOld, winOld, winNew)
		}
	}

	// Also probe all candidate domains & exampleUrls against baseReg so exact-host overrides of baseline
	// wildcard domains (e.g., `acme.corp.example` overriding `*.corp.example`) are always surfaced (`oldOwner != ""`).
	for _, cm := range candReg.manifests {
		if cm == nil {
			continue
		}
		for _, rawDom := range cm.Domains {
			probeHost := probeHostForManifestDomain(rawDom)
			if probeHost == "" {
				continue
			}
			oldOwner := resolveWinningHostOwnerInRegistry(baseReg, probeHost)
			if oldOwner == "" {
				continue
			}
			newOwner := resolveWinningHostOwnerInRegistry(candReg, probeHost)
			record(probeHost, oldOwner, newOwner)
		}
		for _, exURL := range cm.ExampleURLs {
			hostOld, winOld := resolveWinningAdapterForExampleURL(baseReg, exURL)
			if winOld == "" || resolveWinningHostOwnerInRegistry(baseReg, hostOld) == "" {
				continue
			}
			_, winNew := resolveWinningAdapterForExampleURL(candReg, exURL)
			record(hostOld, winOld, winNew)
		}
	}

	out := make([]ApprovedHostMatchChange, 0, len(seen))
	for ch := range seen {
		out = append(out, ch)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		if out[i].OldAdapterID != out[j].OldAdapterID {
			return out[i].OldAdapterID < out[j].OldAdapterID
		}
		return out[i].NewAdapterID < out[j].NewAdapterID
	})
	return out
}

func verifyPackMatchCaptureDiffWithRegistries(
	baseReg, candReg *declarativeRegistry,
	approved []ApprovedHostMatchChange,
) ([]ApprovedHostMatchChange, error) {
	allDiffs := diffRegistriesHostMatches(baseReg, candReg)
	if len(allDiffs) == 0 {
		return nil, nil
	}
	approvedSet := make(map[ApprovedHostMatchChange]bool, len(approved))
	for _, a := range approved {
		approvedSet[ApprovedHostMatchChange{
			Host:         strings.TrimSuffix(strings.ToLower(strings.TrimSpace(a.Host)), "."),
			OldAdapterID: strings.TrimSpace(a.OldAdapterID),
			NewAdapterID: strings.TrimSpace(a.NewAdapterID),
		}] = true
	}
	var unapproved []ApprovedHostMatchChange
	for _, d := range allDiffs {
		if !approvedSet[d] {
			unapproved = append(unapproved, d)
		}
	}
	if len(unapproved) == 0 {
		return nil, nil
	}
	first := unapproved[0]
	return unapproved, fmt.Errorf(
		"pack changes winning adapter on %d unapproved host(s), e.g. %s (%q -> %q)",
		len(unapproved), first.Host, first.OldAdapterID, first.NewAdapterID,
	)
}

// DiffPackHostMatches computes all `(host, oldAdapterId, newAdapterId)` winning-adapter changes across every
// baseline domain and exampleUrl between baseline and candidate manifest slices.
func DiffPackHostMatches(baseline, candidate []DeclarativeAdapterManifest) ([]ApprovedHostMatchChange, error) {
	baseReg, err := buildDeclarativeRegistryFromSlice(baseline)
	if err != nil {
		return nil, fmt.Errorf("build baseline registry: %w", err)
	}
	candReg, err := buildDeclarativeRegistryFromSlice(candidate)
	if err != nil {
		return nil, fmt.Errorf("build candidate registry: %w", err)
	}
	return diffRegistriesHostMatches(baseReg, candReg), nil
}

// VerifyPackMatchCaptureDiff verifies that every `(host, oldAdapterId, newAdapterId)` change between baseline and
// candidate manifests is explicitly listed in `approved` (`PACKS-RFC` §2.4).
func VerifyPackMatchCaptureDiff(
	baseline, candidate []DeclarativeAdapterManifest,
	approved []ApprovedHostMatchChange,
) ([]ApprovedHostMatchChange, error) {
	baseReg, err := buildDeclarativeRegistryFromSlice(baseline)
	if err != nil {
		return nil, fmt.Errorf("build baseline registry: %w", err)
	}
	candReg, err := buildDeclarativeRegistryFromSlice(candidate)
	if err != nil {
		return nil, fmt.Errorf("build candidate registry: %w", err)
	}
	return verifyPackMatchCaptureDiffWithRegistries(baseReg, candReg, approved)
}
