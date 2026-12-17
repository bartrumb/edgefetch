package packverify

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

type PackVectorEntry struct {
	ID                        string `json:"id"`
	Description               string `json:"description"`
	InitialHighestSeenPackSeq uint64 `json:"initialHighestSeenPackSeq"`
	PayloadGzipBase64         string `json:"payloadGzipBase64"`
	EnvelopeJSON              string `json:"envelopeJson"`
	CanonicalPreimage         string `json:"canonicalPreimage"`
	ExpectedOK                bool   `json:"expectedOk"`
	ExpectedStatus            string `json:"expectedStatus"`
	ExpectedActivePackSeq     uint64 `json:"expectedActivePackSeq"`
	ProbeTwinURL              string `json:"probeTwinUrl,omitempty"`
	ProbeExpectedFetchURL     string `json:"probeExpectedFetchUrl,omitempty"`
}

type PackVectorsFixture struct {
	Notice        string                   `json:"notice"`
	Now           string                   `json:"now"`
	EngineVersion string                   `json:"engineVersion"`
	TestKeys      []extract.PackSigningKey `json:"testKeys"`
	Vectors       []PackVectorEntry        `json:"vectors"`
}

// TestPackVectorsPinTestEngineVersion keeps pack_vectors.json independent of the release version: every signed
// envelope must carry the fixed test engine version recorded in the fixture, never extract.DefaultEngineVersion,
// so `scripts/release-version.mjs bump` cannot change the signed bytes.
func TestPackVectorsPinTestEngineVersion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "pack_vectors.json"))
	if err != nil {
		t.Fatalf("read pack_vectors.json: %v", err)
	}
	var fx struct {
		EngineVersion string `json:"engineVersion"`
		Vectors       []struct {
			ID                string `json:"id"`
			EnvelopeJSON      string `json:"envelopeJson"`
			CanonicalPreimage string `json:"canonicalPreimage"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("decode pack_vectors.json: %v", err)
	}
	if fx.EngineVersion != packVectorEngineVersion {
		t.Fatalf("pack_vectors.json engineVersion = %q, want the fixed test engine version %q", fx.EngineVersion, packVectorEngineVersion)
	}
	for _, vec := range fx.Vectors {
		var env struct {
			MinEngineVersion string `json:"minEngineVersion"`
		}
		if err := json.Unmarshal([]byte(vec.EnvelopeJSON), &env); err != nil {
			t.Fatalf("vector %q envelope: %v", vec.ID, err)
		}
		if env.MinEngineVersion != packVectorEngineVersion {
			t.Errorf("vector %q minEngineVersion = %q, want %q", vec.ID, env.MinEngineVersion, packVectorEngineVersion)
		}
		if strings.Contains(vec.CanonicalPreimage, "minEngineVersion:"+extract.DefaultEngineVersion+"\n") {
			t.Errorf("vector %q preimage embeds the release engine version %q", vec.ID, extract.DefaultEngineVersion)
		}
	}
}

func deterministicTestKeypair(label string) (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte(label))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	return pub, priv
}

func marshalCompactJSON(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatalf("encode json: %v", err)
	}
	return strings.TrimRight(buf.String(), "\n")
}

// packVectorBaselinePath is the frozen compiled-manifest snapshot that pack_vectors.json is built against. It holds
// two synthetic pure-data adapters with no Go formatters, so neither adapter migrations nor deleted legacy
// formatters can invalidate the vectors. Every consumer installs it with extract.SetPackNarrowingBaselineForTests
// before loading a vector. It is edited by hand only; EDGEFETCH_GENERATE_PACK_VECTORS=1 never rewrites it.
// TestLiveManifestPackActivatesAgainstEmbeddedBaseline covers the live manifest separately.
var packVectorBaselinePath = filepath.Join("testdata", "pack_vectors_baseline.json")

// packVectorEngineVersion is the fixed engine version pack_vectors.json is signed for and run under. It is not a
// release version: consumers install it with extract.SetEngineVersionForTests (Go) or the `engineVersion` load
// option (hub, forwarded to WASM), so release bumps of extract.DefaultEngineVersion never touch the vectors.
const packVectorEngineVersion = "1.0.0"

func loadFrozenPackVectorBaseline(t *testing.T) ([]byte, rawBundleForBuild) {
	t.Helper()
	raw, err := os.ReadFile(packVectorBaselinePath)
	if err != nil {
		t.Fatalf("read %s: %v", packVectorBaselinePath, err)
	}
	raw = bytes.TrimRight(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), "\n")
	var bundle rawBundleForBuild
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		t.Fatalf("decode %s: %v", packVectorBaselinePath, err)
	}
	if len(bundle.Manifests) == 0 {
		t.Fatalf("%s has no manifests", packVectorBaselinePath)
	}
	return raw, bundle
}

// packVectorsComparable encodes fx with every PayloadGzipBase64 replaced by the SHA-256 of its decompressed bytes.
func packVectorsComparable(t *testing.T, fx PackVectorsFixture) []byte {
	t.Helper()
	norm := fx
	norm.Vectors = append([]PackVectorEntry(nil), fx.Vectors...)
	for i := range norm.Vectors {
		gz, err := base64.StdEncoding.DecodeString(norm.Vectors[i].PayloadGzipBase64)
		if err != nil {
			t.Fatalf("vector %q: decode PayloadGzipBase64: %v", norm.Vectors[i].ID, err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			t.Fatalf("vector %q: gzip header: %v", norm.Vectors[i].ID, err)
		}
		h := sha256.New()
		if _, err := io.Copy(h, zr); err != nil {
			t.Fatalf("vector %q: gunzip payload: %v", norm.Vectors[i].ID, err)
		}
		norm.Vectors[i].PayloadGzipBase64 = "gunzip-sha256:" + hex.EncodeToString(h.Sum(nil))
	}
	return []byte(marshalCompactJSON(t, norm))
}

// packVectorDemoManifest is the pure-data DSL v2 adapter that the `valid` vector adds on top of the baseline, so
// activating it observably registers a new adapter route.
func packVectorDemoManifest(t *testing.T) extract.DeclarativeAdapterManifest {
	t.Helper()
	demoYAML := `
id: pack-vector-demo
name: Pack Vector Demo Adapter
category: developer
dsl: 2
description: Deterministic test-only pure-data adapter included in pack_vectors.json.
domains:
  - pack-vector-demo.example.org
exampleUrls:
  - https://pack-vector-demo.example.org/items/widget-1
match:
  exactSegments: true
  pathSegments:
    - items
    - param: slug
      charset: slug
      minLen: 1
      maxLen: 64
twin:
  fetchUrl: https://pack-vector-demo.example.org/api/items/{slug}.json
  kind: json
  accept: application/json
dslV2:
  source:
    kind: json
  vars:
    title:
      paths: [title]
      trim: true
  emit:
    titleTemplate: "{title}"
`
	demoMan, err := extract.ParseDeclarativeYAMLManifest([]byte(demoYAML))
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest: %v", err)
	}
	return *demoMan
}

func buildCrossLanguageVectorsFixture(t *testing.T) PackVectorsFixture {
	t.Helper()

	activePub, activePriv := deterministicTestKeypair("edgefetch-test-only-adapter-pack-ed25519-seed-active-v1")
	revokedPub, revokedPriv := deterministicTestKeypair("edgefetch-test-only-adapter-pack-ed25519-seed-revoked-v1")
	_, unknownPriv := deterministicTestKeypair("edgefetch-test-only-adapter-pack-ed25519-seed-unknown-v1")

	testKeys := []extract.PackSigningKey{
		{
			Kid:                "test-ef-pack-2026-q4",
			Alg:                "Ed25519",
			PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(activePub),
			NotBeforeSeq:       1,
		},
		{
			Kid:                "test-ef-pack-revoked-2025",
			Alg:                "Ed25519",
			PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(revokedPub),
			NotBeforeSeq:       1,
			Revoked:            true,
		},
	}

	rawBase, baseBundle := loadFrozenPackVectorBaseline(t)
	candBundle := rawBundleForBuild{
		Version:   baseBundle.Version,
		Manifests: append(append([]extract.DeclarativeAdapterManifest(nil), baseBundle.Manifests...), packVectorDemoManifest(t)),
	}
	candJSON := []byte(marshalCompactJSON(t, candBundle))

	issuedAt := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	expiresAtValid := time.Date(2027, 3, 2, 6, 0, 0, 0, time.UTC)

	gzValid, baseEnv, _, err := BuildUnsignedPack(candJSON, BuildOptions{
		PackVersion:      "2026.12.02.1",
		PackSeq:          1042,
		GitTag:           "pack-v2026.12.02.1",
		IssuedAt:         issuedAt,
		ExpiresAt:        expiresAtValid,
		MinEngineVersion: packVectorEngineVersion,
		MaxDSLVersion:    2,
		BaselineJSON:     rawBase,
	})
	if err != nil {
		t.Fatalf("BuildUnsignedPack: %v", err)
	}
	gzValidB64 := base64.StdEncoding.EncodeToString(gzValid)

	signClone := func(env extract.PackEnvelope, kid string, priv ed25519.PrivateKey) (string, string) {
		pre, pErr := BuildCanonicalSigningInput(env)
		if pErr != nil {
			t.Fatalf("BuildCanonicalSigningInput: %v", pErr)
		}
		if sErr := SignPackEnvelope(&env, kid, priv); sErr != nil {
			t.Fatalf("SignPackEnvelope: %v", sErr)
		}
		return marshalCompactJSON(t, env), string(pre)
	}

	// 1. `valid`
	validEnvJSON, validPre := signClone(baseEnv, "test-ef-pack-2026-q4", activePriv)

	// 2. `tampered_payload` — 1-byte modification in decompressed JSON payload after signing
	tamperedJSON := append([]byte(nil), candJSON...)
	idxDemo := bytes.Index(tamperedJSON, []byte("Pack Vector Demo Adapter"))
	if idxDemo < 0 {
		t.Fatal("missing expected string in candJSON")
	}
	tamperedJSON[idxDemo] = 'X' // 1-byte payload modification preserving exact byte length!
	gzTampered, err := GzipDeterministic(tamperedJSON)
	if err != nil {
		t.Fatalf("GzipDeterministic(tampered): %v", err)
	}

	// 3. `tampered_envelope` — envelope signed validly, then `packVersion` modified in `.sig.json` after signing
	tamperedEnv := baseEnv
	tamperedEnv.PackSeq = 1042
	if err := SignPackEnvelope(&tamperedEnv, "test-ef-pack-2026-q4", activePriv); err != nil {
		t.Fatalf("SignPackEnvelope(tampered_envelope): %v", err)
	}
	tamperedEnv.PackVersion = "2026.12.02.999"
	tamperedEnvPreBytes, err := BuildCanonicalSigningInput(tamperedEnv)
	if err != nil {
		t.Fatalf("BuildCanonicalSigningInput(tampered_envelope): %v", err)
	}
	tamperedEnvJSON := marshalCompactJSON(t, tamperedEnv)
	tamperedEnvPre := string(tamperedEnvPreBytes)

	// 4. `expired` — expiresAt in the past relative to `now` (`2026-12-15T12:00:00Z`)
	expiredEnv := baseEnv
	expiredEnv.PackSeq = 1043
	expiredEnv.IssuedAt = "2026-09-01T06:00:00Z"
	expiredEnv.ExpiresAt = "2026-12-01T06:00:00Z"
	expiredEnvJSON, expiredPre := signClone(expiredEnv, "test-ef-pack-2026-q4", activePriv)

	// 5. `not_yet_valid` — `issuedAt` in the future beyond 5m skew relative to `now` (`2026-12-15T12:00:00Z`)
	notYetValidEnv := baseEnv
	notYetValidEnv.PackSeq = 1044
	notYetValidEnv.IssuedAt = "2026-12-20T06:00:00Z"
	notYetValidEnv.ExpiresAt = "2027-03-20T06:00:00Z"
	notYetValidEnvJSON, notYetValidPre := signClone(notYetValidEnv, "test-ef-pack-2026-q4", activePriv)

	// 6. `wrong_kid` — signed with an unknown `kid` not present in key ring
	wrongKidEnv := baseEnv
	wrongKidEnv.PackSeq = 1045
	wrongKidEnvJSON, wrongKidPre := signClone(wrongKidEnv, "test-ef-pack-unknown-attacker", unknownPriv)

	// 7. `revoked_kid` — signed with `"test-ef-pack-revoked-2025"` (`Revoked: true` in key ring)
	revokedKidEnv := baseEnv
	revokedKidEnv.PackSeq = 1046
	revokedKidEnvJSON, revokedKidPre := signClone(revokedKidEnv, "test-ef-pack-revoked-2025", revokedPriv)

	// 8. `rollback` — valid signature & SHA-256 with `packSeq: 1042` evaluated when `highestSeenPackSeq == 1050`
	rollbackEnvJSON, rollbackPre := validEnvJSON, validPre

	// 9. `oversized` — validly signed envelope declaring `payloadBytes > MaxAdapterPackPayloadBytes` (8 MiB + 1)
	oversizedDeclEnv := baseEnv
	oversizedDeclEnv.PackSeq = 1047
	oversizedDeclEnv.PayloadBytes = uint64(extract.MaxAdapterPackPayloadBytes + 1)
	oversizedDeclEnvJSON, oversizedDeclPre := signClone(oversizedDeclEnv, "test-ef-pack-2026-q4", activePriv)

	// 10. `gzip_bomb` — > 8 MiB gzip bomb (8 MiB + 64 KiB of spaces -> ~9 KB compressed) with validly signed envelope
	// claiming 1024 bytes so signature verification passes and streaming decompression MUST abort at the 8 MiB cap!
	bombRaw := bytes.Repeat([]byte(" "), extract.MaxAdapterPackPayloadBytes+(64<<10))
	gzBomb, err := GzipDeterministic(bombRaw)
	if err != nil {
		t.Fatalf("GzipDeterministic(bomb): %v", err)
	}
	smallDummy := bytes.Repeat([]byte(" "), 1024)
	smallSum := sha256.Sum256(smallDummy)
	gzipBombEnv := baseEnv
	gzipBombEnv.PackSeq = 1048
	gzipBombEnv.PayloadBytes = uint64(len(smallDummy))
	gzipBombEnv.PayloadSHA256 = hex.EncodeToString(smallSum[:])
	gzipBombEnvJSON, gzipBombPre := signClone(gzipBombEnv, "test-ef-pack-2026-q4", activePriv)

	// 11. `missing_required_formatter` — validly signed pack declaring a required Go formatter not compiled into this binary
	missingFmtEnv := baseEnv
	missingFmtEnv.PackSeq = 1049
	missingFmtEnv.RequiredFormatters = append(append([]string(nil), baseEnv.RequiredFormatters...), "shared/nonexistent-future-v99")
	missingFmtEnvJSON, missingFmtPre := signClone(missingFmtEnv, "test-ef-pack-2026-q4", activePriv)

	return PackVectorsFixture{
		Notice:        "TEST-ONLY CROSS-LANGUAGE ADAPTER PACK VERIFICATION VECTORS — deterministic Ed25519 test keys only; NO production signing key exists (PACKS-RFC §1 & §3).",
		Now:           "2026-12-15T12:00:00Z",
		EngineVersion: packVectorEngineVersion,
		TestKeys:      testKeys,
		Vectors: []PackVectorEntry{
			{
				ID:                        "valid",
				Description:               "Valid Ed25519 signature, valid SHA-256, packSeq > embeddedPackSeq, pure-data narrowing-compliant payload",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              validEnvJSON,
				CanonicalPreimage:         validPre,
				ExpectedOK:                true,
				ExpectedStatus:            "activated",
				ExpectedActivePackSeq:     1042,
				ProbeTwinURL:              "https://pack-vector-demo.example.org/items/widget-1",
				ProbeExpectedFetchURL:     "https://pack-vector-demo.example.org/api/items/widget-1.json",
			},
			{
				ID:                        "tampered_payload",
				Description:               "1-byte payload modification after signing -> rejected before JSON parse",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         base64.StdEncoding.EncodeToString(gzTampered),
				EnvelopeJSON:              validEnvJSON,
				CanonicalPreimage:         validPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_tampered",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "tampered_envelope",
				Description:               "Envelope field (packVersion) modified after signing -> Ed25519 signature rejected",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              tamperedEnvJSON,
				CanonicalPreimage:         tamperedEnvPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_invalid_signature",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "expired",
				Description:               "expiresAt in the past for a newly fetched candidate pack -> rejected_expired",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              expiredEnvJSON,
				CanonicalPreimage:         expiredPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_expired",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "not_yet_valid",
				Description:               "issuedAt in the future beyond 5m clock-skew tolerance -> rejected_not_yet_valid",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              notYetValidEnvJSON,
				CanonicalPreimage:         notYetValidPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_not_yet_valid",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "wrong_kid",
				Description:               "Signed with an unknown/untrusted kid -> rejected_unknown_kid",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              wrongKidEnvJSON,
				CanonicalPreimage:         wrongKidPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_unknown_kid",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "revoked_kid",
				Description:               "Signed with a revoked kid in the key ring -> rejected_unknown_kid",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              revokedKidEnvJSON,
				CanonicalPreimage:         revokedKidPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_unknown_kid",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "rollback",
				Description:               "packSeq <= highestSeenPackSeq -> rejected_rollback",
				InitialHighestSeenPackSeq: 1050,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              rollbackEnvJSON,
				CanonicalPreimage:         rollbackPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_rollback",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "oversized",
				Description:               "Envelope declares payloadBytes > 8 MiB cap -> rejected before decompression (rejected_oversized)",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              oversizedDeclEnvJSON,
				CanonicalPreimage:         oversizedDeclPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_oversized",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "gzip_bomb",
				Description:               "Gzip bomb (~9 KB compressed -> > 8 MiB uncompressed) claiming 1024 bytes -> aborted at streaming byte cap (rejected_oversized)",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         base64.StdEncoding.EncodeToString(gzBomb),
				EnvelopeJSON:              gzipBombEnvJSON,
				CanonicalPreimage:         gzipBombPre,
				ExpectedOK:                false,
				ExpectedStatus:            "rejected_oversized",
				ExpectedActivePackSeq:     0,
			},
			{
				ID:                        "missing_required_formatter",
				Description:               "Validly signed pack requiring a Go formatter symbol absent from this engine binary -> skipped_missing_formatter",
				InitialHighestSeenPackSeq: 0,
				PayloadGzipBase64:         gzValidB64,
				EnvelopeJSON:              missingFmtEnvJSON,
				CanonicalPreimage:         missingFmtPre,
				ExpectedOK:                false,
				ExpectedStatus:            "skipped_missing_formatter",
				ExpectedActivePackSeq:     0,
			},
		},
	}
}

func TestSharedCrossLanguagePackVectors(t *testing.T) {
	vectorsPath := filepath.Join("testdata", "pack_vectors.json")
	expectedFixture := buildCrossLanguageVectorsFixture(t)

	var expectedBuf bytes.Buffer
	enc := json.NewEncoder(&expectedBuf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(expectedFixture); err != nil {
		t.Fatalf("encode fixture: %v", err)
	}
	wantBytes := bytes.ReplaceAll(expectedBuf.Bytes(), []byte("\r\n"), []byte("\n"))

	if os.Getenv("EDGEFETCH_GENERATE_PACK_VECTORS") == "1" {
		if err := os.MkdirAll(filepath.Dir(vectorsPath), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(vectorsPath, wantBytes, 0o644); err != nil {
			t.Fatalf("write %s: %v", vectorsPath, err)
		}
	}

	diskBytes, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatalf("read %s (run with EDGEFETCH_GENERATE_PACK_VECTORS=1 to generate): %v", vectorsPath, err)
	}
	var fx PackVectorsFixture
	if err := json.Unmarshal(diskBytes, &fx); err != nil {
		t.Fatalf("decode %s: %v", vectorsPath, err)
	}
	// compress/flate output is not stable across Go releases (local 1.26 vs CI 1.27 differ), so gzip payloads
	// are compared by their decompressed content. Everything signed (payloadSha256, payloadBytes, envelopes,
	// preimages) hashes the raw JSON and is still compared byte for byte.
	if !bytes.Equal(packVectorsComparable(t, fx), packVectorsComparable(t, expectedFixture)) {
		t.Fatalf("%s is out of sync with buildCrossLanguageVectorsFixture; regenerate with EDGEFETCH_GENERATE_PACK_VECTORS=1", vectorsPath)
	}
	if len(fx.Vectors) != 11 {
		t.Fatalf("expected 11 vectors in pack_vectors.json, got %d", len(fx.Vectors))
	}

	now, err := time.Parse(time.RFC3339, fx.Now)
	if err != nil {
		t.Fatalf("parse fx.Now: %v", err)
	}

	restoreKeys := extract.SetTestAdapterPackKeys(fx.TestKeys)
	defer restoreKeys()
	defer extract.ResetAdapterPackStateForTests()
	// Run under the fixed test engine version the vectors were signed for, not the release version.
	restoreVer := extract.SetEngineVersionForTests(fx.EngineVersion)
	defer restoreVer()

	// The vectors are signed against the frozen baseline, so the narrow-only and match-capture gates must
	// compare against that same snapshot rather than the live embedded compiled.json.
	_, frozenBase := loadFrozenPackVectorBaseline(t)
	restoreBase, err := extract.SetPackNarrowingBaselineForTests(frozenBase.Manifests)
	if err != nil {
		t.Fatalf("SetPackNarrowingBaselineForTests: %v", err)
	}
	defer restoreBase()

	wantOrder := []string{
		"valid",
		"tampered_payload",
		"tampered_envelope",
		"expired",
		"not_yet_valid",
		"wrong_kid",
		"revoked_kid",
		"rollback",
		"oversized",
		"gzip_bomb",
		"missing_required_formatter",
	}
	for idx, vec := range fx.Vectors {
		if vec.ID != wantOrder[idx] {
			t.Fatalf("vector[%d] id = %q, want %q", idx, vec.ID, wantOrder[idx])
		}
		t.Run(vec.ID, func(t *testing.T) {
			extract.ResetAdapterPackStateForTests()
			if vec.InitialHighestSeenPackSeq > 0 {
				extract.SetHighestSeenPackSeqForTests(vec.InitialHighestSeenPackSeq)
			}

			envDecoded, envSt, dErr := DecodePackEnvelope([]byte(vec.EnvelopeJSON))
			if dErr != nil {
				t.Fatalf("DecodePackEnvelope(%s) failed (%s): %v", vec.ID, envSt, dErr)
			}
			gotPre, pErr := BuildCanonicalSigningInput(envDecoded)
			if pErr != nil {
				t.Fatalf("BuildCanonicalSigningInput(%s): %v", vec.ID, pErr)
			}
			if string(gotPre) != vec.CanonicalPreimage {
				t.Fatalf("canonical preimage mismatch for %s:\ngot:\n%s\nwant:\n%s", vec.ID, string(gotPre), vec.CanonicalPreimage)
			}

			gzBytes, bErr := base64.StdEncoding.DecodeString(vec.PayloadGzipBase64)
			if bErr != nil {
				t.Fatalf("decode PayloadGzipBase64(%s): %v", vec.ID, bErr)
			}

			res := VerifyAndLoadAdapterPack(gzBytes, []byte(vec.EnvelopeJSON), now)
			if res.OK != vec.ExpectedOK || res.Status != vec.ExpectedStatus || res.ActivePackSeq != vec.ExpectedActivePackSeq {
				t.Fatalf("vector %q mismatch:\ngot:  %+v\nwant: ok=%v status=%q activePackSeq=%d",
					vec.ID, res, vec.ExpectedOK, vec.ExpectedStatus, vec.ExpectedActivePackSeq)
			}
			if vec.ProbeTwinURL != "" {
				twin, matched := extract.ResolveDeclarativeTwin(vec.ProbeTwinURL)
				if !matched || twin == nil || twin.FetchURL != vec.ProbeExpectedFetchURL {
					t.Fatalf("vector %q probe URL %q did not resolve to %q (matched=%v twin=%+v)",
						vec.ID, vec.ProbeTwinURL, vec.ProbeExpectedFetchURL, matched, twin)
				}
			}
		})
	}
}

// TestLiveManifestPackActivatesAgainstEmbeddedBaseline is the live counterpart of the frozen `valid` vector: it
// builds a pack from the current embedded compiled.json plus the demo adapter at test time (no committed fixture),
// signs it with the deterministic test key, and checks that it activates against the real embedded baseline with
// every required formatter compiled in. Adapter PRs change this pack's bytes freely without touching testdata.
func TestLiveManifestPackActivatesAgainstEmbeddedBaseline(t *testing.T) {
	activePub, activePriv := deterministicTestKeypair("edgefetch-test-only-adapter-pack-ed25519-seed-active-v1")
	restoreKeys := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{{
		Kid:                "test-ef-pack-live",
		Alg:                "Ed25519",
		PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(activePub),
		NotBeforeSeq:       1,
	}})
	defer restoreKeys()
	extract.ResetAdapterPackStateForTests()
	defer extract.ResetAdapterPackStateForTests()

	rawBase, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("EmbeddedCompiledManifestJSON: %v", err)
	}
	var baseBundle rawBundleForBuild
	if err := json.Unmarshal(rawBase, &baseBundle); err != nil {
		t.Fatalf("Unmarshal embedded compiled.json: %v", err)
	}
	candBundle := rawBundleForBuild{
		Version:   baseBundle.Version,
		Manifests: append(append([]extract.DeclarativeAdapterManifest(nil), baseBundle.Manifests...), packVectorDemoManifest(t)),
	}
	candJSON := []byte(marshalCompactJSON(t, candBundle))

	gz, env, _, err := BuildUnsignedPack(candJSON, BuildOptions{
		PackVersion:      "2026.12.02.1",
		PackSeq:          1042,
		IssuedAt:         time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC),
		ExpiresAt:        time.Date(2027, 3, 2, 6, 0, 0, 0, time.UTC),
		MinEngineVersion: extract.DefaultEngineVersion,
		MaxDSLVersion:    2,
		BaselineJSON:     rawBase,
	})
	if err != nil {
		t.Fatalf("BuildUnsignedPack(live manifest): %v", err)
	}
	for _, rf := range env.RequiredFormatters {
		if !extract.IsCompiledInFormatterID(rf) {
			t.Errorf("live manifest requires formatter %q that is not compiled into this engine", rf)
		}
	}
	if err := SignPackEnvelope(&env, "test-ef-pack-live", activePriv); err != nil {
		t.Fatalf("SignPackEnvelope: %v", err)
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	res := VerifyAndLoadAdapterPack(gz, []byte(marshalCompactJSON(t, env)), now)
	if !res.OK || res.Status != "activated" || res.ActivePackSeq != 1042 {
		t.Fatalf("live manifest pack did not activate against the embedded baseline: %+v", res)
	}
	twin, matched := extract.ResolveDeclarativeTwin("https://pack-vector-demo.example.org/items/widget-1")
	if !matched || twin == nil || twin.FetchURL != "https://pack-vector-demo.example.org/api/items/widget-1.json" {
		t.Fatalf("demo twin did not resolve after live pack activation (matched=%v twin=%+v)", matched, twin)
	}
}

func TestDualSignatureKeyRotationAndRevokedKeyRejection(t *testing.T) {
	extract.ResetAdapterPackStateForTests()
	defer extract.ResetAdapterPackStateForTests()

	oldPub, oldPriv := deterministicTestKeypair("rotation-old-key-seed")
	newPub, newPriv := deterministicTestKeypair("rotation-new-key-seed")

	rawBase, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("EmbeddedCompiledManifestJSON: %v", err)
	}
	issuedAt := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	expiresAt := time.Date(2027, 3, 2, 6, 0, 0, 0, time.UTC)
	gz, env, _, err := BuildUnsignedPack(rawBase, BuildOptions{
		PackVersion:      "2026.12.02.5",
		PackSeq:          500,
		GitTag:           "pack-v2026.12.02.5",
		IssuedAt:         issuedAt,
		ExpiresAt:        expiresAt,
		MinEngineVersion: extract.DefaultEngineVersion,
		MaxDSLVersion:    2,
	})
	if err != nil {
		t.Fatalf("BuildUnsignedPack: %v", err)
	}

	// Dual-sign with both old (revoked/retired) and new (active) keys (`PACKS-RFC` §6.1).
	if err := SignPackEnvelope(&env, "ef-old-retired", oldPriv); err != nil {
		t.Fatalf("SignPackEnvelope(old): %v", err)
	}
	if err := SignPackEnvelope(&env, "ef-new-active", newPriv); err != nil {
		t.Fatalf("SignPackEnvelope(new): %v", err)
	}
	sigJSON := []byte(marshalCompactJSON(t, env))

	// 1. If ONLY revoked key is in ring -> rejected_unknown_kid
	restoreRevoked := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{{
		Kid:                "ef-old-retired",
		Alg:                "Ed25519",
		PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(oldPub),
		Revoked:            true,
	}})
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	resRev := VerifyAndLoadAdapterPack(gz, sigJSON, now)
	restoreRevoked()
	if resRev.OK || resRev.Status != "rejected_unknown_kid" {
		t.Fatalf("expected revoked-only key ring to fail with rejected_unknown_kid, got %+v", resRev)
	}

	// 2. With old revoked + new active key (`notBeforeSeq: 400`) -> dual-signed pack activates cleanly!
	restoreDual := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{
		{
			Kid:                "ef-old-retired",
			Alg:                "Ed25519",
			PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(oldPub),
			Revoked:            true,
		},
		{
			Kid:                "ef-new-active",
			Alg:                "Ed25519",
			PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(newPub),
			NotBeforeSeq:       400,
		},
	})
	defer restoreDual()
	resOK := VerifyAndLoadAdapterPack(gz, sigJSON, now)
	if !resOK.OK || resOK.Status != "activated" || resOK.ActivePackSeq != 500 {
		t.Fatalf("expected dual-signed pack to activate via ef-new-active, got %+v", resOK)
	}
}

func TestSyncRemoteAdapterPackDarkByDefaultAndOptInHTTPS(t *testing.T) {
	extract.ResetAdapterPackStateForTests()
	defer extract.ResetAdapterPackStateForTests()

	pub, priv := deterministicTestKeypair("sync-remote-pack-test-seed")
	restoreKeys := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{{
		Kid:                "test-sync-kid",
		Alg:                "Ed25519",
		PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(pub),
	}})
	defer restoreKeys()

	rawBase, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("EmbeddedCompiledManifestJSON: %v", err)
	}
	issuedAt := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	expiresAt := time.Date(2027, 3, 2, 6, 0, 0, 0, time.UTC)
	gz, env, stem, err := BuildUnsignedPack(rawBase, BuildOptions{
		PackVersion:      "2026.12.02.9",
		PackSeq:          901,
		GitTag:           "pack-v2026.12.02.9",
		IssuedAt:         issuedAt,
		ExpiresAt:        expiresAt,
		MinEngineVersion: extract.DefaultEngineVersion,
		MaxDSLVersion:    2,
	})
	if err != nil {
		t.Fatalf("BuildUnsignedPack: %v", err)
	}
	if err := SignPackEnvelope(&env, "test-sync-kid", priv); err != nil {
		t.Fatalf("SignPackEnvelope: %v", err)
	}
	sigJSON := []byte(marshalCompactJSON(t, env))

	var httpHits atomic.Int32
	var srvURL string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		switch r.URL.Path {
		case "/packs/v1/latest.json":
			ptr := RemotePackPointer{
				PackSeq:       901,
				PayloadSHA256: env.PayloadSHA256,
				PayloadURL:    "https://packs.example.com/packs/v1/" + stem + ".json.gz",
				SignatureURL:  "https://packs.example.com/packs/v1/" + stem + ".sig.json",
			}
			_ = json.NewEncoder(w).Encode(ptr)
		case "/packs/v1/" + stem + ".json.gz":
			_, _ = w.Write(gz)
		case "/packs/v1/" + stem + ".sig.json":
			_, _ = w.Write(sigJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.Listener.Addr().String()

	tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: tlsCfg,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, srvURL)
			},
		},
	}

	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	// 1. DARK default (`EDGEFETCH_ENABLE_REMOTE_PACKS` unset or "false"): ZERO HTTP requests!
	for _, val := range []string{"", "false", "0"} {
		res := SyncRemoteAdapterPack(context.Background(), "https://packs.example.com/packs/v1/latest.json", client, func(k string) string {
			if k == "EDGEFETCH_ENABLE_REMOTE_PACKS" {
				return val
			}
			return ""
		}, now)
		if res.OK || httpHits.Load() != 0 || extract.ActiveAdapterPackSeq() != 0 {
			t.Fatalf("DARK VIOLATION for val=%q: hits=%d res=%+v seq=%d", val, httpHits.Load(), res, extract.ActiveAdapterPackSeq())
		}
	}

	// 2. Explicit opt-in (`EDGEFETCH_ENABLE_REMOTE_PACKS=true`) fetches, verifies, and activates seq=901!
	resOptIn := SyncRemoteAdapterPack(context.Background(), "https://packs.example.com/packs/v1/latest.json", client, func(k string) string {
		if k == "EDGEFETCH_ENABLE_REMOTE_PACKS" {
			return "true"
		}
		return ""
	}, now)
	if !resOptIn.OK || resOptIn.Status != "activated" || extract.ActiveAdapterPackSeq() != 901 || httpHits.Load() != 3 {
		t.Fatalf("expected opt-in sync to activate seq=901 in 3 GETs, got hits=%d res=%+v", httpHits.Load(), resOptIn)
	}

	// 3. Emergency kill-switch (`EDGEFETCH_DISABLE_REMOTE_PACKS=1`) reverts immediately with 0 extra HTTP requests!
	resKill := SyncRemoteAdapterPack(context.Background(), "https://packs.example.com/packs/v1/latest.json", client, func(k string) string {
		switch k {
		case "EDGEFETCH_ENABLE_REMOTE_PACKS":
			return "true"
		case "EDGEFETCH_DISABLE_REMOTE_PACKS":
			return "1"
		default:
			return ""
		}
	}, now)
	if resKill.OK || resKill.Status != "rejected_disabled" || extract.ActiveAdapterPackSeq() != 0 || httpHits.Load() != 3 {
		t.Fatalf("expected kill-switch to revert to seq=0 with 0 extra GETs, got hits=%d res=%+v", httpHits.Load(), resKill)
	}
}
