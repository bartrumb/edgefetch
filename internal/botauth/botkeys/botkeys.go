// Package botkeys writes the directory of the keys with which the hub's nodes sign their requests (RFC 9421, RFC 7638).
// It neither hashes nor signs: the Cloudflare hub does that with WebCrypto, the Go hub with crypto/ed25519.
package botkeys

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	// DefaultNotBefore (2026-01-01) is fixed, so that the directory stays the same and can be cached.
	DefaultNotBefore int64 = 1_767_225_600
	// SignatureSeconds is how long a signature is valid.
	SignatureSeconds = 5 * 60

	keySize = 32
)

// PublicJWK is a public Ed25519 key in the directory.
type PublicJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Kid string `json:"kid,omitempty"`
	X   string `json:"x"`
	Nbf int64  `json:"nbf,omitempty"`
	Exp int64  `json:"exp,omitempty"`
}

// Directory is the JSON document with the keys.
type Directory struct {
	Keys    []PublicJWK `json:"keys"`
	Purpose string      `json:"purpose,omitempty"`
}

// ThumbprintInput is the text whose SHA-256 names a key (RFC 7638). The dates of the key are not part of it.
func ThumbprintInput(x string) string { return `{"crv":"Ed25519","kty":"OKP","x":"` + x + `"}` }

// DecodeBase64 reads standard or URL-safe base64, with or without padding.
func DecodeBase64(s string) ([]byte, error) {
	trimmed := strings.TrimRight(s, "=")
	if strings.ContainsAny(trimmed, "-_") {
		return base64.RawURLEncoding.DecodeString(trimmed)
	}
	if b, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(trimmed)
}

// PublicKeys reads a comma-separated list of public keys. What is not a key, or was there before, is left out.
func PublicKeys(list string) []string {
	keys := []string{}
	for part := range strings.SplitSeq(list, ",") {
		raw, err := DecodeBase64(strings.TrimSpace(part))
		if key := base64.RawURLEncoding.EncodeToString(raw); err == nil && len(raw) == keySize && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// Validity reads the configured dates of the keys, in Unix seconds. An end of 0 stands for no end.
func Validity(notBefore, expires string) (nbf, exp int64) {
	nbf, err := strconv.ParseInt(strings.TrimSpace(notBefore), 10, 64)
	if err != nil || nbf <= 0 {
		nbf = DefaultNotBefore
	}
	if exp, err = strconv.ParseInt(strings.TrimSpace(expires), 10, 64); err != nil || exp <= nbf {
		exp = 0
	}
	return nbf, exp
}

// NewPublicJWK describes the key x, whose thumbprint is kid.
func NewPublicJWK(x, kid string, nbf, exp int64) PublicJWK {
	return PublicJWK{Kty: "OKP", Crv: "Ed25519", Kid: kid, X: x, Nbf: nbf, Exp: exp}
}

// Distinct leaves out keys without a name and keys that were named before.
func Distinct(keys []PublicJWK) []PublicJWK {
	seen, distinct := map[string]bool{"": true}, []PublicJWK{}
	for _, key := range keys {
		if !seen[key.Kid] {
			seen[key.Kid] = true
			distinct = append(distinct, key)
		}
	}
	return distinct
}

// JSON is the body of the directory.
func (d Directory) JSON() []byte {
	body, _ := json.MarshalIndent(d, "", "  ")
	return body
}

// CacheControl is how long the directory may be kept. A signed one goes before its signature ends.
func CacheControl(signed bool) string {
	if signed {
		return "public, max-age=240"
	}
	return "public, max-age=3600"
}

// DirectorySignature returns what to put into Signature-Input after "sig1=", and the text to sign. An empty nonce is left out.
func DirectorySignature(authority, kid, nonce string, created int64) (params, base string) {
	if nonce != "" {
		nonce = `;nonce="` + nonce + `"`
	}
	params = fmt.Sprintf(`("@authority";req);created=%d;expires=%d;keyid="%s";alg="ed25519"%s;tag="http-message-signatures-directory"`,
		created, created+SignatureSeconds, kid, nonce)
	return params, fmt.Sprintf("\"@authority\";req: %s\n\"@signature-params\": %s", strings.ToLower(strings.TrimSpace(authority)), params)
}
