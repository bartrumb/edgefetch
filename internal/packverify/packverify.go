package packverify

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// DefaultRemotePackFetchTimeout bounds outbound HTTP requests when remote packs are explicitly opted in.
const DefaultRemotePackFetchTimeout = 15 * time.Second

func isSingleLinePrintableASCII(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// HashRequiredFormatters computes the canonical lowercase SHA-256 hex digest of sorted, deduplicated
// `requiredFormatters` joined with `\n` (`e3b0c44298...` when empty).
func HashRequiredFormatters(list []string) (string, error) {
	if len(list) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	cleaned := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		s := strings.TrimSpace(raw)
		if !isSingleLinePrintableASCII(s, 1, 128) || strings.ContainsAny(s, "\t\r\n") {
			return "", fmt.Errorf("invalid requiredFormatter entry %q", raw)
		}
		if seen[s] {
			return "", fmt.Errorf("duplicate requiredFormatter entry %q", s)
		}
		seen[s] = true
		cleaned = append(cleaned, s)
	}
	sort.Strings(cleaned)
	sum := sha256.Sum256([]byte(strings.Join(cleaned, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

// HashApprovedHostMatchChanges computes the canonical lowercase SHA-256 hex digest of sorted, deduplicated
// `(host, oldAdapterId, newAdapterId)` entries formatted as `<host>\t<oldAdapterId>\t<newAdapterId>` joined with `\n`.
func HashApprovedHostMatchChanges(list []extract.ApprovedHostMatchChange) (string, error) {
	if len(list) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	cleaned := make([]extract.ApprovedHostMatchChange, 0, len(list))
	seen := make(map[extract.ApprovedHostMatchChange]bool, len(list))
	for _, item := range list {
		h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(item.Host)), ".")
		oldID := strings.TrimSpace(item.OldAdapterID)
		newID := strings.TrimSpace(item.NewAdapterID)
		if !isSingleLinePrintableASCII(h, 1, 253) || strings.ContainsAny(h, " \t\r\n") {
			return "", fmt.Errorf("invalid approvedHostMatchChanges host %q", item.Host)
		}
		if (oldID != "" && !isSingleLinePrintableASCII(oldID, 1, 64)) || strings.ContainsAny(oldID, " \t\r\n") {
			return "", fmt.Errorf("invalid approvedHostMatchChanges oldAdapterId %q", item.OldAdapterID)
		}
		if (newID != "" && !isSingleLinePrintableASCII(newID, 1, 64)) || strings.ContainsAny(newID, " \t\r\n") {
			return "", fmt.Errorf("invalid approvedHostMatchChanges newAdapterId %q", item.NewAdapterID)
		}
		norm := extract.ApprovedHostMatchChange{Host: h, OldAdapterID: oldID, NewAdapterID: newID}
		if seen[norm] {
			return "", fmt.Errorf("duplicate approvedHostMatchChanges entry %+v", norm)
		}
		seen[norm] = true
		cleaned = append(cleaned, norm)
	}
	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].Host != cleaned[j].Host {
			return cleaned[i].Host < cleaned[j].Host
		}
		if cleaned[i].OldAdapterID != cleaned[j].OldAdapterID {
			return cleaned[i].OldAdapterID < cleaned[j].OldAdapterID
		}
		return cleaned[i].NewAdapterID < cleaned[j].NewAdapterID
	})
	lines := make([]string, len(cleaned))
	for i, c := range cleaned {
		lines[i] = c.Host + "\t" + c.OldAdapterID + "\t" + c.NewAdapterID
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

// BuildCanonicalSigningInput constructs the exact ASCII preimage specified in `PACKS-RFC` §3:
//
//	edgefetch-adapter-pack-v1\n
//	packSeq:<uint64>\n
//	packVersion:<ascii>\n
//	gitTag:<ascii>\n
//	issuedAt:<rfc3339>\n
//	expiresAt:<rfc3339>\n
//	minEngineVersion:<semver>\n
//	maxDslVersion:<uint32>\n
//	requiredFormattersSha256:<hex>\n
//	approvedHostMatchChangesSha256:<hex>\n
//	payloadBytes:<uint64>\n
//	payloadSha256:<hex>\n
func BuildCanonicalSigningInput(env extract.PackEnvelope) ([]byte, error) {
	if env.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported schemaVersion %d", env.SchemaVersion)
	}
	if !isSingleLinePrintableASCII(env.PackVersion, 1, 64) {
		return nil, fmt.Errorf("invalid packVersion %q", env.PackVersion)
	}
	if !isSingleLinePrintableASCII(env.GitTag, 1, 128) {
		return nil, fmt.Errorf("invalid gitTag %q", env.GitTag)
	}
	if !isSingleLinePrintableASCII(env.IssuedAt, 10, 64) || !isSingleLinePrintableASCII(env.ExpiresAt, 10, 64) {
		return nil, fmt.Errorf("invalid issuedAt/expiresAt")
	}
	if _, ok := extract.ParseStrictSemver3(env.MinEngineVersion); !ok || !isSingleLinePrintableASCII(env.MinEngineVersion, 5, 32) {
		return nil, fmt.Errorf("invalid minEngineVersion %q", env.MinEngineVersion)
	}
	if !isLowerHex64(env.PayloadSHA256) {
		return nil, fmt.Errorf("payloadSha256 must be 64 lowercase hex chars")
	}
	reqFmtHash, err := HashRequiredFormatters(env.RequiredFormatters)
	if err != nil {
		return nil, err
	}
	hostDiffHash, err := HashApprovedHostMatchChanges(env.ApprovedHostMatchChanges)
	if err != nil {
		return nil, err
	}

	var sb strings.Builder
	sb.Grow(512)
	sb.WriteString("edgefetch-adapter-pack-v1\n")
	sb.WriteString("packSeq:")
	sb.WriteString(strconv.FormatUint(env.PackSeq, 10))
	sb.WriteByte('\n')
	sb.WriteString("packVersion:")
	sb.WriteString(env.PackVersion)
	sb.WriteByte('\n')
	sb.WriteString("gitTag:")
	sb.WriteString(env.GitTag)
	sb.WriteByte('\n')
	sb.WriteString("issuedAt:")
	sb.WriteString(env.IssuedAt)
	sb.WriteByte('\n')
	sb.WriteString("expiresAt:")
	sb.WriteString(env.ExpiresAt)
	sb.WriteByte('\n')
	sb.WriteString("minEngineVersion:")
	sb.WriteString(env.MinEngineVersion)
	sb.WriteByte('\n')
	sb.WriteString("maxDslVersion:")
	sb.WriteString(strconv.FormatUint(uint64(env.MaxDSLVersion), 10))
	sb.WriteByte('\n')
	sb.WriteString("requiredFormattersSha256:")
	sb.WriteString(reqFmtHash)
	sb.WriteByte('\n')
	sb.WriteString("approvedHostMatchChangesSha256:")
	sb.WriteString(hostDiffHash)
	sb.WriteByte('\n')
	sb.WriteString("payloadBytes:")
	sb.WriteString(strconv.FormatUint(env.PayloadBytes, 10))
	sb.WriteByte('\n')
	sb.WriteString("payloadSha256:")
	sb.WriteString(env.PayloadSHA256)
	sb.WriteByte('\n')
	return []byte(sb.String()), nil
}

// SignPackEnvelope appends (or replaces same-kid) an Ed25519 signature over BuildCanonicalSigningInput(env).
func SignPackEnvelope(env *extract.PackEnvelope, kid string, priv ed25519.PrivateKey) error {
	if env == nil {
		return fmt.Errorf("nil PackEnvelope")
	}
	trimmedKid := strings.TrimSpace(kid)
	if !isSingleLinePrintableASCII(trimmedKid, 1, 64) {
		return fmt.Errorf("invalid signing kid %q", kid)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid Ed25519 private key length %d (want %d)", len(priv), ed25519.PrivateKeySize)
	}
	preimage, err := BuildCanonicalSigningInput(*env)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, preimage)
	sigEntry := extract.PackSignature{
		Kid: trimmedKid,
		Alg: "Ed25519",
		Sig: base64.RawURLEncoding.EncodeToString(sig),
	}
	replaced := false
	for i := range env.Signatures {
		if env.Signatures[i].Kid == trimmedKid {
			env.Signatures[i] = sigEntry
			replaced = true
			break
		}
	}
	if !replaced {
		env.Signatures = append(env.Signatures, sigEntry)
	}
	return nil
}

// ParseEd25519PrivateKey parses a 32-byte seed or 64-byte Ed25519 private key encoded in base64url, standard base64, or hex.
func ParseEd25519PrivateKey(encoded string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, fmt.Errorf("empty Ed25519 private key")
	}
	var raw []byte
	if b, err := hex.DecodeString(s); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		raw = b
	} else if b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		raw = b
	} else if b, err := base64.StdEncoding.DecodeString(s); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		raw = b
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("invalid Ed25519 key material (expected 32-byte seed or 64-byte private key in hex/base64url)")
	}
}

// GzipDeterministic compresses rawBytes with deterministic zero-timestamp gzip headers.
func GzipDeterministic(rawBytes []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	zw.ModTime = time.Unix(0, 0).UTC()
	if _, err := zw.Write(rawBytes); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecompressPackGzipBounded decompresses a `.json.gz` pack stream using `io.LimitReader(zr, maxBytes+1)` so gzip bombs
// exceeding `maxBytes` (`8 MiB`) abort immediately without unbounded memory allocation.
func DecompressPackGzipBounded(gzBytes []byte, maxBytes int) ([]byte, string, error) {
	if maxBytes <= 0 {
		maxBytes = extract.MaxAdapterPackPayloadBytes
	}
	if len(gzBytes) == 0 {
		return nil, "rejected_invalid_gzip", fmt.Errorf("empty gzip payload")
	}
	if len(gzBytes) > maxBytes {
		return nil, "rejected_oversized", fmt.Errorf("compressed pack (%d bytes) exceeds %d byte cap", len(gzBytes), maxBytes)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, "rejected_invalid_gzip", fmt.Errorf("open gzip stream: %w", err)
	}
	defer zr.Close()

	limited := io.LimitReader(zr, int64(maxBytes)+1)
	raw, readErr := io.ReadAll(limited)
	if len(raw) > maxBytes {
		return nil, "rejected_oversized", fmt.Errorf("uncompressed pack stream exceeds %d byte cap", maxBytes)
	}
	if readErr != nil {
		return nil, "rejected_invalid_gzip", fmt.Errorf("decompress gzip stream: %w", readErr)
	}
	return raw, "", nil
}

// DecodePackEnvelope strictly decodes a `.sig.json` PackEnvelope (`<= 16 KiB`, `DisallowUnknownFields`, no trailing data).
const maxSafeJSInteger = uint64(9007199254740991) // 2^53 - 1

var (
	allowedEnvelopeKeysGo = map[string]bool{
		"schemaVersion":            true,
		"packVersion":              true,
		"packSeq":                  true,
		"gitTag":                   true,
		"issuedAt":                 true,
		"expiresAt":                true,
		"minEngineVersion":         true,
		"maxDslVersion":            true,
		"requiredFormatters":       true,
		"approvedHostMatchChanges": true,
		"payloadSha256":            true,
		"payloadBytes":             true,
		"signatures":               true,
	}
	allowedHostChangeKeysGo = map[string]bool{
		"host":         true,
		"oldAdapterId": true,
		"newAdapterId": true,
	}
	allowedSignatureKeysGo = map[string]bool{
		"kid": true,
		"alg": true,
		"sig": true,
	}
)

func isStrictBase64URLNoPad(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func parseCanonicalSafeUint(v any) (uint64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := string(num)
	if len(s) == 0 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	u, err := strconv.ParseUint(s, 10, 64)
	if err != nil || u > maxSafeJSInteger {
		return 0, false
	}
	return u, true
}

func validateStrictJSONNoDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	type frame struct {
		isObj      bool
		expectKey  bool
		seenFields map[string]bool
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.isObj && top.expectKey {
				if d, isDelim := tok.(json.Delim); isDelim && d == '}' {
					stack = stack[:len(stack)-1]
					if len(stack) > 0 && stack[len(stack)-1].isObj {
						stack[len(stack)-1].expectKey = true
					}
					continue
				}
				key, ok := tok.(string)
				if !ok {
					return fmt.Errorf("expected object key")
				}
				if top.seenFields[key] {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				top.seenFields[key] = true
				top.expectKey = false
				continue
			}
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			switch d {
			case '{':
				stack = append(stack, frame{isObj: true, expectKey: true, seenFields: make(map[string]bool)})
			case '[':
				stack = append(stack, frame{isObj: false})
			case ']', '}':
				if len(stack) == 0 {
					return fmt.Errorf("unexpected closing delimiter")
				}
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
			}
			continue
		}
		if len(stack) > 0 && stack[len(stack)-1].isObj {
			stack[len(stack)-1].expectKey = true
		}
	}
	return nil
}

func validateStrictEnvelopeMap(raw []byte) error {
	if err := validateStrictJSONNoDuplicateKeys(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		return fmt.Errorf("envelope root must be an object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("trailing tokens in pack signature envelope")
	}
	for k := range root {
		if !allowedEnvelopeKeysGo[k] {
			return fmt.Errorf("unknown or case-mismatched envelope key %q", k)
		}
	}
	for _, intKey := range []string{"schemaVersion", "packSeq", "maxDslVersion", "payloadBytes"} {
		v, exists := root[intKey]
		if !exists {
			return fmt.Errorf("missing required integer field %q", intKey)
		}
		if _, ok := parseCanonicalSafeUint(v); !ok {
			return fmt.Errorf("field %q must be a canonical non-negative safe integer", intKey)
		}
	}
	for _, strKey := range []string{"packVersion", "gitTag", "issuedAt", "expiresAt", "minEngineVersion", "payloadSha256"} {
		if _, ok := root[strKey].(string); !ok {
			return fmt.Errorf("field %q must be a string", strKey)
		}
	}
	if rfRaw, hasRF := root["requiredFormatters"]; hasRF && rfRaw != nil {
		arr, ok := rfRaw.([]any)
		if !ok {
			return fmt.Errorf("requiredFormatters must be an array")
		}
		for _, item := range arr {
			s, ok := item.(string)
			if !ok || strings.TrimSpace(s) != s || !isSingleLinePrintableASCII(s, 1, 128) {
				return fmt.Errorf("invalid requiredFormatters entry")
			}
		}
	}
	if hcRaw, hasHC := root["approvedHostMatchChanges"]; hasHC && hcRaw != nil {
		arr, ok := hcRaw.([]any)
		if !ok {
			return fmt.Errorf("approvedHostMatchChanges must be an array")
		}
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return fmt.Errorf("approvedHostMatchChanges item must be an object")
			}
			for k := range m {
				if !allowedHostChangeKeysGo[k] {
					return fmt.Errorf("unknown key %q in approvedHostMatchChanges", k)
				}
			}
			for reqK := range allowedHostChangeKeysGo {
				if _, ok := m[reqK].(string); !ok {
					return fmt.Errorf("missing string %q in approvedHostMatchChanges", reqK)
				}
			}
		}
	}
	sigsRaw, ok := root["signatures"].([]any)
	if !ok || len(sigsRaw) == 0 || len(sigsRaw) > 8 {
		return fmt.Errorf("pack envelope must carry 1..8 signatures")
	}
	for _, item := range sigsRaw {
		m, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("signature item must be an object")
		}
		for k := range m {
			if !allowedSignatureKeysGo[k] {
				return fmt.Errorf("unknown key %q in signature", k)
			}
		}
		kid, okKid := m["kid"].(string)
		alg, okAlg := m["alg"].(string)
		sig, okSig := m["sig"].(string)
		if !okKid || !okAlg || !okSig || kid == "" || alg == "" || !isStrictBase64URLNoPad(sig) {
			return fmt.Errorf("invalid signature entry fields")
		}
	}
	return nil
}

func DecodePackEnvelope(rawSigJSON []byte) (extract.PackEnvelope, string, error) {
	if len(rawSigJSON) == 0 {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("empty pack signature envelope")
	}
	if len(rawSigJSON) > extract.MaxAdapterPackEnvelopeBytes {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("pack signature envelope (%d bytes) exceeds %d byte cap", len(rawSigJSON), extract.MaxAdapterPackEnvelopeBytes)
	}
	if bytes.HasPrefix(rawSigJSON, []byte{0xef, 0xbb, 0xbf}) {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("UTF-8 BOM is forbidden in pack signature envelope")
	}
	trimmed := bytes.TrimSpace(rawSigJSON)
	if err := validateStrictEnvelopeMap(trimmed); err != nil {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("invalid pack signature envelope: %w", err)
	}
	var env extract.PackEnvelope
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("decode pack signature envelope: %w", err)
	}
	if env.SchemaVersion != 1 {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("unsupported schemaVersion %d", env.SchemaVersion)
	}
	if len(env.Signatures) == 0 || len(env.Signatures) > 8 {
		return extract.PackEnvelope{}, "rejected_invalid_envelope", fmt.Errorf("pack envelope must carry 1..8 signatures")
	}
	return env, "", nil
}

// VerifyPackEnvelopeSignatures verifies that at least one signature in `env.Signatures` resolves to an active,
// non-revoked, sequence-eligible key in `extract.EffectiveAdapterPackKeys()` and passes Ed25519 verification.
func VerifyPackEnvelopeSignatures(env extract.PackEnvelope) (matchedKid string, status string, err error) {
	preimage, err := BuildCanonicalSigningInput(env)
	if err != nil {
		return "", "rejected_invalid_envelope", err
	}
	sawKnownEligibleKey := false
	for _, sigEntry := range env.Signatures {
		if sigEntry.Alg != "Ed25519" {
			continue
		}
		key, _, ok := extract.ResolvePackSigningKey(sigEntry.Kid, env.PackSeq)
		if !ok {
			continue
		}
		pubBytes, decErr := key.DecodePublicKeyBytes()
		if decErr != nil {
			continue
		}
		sawKnownEligibleKey = true
		if !isStrictBase64URLNoPad(sigEntry.Sig) {
			continue
		}
		sigRaw, sErr := base64.RawURLEncoding.DecodeString(sigEntry.Sig)
		if sErr != nil || len(sigRaw) != ed25519.SignatureSize {
			continue
		}
		if ed25519.Verify(ed25519.PublicKey(pubBytes), preimage, sigRaw) {
			return key.Kid, "", nil
		}
	}
	if !sawKnownEligibleKey {
		return "", "rejected_unknown_kid", fmt.Errorf("no active unrevoked signing key in ring matched envelope signatures")
	}
	return "", "rejected_invalid_signature", fmt.Errorf("Ed25519 signature verification failed")
}

// VerifyPackGzipCryptographic verifies the `.sig.json` Ed25519 signature, bounded `<= 8 MiB` gzip stream, and
// `payloadBytes` + `payloadSha256` digest BEFORE any JSON parsing of the decompressed payload.
func VerifyPackGzipCryptographic(gzPayload, rawSigJSON []byte) ([]byte, extract.PackEnvelope, string, error) {
	if extract.IsRemotePacksKillSwitchActive(nil) {
		extract.ResetActiveAdapterPackToBaseline()
		return nil, extract.PackEnvelope{}, "rejected_disabled", fmt.Errorf("remote adapter packs are disabled by kill-switch")
	}
	env, envStatus, err := DecodePackEnvelope(rawSigJSON)
	if err != nil {
		return nil, extract.PackEnvelope{}, envStatus, err
	}
	if _, sigStatus, sigErr := VerifyPackEnvelopeSignatures(env); sigErr != nil {
		return nil, env, sigStatus, sigErr
	}
	if env.PayloadBytes == 0 {
		return nil, env, "rejected_invalid_envelope", fmt.Errorf("envelope payloadBytes must be > 0")
	}
	if env.PayloadBytes > extract.MaxAdapterPackPayloadBytes {
		return nil, env, "rejected_oversized", fmt.Errorf("envelope payloadBytes (%d) exceeds %d byte cap", env.PayloadBytes, extract.MaxAdapterPackPayloadBytes)
	}
	rawJSON, gzStatus, gzErr := DecompressPackGzipBounded(gzPayload, int(env.PayloadBytes))
	if gzErr != nil {
		return nil, env, gzStatus, gzErr
	}
	if uint64(len(rawJSON)) != env.PayloadBytes {
		return nil, env, "rejected_tampered", fmt.Errorf("decompressed payload length %d != signed payloadBytes %d", len(rawJSON), env.PayloadBytes)
	}
	actualSum := sha256.Sum256(rawJSON)
	actualHex := hex.EncodeToString(actualSum[:])
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(env.PayloadSHA256)) != 1 {
		return nil, env, "rejected_tampered", fmt.Errorf("payload SHA-256 mismatch (got %s, signed %s)", actualHex, env.PayloadSHA256)
	}
	return rawJSON, env, "", nil
}

// VerifyAndLoadAdapterPack runs full cryptographic verification (`VerifyPackGzipCryptographic`) followed by all runtime
// security, narrowing, prompt-injection, match-capture, and atomic swap gates (`extract.LoadVerifiedAdapterPackJSON`).
func VerifyAndLoadAdapterPack(gzPayload, rawSigJSON []byte, now time.Time) extract.PackLoadResult {
	curSeq := extract.ActiveAdapterPackSeq()
	rawJSON, env, status, err := VerifyPackGzipCryptographic(gzPayload, rawSigJSON)
	if err != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        status,
			PackSeq:       env.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			PackVersion:   env.PackVersion,
			Reason:        err.Error(),
		}
	}
	_ = curSeq
	return extract.LoadVerifiedAdapterPackJSON(rawJSON, env, now)
}

// BuildOptions configures `BuildUnsignedPack` for `cmd/adapterpack build` and test vector generation.
type BuildOptions struct {
	PackVersion              string
	PackSeq                  uint64
	GitTag                   string
	IssuedAt                 time.Time
	ExpiresAt                time.Time
	MinEngineVersion         string
	MaxDSLVersion            uint32
	ApprovedHostMatchChanges []extract.ApprovedHostMatchChange
	BaselineJSON             []byte // defaults to extract.EmbeddedCompiledManifestJSON() when empty
}

type rawBundleForBuild struct {
	Version   int                                  `json:"version"`
	Manifests []extract.DeclarativeAdapterManifest `json:"manifests"`
}

// BuildUnsignedPack validates candidate `rawCompiledJSON` against the baseline (`ValidateDeclarativeManifests`,
// `VerifyPackDoesNotWidenBaseline`, `ValidatePackTemplates`, `VerifyPackMatchCaptureDiff`), compresses it with
// deterministic gzip (`<= 8 MiB`), and returns `(gzPayload, unsignedEnvelope, artifactStem, error)`.
func BuildUnsignedPack(rawCompiledJSON []byte, opts BuildOptions) ([]byte, extract.PackEnvelope, string, error) {
	if len(rawCompiledJSON) == 0 || len(rawCompiledJSON) > extract.MaxAdapterPackPayloadBytes {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("compiled.json size %d out of range 1..%d", len(rawCompiledJSON), extract.MaxAdapterPackPayloadBytes)
	}
	baseBytes := opts.BaselineJSON
	if len(baseBytes) == 0 {
		var err error
		baseBytes, err = extract.EmbeddedCompiledManifestJSON()
		if err != nil {
			return nil, extract.PackEnvelope{}, "", fmt.Errorf("read embedded baseline compiled.json: %w", err)
		}
	}
	var baseBundle, candBundle rawBundleForBuild
	decBase := json.NewDecoder(bytes.NewReader(baseBytes))
	decBase.DisallowUnknownFields()
	if err := decBase.Decode(&baseBundle); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("decode baseline compiled.json: %w", err)
	}
	for i := range baseBundle.Manifests {
		if err := extract.MaterializeDSLV2Specs(&baseBundle.Manifests[i]); err != nil {
			return nil, extract.PackEnvelope{}, "", fmt.Errorf("decode baseline compiled.json: %w", err)
		}
	}
	decCand := json.NewDecoder(bytes.NewReader(rawCompiledJSON))
	decCand.DisallowUnknownFields()
	if err := decCand.Decode(&candBundle); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("decode candidate compiled.json: %w", err)
	}
	for i := range candBundle.Manifests {
		if err := extract.MaterializeDSLV2Specs(&candBundle.Manifests[i]); err != nil {
			return nil, extract.PackEnvelope{}, "", fmt.Errorf("decode candidate compiled.json: %w", err)
		}
	}

	if err := extract.ValidateDeclarativeManifests(candBundle.Manifests); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("ValidateDeclarativeManifests: %w", err)
	}
	if err := extract.VerifyPackDoesNotWidenBaseline(baseBundle.Manifests, candBundle.Manifests); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("VerifyPackDoesNotWidenBaseline: %w", err)
	}
	if err := extract.ValidatePackTemplates(candBundle.Manifests); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("ValidatePackTemplates: %w", err)
	}
	if diffs, err := extract.VerifyPackMatchCaptureDiff(baseBundle.Manifests, candBundle.Manifests, opts.ApprovedHostMatchChanges); err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("VerifyPackMatchCaptureDiff (%d unapproved): %w", len(diffs), err)
	}

	minVer := strings.TrimSpace(opts.MinEngineVersion)
	if minVer == "" {
		minVer = extract.DefaultEngineVersion
	}
	maxDSL := opts.MaxDSLVersion
	if maxDSL == 0 {
		maxDSL = extract.MaxSupportedPackDSLVersion
	}
	issuedAt := opts.IssuedAt.UTC()
	if opts.IssuedAt.IsZero() {
		issuedAt = time.Now().UTC().Truncate(time.Second)
	}
	expiresAt := opts.ExpiresAt.UTC()
	if opts.ExpiresAt.IsZero() {
		expiresAt = issuedAt.Add(90 * 24 * time.Hour)
	}
	packVer := strings.TrimSpace(opts.PackVersion)
	if packVer == "" {
		packVer = issuedAt.Format("2006.01.02") + ".1"
	}
	gitTag := strings.TrimSpace(opts.GitTag)
	if gitTag == "" {
		gitTag = "pack-v" + packVer
	}
	if opts.PackSeq == 0 {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("packSeq must be >= 1")
	}

	sum := sha256.Sum256(rawCompiledJSON)
	shaHex := hex.EncodeToString(sum[:])
	gzBytes, err := GzipDeterministic(rawCompiledJSON)
	if err != nil {
		return nil, extract.PackEnvelope{}, "", fmt.Errorf("gzip pack payload: %w", err)
	}

	approved := opts.ApprovedHostMatchChanges
	if approved == nil {
		approved = []extract.ApprovedHostMatchChange{}
	}
	reqFormatters := extract.CollectRequiredFormatters(candBundle.Manifests)
	if reqFormatters == nil {
		reqFormatters = []string{}
	}

	env := extract.PackEnvelope{
		SchemaVersion:            1,
		PackVersion:              packVer,
		PackSeq:                  opts.PackSeq,
		GitTag:                   gitTag,
		IssuedAt:                 issuedAt.Format(time.RFC3339),
		ExpiresAt:                expiresAt.Format(time.RFC3339),
		MinEngineVersion:         minVer,
		MaxDSLVersion:            maxDSL,
		RequiredFormatters:       reqFormatters,
		ApprovedHostMatchChanges: approved,
		PayloadSHA256:            shaHex,
		PayloadBytes:             uint64(len(rawCompiledJSON)),
		Signatures:               []extract.PackSignature{},
	}
	if _, err := BuildCanonicalSigningInput(env); err != nil {
		return nil, extract.PackEnvelope{}, "", err
	}
	stem := fmt.Sprintf("pack-%d-%s", opts.PackSeq, shaHex[:12])
	return gzBytes, env, stem, nil
}

// RemotePackPointer represents `packs/v1/latest.json` or `packs/v1/canary.json` when remote packs are enabled in the future.
type RemotePackPointer struct {
	PackSeq       uint64 `json:"packSeq"`
	PayloadSHA256 string `json:"payloadSha256"`
	PayloadURL    string `json:"payloadUrl"`
	SignatureURL  string `json:"signatureUrl"`
}

func isBlockedPackFetchHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".home.arpa") || !strings.Contains(h, ".") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	return false
}

func fetchBoundedHTTPSBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("remote pack URL must be credential-free https://")
	}
	if client == nil && isBlockedPackFetchHost(u.Hostname()) {
		return nil, fmt.Errorf("remote pack URL host %q is blocked", u.Hostname())
	}
	reqCtx, cancel := context.WithTimeout(ctx, DefaultRemotePackFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	hc := client
	if hc == nil {
		hc = &http.Client{
			Timeout: DefaultRemotePackFetchTimeout,
			CheckRedirect: func(r *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many remote pack redirects")
				}
				if r.URL == nil || r.URL.Scheme != "https" || r.URL.Host == "" || r.URL.User != nil || isBlockedPackFetchHost(r.URL.Hostname()) {
					return fmt.Errorf("disallowed remote pack redirect target")
				}
				return nil
			},
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote pack HTTP %d", resp.StatusCode)
	}
	data, rErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("remote pack response exceeded %d byte cap", maxBytes)
	}
	if rErr != nil {
		return nil, rErr
	}
	return data, nil
}

// SyncRemoteAdapterPack is DARK by default (`PACKS-RFC` §1): unless `EDGEFETCH_ENABLE_REMOTE_PACKS=true`
// (and `EDGEFETCH_DISABLE_REMOTE_PACKS != "1"`), it performs ZERO network/disk reads and returns `skipped_dark_default`.
func SyncRemoteAdapterPack(ctx context.Context, pointerURL string, client *http.Client, getenv func(string) string, now time.Time) extract.PackLoadResult {
	if getenv == nil {
		getenv = os.Getenv
	}
	if extract.IsRemotePacksKillSwitchActive(getenv) {
		extract.ResetActiveAdapterPackToBaseline()
		return extract.PackLoadResult{
			OK:            false,
			Status:        "rejected_disabled",
			ActivePackSeq: 0,
			Reason:        "remote adapter packs disabled by kill-switch",
		}
	}
	if !extract.IsRemoteAdapterPacksEnabled(getenv) {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "skipped_dark_default",
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        "remote adapter packs are disabled by default (EDGEFETCH_ENABLE_REMOTE_PACKS != true)",
		}
	}
	ptrBytes, err := fetchBoundedHTTPSBytes(ctx, client, pointerURL, extract.MaxAdapterPackEnvelopeBytes)
	if err != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "fetch_failed",
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        err.Error(),
		}
	}
	var ptr RemotePackPointer
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(ptrBytes)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ptr); err != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "rejected_invalid_envelope",
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        err.Error(),
		}
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "rejected_invalid_envelope",
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        "trailing tokens in remote pack pointer JSON",
		}
	}
	if !isLowerHex64(ptr.PayloadSHA256) {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "rejected_invalid_envelope",
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        "invalid payloadSha256 in remote pack pointer JSON",
		}
	}
	if ptr.PackSeq <= extract.ActiveAdapterPackSeq() {
		return extract.PackLoadResult{
			OK:            true,
			Status:        "noop_up_to_date",
			PackSeq:       ptr.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
		}
	}
	sigBytes, err := fetchBoundedHTTPSBytes(ctx, client, ptr.SignatureURL, extract.MaxAdapterPackEnvelopeBytes)
	if err != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "fetch_failed",
			PackSeq:       ptr.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        err.Error(),
		}
	}
	envCheck, envSt, envErr := DecodePackEnvelope(sigBytes)
	if envErr != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        envSt,
			PackSeq:       ptr.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        envErr.Error(),
		}
	}
	if subtle.ConstantTimeCompare([]byte(ptr.PayloadSHA256), []byte(envCheck.PayloadSHA256)) != 1 || envCheck.PackSeq != ptr.PackSeq {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "rejected_tampered",
			PackSeq:       ptr.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        "remote pack pointer payloadSha256/packSeq does not match signed envelope",
		}
	}
	gzBytes, err := fetchBoundedHTTPSBytes(ctx, client, ptr.PayloadURL, extract.MaxAdapterPackPayloadBytes)
	if err != nil {
		return extract.PackLoadResult{
			OK:            false,
			Status:        "fetch_failed",
			PackSeq:       ptr.PackSeq,
			ActivePackSeq: extract.ActiveAdapterPackSeq(),
			Reason:        err.Error(),
		}
	}
	return VerifyAndLoadAdapterPack(gzBytes, sigBytes, now)
}
