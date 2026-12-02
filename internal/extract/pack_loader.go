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
const DefaultEngineVersion = "2.8.43"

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

// ParseStrictSemver3 parses an `X.Y.Z` (or `vX.Y.Z` with optional `-prerelease` stripped for major.minor.patch comparison) semver string.
func ParseStrictSemver3(raw string) ([3]int, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
	}
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		s = s[:dash]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		if p == "" || len(p) > 6 {
			return [3]int{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return [3]int{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func compareSemver3(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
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
	minVer, okMinVer := ParseStrictSemver3(env.MinEngineVersion)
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
	curVer, okCurVer := ParseStrictSemver3(curVerStr)
	if !okCurVer || compareSemver3(curVer, minVer) < 0 {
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

	// 9. Narrow-Only Policy Gate (`VerifyPackDoesNotWidenBaseline`, `PACKS-RFC` §2.2).
	baselineManifests := derefManifestSlice(baseReg.manifests)
	if err := VerifyPackDoesNotWidenBaseline(baselineManifests, bundle.Manifests); err != nil {
		return reject("rejected_widens_baseline", err.Error())
	}

	// Build candidate registry for Match-Capture Guard & atomic swap.
	candReg, regErr := buildDeclarativeRegistryFromSlice(bundle.Manifests)
	if regErr != nil {
		return reject("rejected_invalid_manifest", regErr.Error())
	}

	// 10. Match-Capture Guard (`VerifyPackMatchCaptureDiff`, `PACKS-RFC` §2.4).
	unapprovedDiffs, matchErr := verifyPackMatchCaptureDiffWithRegistries(baseReg, candReg, env.ApprovedHostMatchChanges)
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
				if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q htmlRoute %d dslV2", m.ID, hi), *hr.DSLV2); err != nil {
					return err
				}
			}
		}
		if m.DSLV2 != nil {
			if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q dslV2", m.ID), *m.DSLV2); err != nil {
				return err
			}
		}
		for ri, r := range m.Routes {
			if r.DSLV2 != nil {
				if err := validateDSLV2StripRegexes(fmt.Sprintf("manifest %q route %d dslV2", m.ID, ri), *r.DSLV2); err != nil {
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

func comparePolicyPair(scope string, base, cand *DeclarativeAdapterManifest) error {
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

	// Route-level twin auth_mode & requires_page_key_opt_in checks so a route cannot bypass top-level policy.
	baseRoutesByID := make(map[string]DeclarativeRouteSpec)
	for idx, br := range effectiveManifestRoutes(base) {
		tid := br.Twin.ID
		if tid == "" {
			tid = fmt.Sprintf("%s#%d", base.ID, idx)
		}
		baseRoutesByID[tid] = br
	}
	for idx, cr := range effectiveManifestRoutes(cand) {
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
			if candRouteRank < baseRank {
				return fmt.Errorf("%s new route %d loosens manifest auth_mode (%q -> %q)", scope, idx, base.AuthMode, effCandAuth)
			}
			if base.RequiresPageKeyOptIn && !(cr.Twin.RequiresPageKeyOptIn || (strings.TrimSpace(cr.Twin.AuthMode) == "" && cand.RequiresPageKeyOptIn)) {
				return fmt.Errorf("%s new route %d drops manifest requires_page_key_opt_in", scope, idx)
			}
		}
	}
	return nil
}

// VerifyPackDoesNotWidenBaseline enforces `PACKS-RFC` §2.2: relative to the embedded baseline manifests,
// a candidate pack may only keep or tighten `min_interval_ms`, `max_concurrent`, `strict_robots`, `auth_mode`,
// and `requires_page_key_opt_in` (and may never drop a policy-constrained baseline manifest without an equally strict replacement).
func VerifyPackDoesNotWidenBaseline(baseline, candidate []DeclarativeAdapterManifest) error {
	baseByID := make(map[string]*DeclarativeAdapterManifest, len(baseline))
	baseByDomain := make(map[string][]*DeclarativeAdapterManifest, len(baseline)*2)
	for i := range baseline {
		bm := &baseline[i]
		baseByID[bm.ID] = bm
		for _, rawDom := range bm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			if d != "" {
				baseByDomain[d] = append(baseByDomain[d], bm)
			}
		}
	}

	candByID := make(map[string]*DeclarativeAdapterManifest, len(candidate))
	candByDomain := make(map[string][]*DeclarativeAdapterManifest, len(candidate)*2)
	for i := range candidate {
		cm := &candidate[i]
		candByID[cm.ID] = cm
		for _, rawDom := range cm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			if d != "" {
				candByDomain[d] = append(candByDomain[d], cm)
			}
		}
		if bm, ok := baseByID[cm.ID]; ok {
			if err := comparePolicyPair(fmt.Sprintf("manifest %q", cm.ID), bm, cm); err != nil {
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
				if err := comparePolicyPair(fmt.Sprintf("manifest %q (claiming baseline domain %q of %q)", cm.ID, d, bmDom.ID), bmDom, cm); err != nil {
					return err
				}
			}
		}
	}

	// Ensure no baseline manifest carrying active security/politeness constraints was deleted without a compliant domain replacement.
	for i := range baseline {
		bm := &baseline[i]
		if _, ok := candByID[bm.ID]; ok {
			continue
		}
		bRank, _ := authModeStrictnessRank(bm.AuthMode)
		hasPolicyConstraint := bm.MinIntervalMs > 0 || bm.MaxConcurrent > 0 || bm.StrictRobots || bRank > 1 || bm.RequiresPageKeyOptIn
		if !hasPolicyConstraint {
			continue
		}
		for _, rawDom := range bm.Domains {
			d := strings.ToLower(strings.TrimSpace(rawDom))
			replacements := candByDomain[d]
			if len(replacements) == 0 {
				return fmt.Errorf("pack removes policy-constrained baseline manifest %q (domain %q)", bm.ID, d)
			}
			covered := false
			for _, rep := range replacements {
				if comparePolicyPair(fmt.Sprintf("replacement %q for %q", rep.ID, bm.ID), bm, rep) == nil {
					covered = true
					break
				}
			}
			if !covered {
				return fmt.Errorf("pack removes baseline manifest %q without an equally strict replacement on domain %q", bm.ID, d)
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
	manifestID   string
	totalLitByte int
}

func (sc *packTemplateScanner) addSegment(scope, seg string) error {
	if len(seg) > MaxPackLiteralSegmentBytes {
		return fmt.Errorf("manifest %q %s literal segment (%d bytes) exceeds %d byte cap", sc.manifestID, scope, len(seg), MaxPackLiteralSegmentBytes)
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

func (sc *packTemplateScanner) scanTemplate(scope, tpl string) error {
	if tpl == "" {
		return nil
	}
	if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q %s", sc.manifestID, scope), tpl); err != nil {
		return err
	}
	// Walk `{var}` placeholders in linear O(len(tpl)) time and measure every non-variable literal segment.
	segStart := 0
	i := 0
	n := len(tpl)
	for i < n {
		if tpl[i] == '{' {
			closeRel := strings.IndexByte(tpl[i+1:], '}')
			if closeRel > 0 && isTemplatePlaceholderNameGo(tpl[i+1:i+1+closeRel]) {
				if i > segStart {
					if err := sc.addSegment(scope, tpl[segStart:i]); err != nil {
						return err
					}
				}
				i = i + 1 + closeRel + 1
				segStart = i
				continue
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

func (sc *packTemplateScanner) scanDSL1Extract(scope string, ext *DeclarativeExtractSpec, depth int) error {
	if ext == nil || depth > 4 {
		return nil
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
	for _, vk := range sortedMapKeys(ext.Vars) {
		if err := sc.scanDSL1Var(scope+".vars."+vk, ext.Vars[vk]); err != nil {
			return err
		}
	}
	for si, sec := range ext.Sections {
		sScope := fmt.Sprintf("%s.sections[%d]", scope, si)
		if err := sc.scanLiteral(sScope+".heading", sec.Heading); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".headingTemplate", sec.HeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanLiteral(sScope+".emptyText", sec.EmptyText); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionHeadingTemplate", sec.SubsectionHeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionAltHeadingTemplate", sec.SubsectionAltHeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".itemTemplate", sec.ItemTemplate); err != nil {
			return err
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
		for _, ivk := range sortedMapKeys(sec.ItemVars) {
			if err := sc.scanDSL1Var(sScope+".itemVars."+ivk, sec.ItemVars[ivk]); err != nil {
				return err
			}
		}
		for _, rk := range sortedMapKeys(sec.RecordFields) {
			if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
				return err
			}
		}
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
	if hr.DSLV2 != nil {
		if err := sc.scanDSLV2Spec(scope+".dslV2", *hr.DSLV2, 0); err != nil {
			return err
		}
	}
	return nil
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
	for si, st := range v.Steps {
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
		sScope := fmt.Sprintf("%s.emit.sections[%d]", scope, si)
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
		for _, ivk := range sortedMapKeys(sec.ItemVars) {
			if err := sc.scanDSLV2Var(sScope+".itemVars."+ivk, sec.ItemVars[ivk]); err != nil {
				return err
			}
		}
		for _, rk := range sortedMapKeys(sec.RecordFields) {
			if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
				return err
			}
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
	if spec.Fallback != nil {
		if err := sc.scanDSLV2Spec(scope+".fallback", *spec.Fallback, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// ValidatePackTemplates enforces `PACKS-RFC` §2.3 across every `dsl: 1` and `dsl: 2` manifest:
//  1. Each non-`{var}` literal segment <= 256 bytes and total literal template bytes per manifest <= 2,048 bytes;
//  2. Rejects Unicode tag/bidi smuggling runes and instruction-like prompt-injection phrases across all templates,
//     lookup values, literal replacements, headings, labels, and manifest metadata.
func ValidatePackTemplates(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		m := &manifests[i]
		if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q name", m.ID), m.Name); err != nil {
			return err
		}
		if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q description", m.ID), m.Description); err != nil {
			return err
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
					return err
				}
			}
		}

		sc := &packTemplateScanner{manifestID: m.ID}
		if m.Extract != nil && len(m.Routes) == 0 {
			if err := sc.scanDSL1Extract("extract", m.Extract, 0); err != nil {
				return err
			}
		}
		if m.DSLV2 != nil && len(m.Routes) == 0 {
			if err := sc.scanDSLV2Spec("dslV2", *m.DSLV2, 0); err != nil {
				return err
			}
		}
		for ri, r := range m.Routes {
			rScope := fmt.Sprintf("routes[%d]", ri)
			if !isZeroDeclarativeExtractSpec(r.Extract) {
				if err := sc.scanDSL1Extract(rScope+".extract", &r.Extract, 0); err != nil {
					return err
				}
			}
			if r.DSLV2 != nil {
				if err := sc.scanDSLV2Spec(rScope+".dslV2", *r.DSLV2, 0); err != nil {
					return err
				}
			}
			for _, pk := range sortedMapKeys(r.Params) {
				if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q %s.params[%s]", m.ID, rScope, pk), r.Params[pk]); err != nil {
					return err
				}
			}
		}
		for hi, hr := range m.HTMLRoutes {
			if err := sc.scanDSL1HTMLRoute(fmt.Sprintf("htmlRoutes[%d]", hi), hr); err != nil {
				return err
			}
			for _, pk := range sortedMapKeys(hr.Params) {
				if err := checkPackPromptInjectionTextOnly(fmt.Sprintf("manifest %q htmlRoutes[%d].params[%s]", m.ID, hi, pk), hr.Params[pk]); err != nil {
					return err
				}
			}
		}
	}
	return nil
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
