package extract

import (
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
)

// PackSigningKey defines a trusted Ed25519 public key entry in the adapter pack key ring.
//
// IMPORTANT: `internal/extract` MUST remain 100% free of Go stdlib `crypto/*` imports so
// `cmd/edgefetch-wasm` (`GOOS=wasip1 GOARCH=wasm`) stays within its <= 12.00 MiB linear memory budget.
// Actual Ed25519 signature verification runs in `internal/packverify` (native Go) and WebCrypto (`hub/src/`).
type PackSigningKey struct {
	Kid                string `json:"kid"`
	Alg                string `json:"alg"`
	PublicKeyBase64URL string `json:"publicKeyBase64Url"`
	NotBeforeSeq       uint64 `json:"notBeforeSeq,omitempty"`
	DeprecatedAfterSeq uint64 `json:"deprecatedAfterSeq,omitempty"`
	Revoked            bool   `json:"revoked,omitempty"`
}

// DecodePublicKeyBytes decodes the raw 32-byte Ed25519 public key from unpadded (or padded) base64url.
func (k PackSigningKey) DecodePublicKeyBytes() ([]byte, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(k.PublicKeyBase64URL), "=")
	if trimmed == "" {
		return nil, fmt.Errorf("empty publicKeyBase64Url for kid %q", k.Kid)
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid base64url publicKeyBase64Url for kid %q: %w", k.Kid, err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("invalid Ed25519 public key length %d for kid %q (want 32)", len(raw), k.Kid)
	}
	return raw, nil
}

// DARK LAUNCH CONTRACT (`docs/adapters/PACKS-RFC.md` §1):
// No production signing key exists yet. `productionPackKeys` stays empty until pure-data route share
// reaches >= 70% (Phase 2.3) and a maintainer explicitly approves generating a protected release key.
var productionPackKeys = []PackSigningKey{}

var (
	packKeysMu   sync.RWMutex
	testPackKeys []PackSigningKey
	hasTestKeys  bool
)

// EffectiveAdapterPackKeys returns a copy of the active Ed25519 public key ring (empty during Phase 3 dark launch
// unless overridden in tests via SetTestAdapterPackKeys).
func EffectiveAdapterPackKeys() []PackSigningKey {
	packKeysMu.RLock()
	defer packKeysMu.RUnlock()
	src := productionPackKeys
	if hasTestKeys {
		src = testPackKeys
	}
	out := make([]PackSigningKey, len(src))
	copy(out, src)
	return out
}

// SetTestAdapterPackKeys overrides the active adapter pack key ring for deterministic unit/vector testing
// and returns a restore callback that reinstates the previous state.
func SetTestAdapterPackKeys(keys []PackSigningKey) (restore func()) {
	packKeysMu.Lock()
	prevKeys := make([]PackSigningKey, len(testPackKeys))
	copy(prevKeys, testPackKeys)
	prevHas := hasTestKeys

	cloned := make([]PackSigningKey, len(keys))
	copy(cloned, keys)
	testPackKeys = cloned
	hasTestKeys = true
	packKeysMu.Unlock()

	return func() {
		packKeysMu.Lock()
		testPackKeys = prevKeys
		hasTestKeys = prevHas
		packKeysMu.Unlock()
	}
}

// ResolvePackSigningKey looks up a non-revoked Ed25519 PackSigningKey eligible to sign packSeq.
// Returns status "rejected_unknown_kid" when the key is missing, revoked, wrong-alg, or outside its sequence window.
func ResolvePackSigningKey(kid string, packSeq uint64) (PackSigningKey, string, bool) {
	trimmedKid := strings.TrimSpace(kid)
	if trimmedKid == "" {
		return PackSigningKey{}, "rejected_unknown_kid", false
	}
	for _, k := range EffectiveAdapterPackKeys() {
		if k.Kid != trimmedKid {
			continue
		}
		if k.Revoked || k.Alg != "Ed25519" {
			return PackSigningKey{}, "rejected_unknown_kid", false
		}
		if k.NotBeforeSeq > 0 && packSeq < k.NotBeforeSeq {
			return PackSigningKey{}, "rejected_unknown_kid", false
		}
		if k.DeprecatedAfterSeq > 0 && packSeq > k.DeprecatedAfterSeq {
			return PackSigningKey{}, "rejected_unknown_kid", false
		}
		if _, err := k.DecodePublicKeyBytes(); err != nil {
			return PackSigningKey{}, "rejected_unknown_kid", false
		}
		return k, "", true
	}
	return PackSigningKey{}, "rejected_unknown_kid", false
}
