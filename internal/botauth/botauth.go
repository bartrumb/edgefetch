// Package botauth implements IETF RFC 9421 HTTP Message Signatures (`web-bot-auth`),
// `draft-meunier-http-message-signatures-directory` self-signed JWKS responses, and RFC 7638 Ed25519 JWK
// Thumbprints using only the Go standard library (`crypto/ed25519`, `crypto/sha256`, `encoding/base64`).
//
// When configured on a hub via `BOT_SIGNING_PRIVATE_KEY` (base64url 32-byte Ed25519 seed or 64-byte private key), the hub
// publishes the key directory at `/.well-known/http-message-signatures-directory` and pushes the signing seed and directory
// URL in memory to connected worker nodes over `/agent/ws`. Nodes attach cryptographic `Signature-Input`, `Signature`, and
// `Signature-Agent` headers so origins and Cloudflare Verified Bots can authenticate the crawler without static IP allowlists.
package botauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth/botkeys"
)

// DefaultSignatureTTL is the validity window (`expires - created`) stamped on outbound RFC 9421 signatures.
const DefaultSignatureTTL = botkeys.SignatureSeconds * time.Second

// DirectoryPath is the well-known path a signature agent publishes its key directory at.
const DirectoryPath = "/.well-known/http-message-signatures-directory"

// DefaultKeyNotBefore (`2026-01-01T00:00:00Z`) is the deterministic default `nbf` (Unix seconds) on published JWKs.
const DefaultKeyNotBefore = botkeys.DefaultNotBefore

// KeyPair bundles a freshly generated Ed25519 keypair, its RFC 7638 JWK thumbprint (`kid`), and ready-to-serve JWK.
type KeyPair struct {
	PrivateKeySeedB64URL string    `json:"privateKeySeed"`
	PublicKeyB64URL      string    `json:"publicKey"`
	KeyID                string    `json:"kid"`
	JWK                  PublicJWK `json:"jwk"`
}

// PublicJWK is a public key as the directory lists it.
type PublicJWK = botkeys.PublicJWK

// ComputeJWKThumbprint computes the RFC 7638 SHA-256 thumbprint (`base64url`, unpadded) of an Ed25519 public key.
// Per RFC 7638 Section 3.2, members of an OKP JWK are ordered lexicographically: `{"crv":"Ed25519","kty":"OKP","x":"..."}`
// (optional metadata fields such as `nbf` and `exp` are never included in the canonical thumbprint input).
func ComputeJWKThumbprint(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", fmt.Errorf("botauth: invalid Ed25519 public key length %d", len(pub))
	}
	sum := sha256.Sum256([]byte(botkeys.ThumbprintInput(base64.RawURLEncoding.EncodeToString(pub))))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// GenerateKeyPair mints a new cryptographically random Ed25519 keypair for RFC 9421 Web Bot Auth.
func GenerateKeyPair() (KeyPair, error) {
	return generateKeyPair(rand.Reader)
}

func generateKeyPair(rng io.Reader) (KeyPair, error) {
	pub, priv, err := ed25519.GenerateKey(rng)
	if err != nil {
		return KeyPair{}, err
	}
	kid, err := ComputeJWKThumbprint(pub)
	if err != nil {
		return KeyPair{}, err
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)
	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
	return KeyPair{
		PrivateKeySeedB64URL: seedB64,
		PublicKeyB64URL:      pubB64,
		KeyID:                kid,
		JWK:                  botkeys.NewPublicJWK(pubB64, kid, time.Now().UTC().Unix(), 0),
	}, nil
}

// ParsePrivateKey decodes a base64url or standard base64 Ed25519 seed (32 bytes) or full private key (64 bytes).
func ParsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	clean := strings.TrimSpace(encoded)
	if clean == "" {
		return nil, errors.New("botauth: empty private key")
	}
	raw, err := botkeys.DecodeBase64(clean)
	if err != nil {
		return nil, fmt.Errorf("botauth: invalid base64 key: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(derived, raw) {
			return nil, errors.New("botauth: Ed25519 private key public portion does not match seed")
		}
		return derived, nil
	default:
		return nil, fmt.Errorf("botauth: expected 32-byte seed or 64-byte Ed25519 private key, got %d bytes", len(raw))
	}
}

// Signer signs outbound HTTP requests per IETF RFC 9421 (`tag="web-bot-auth"`) and signs directory responses
// per `draft-meunier-http-message-signatures-directory` (`tag="http-message-signatures-directory"`).
type Signer struct {
	priv         ed25519.PrivateKey
	pub          ed25519.PublicKey
	keyID        string
	directoryURL string
	// agent is the `Signature-Agent` value: the directory's origin when it sits at DirectoryPath, as verifiers
	// such as Cloudflare append the well-known path themselves, else the configured URL unchanged.
	agent string
	ttl   time.Duration
	nbf   int64
	exp   int64
	nonce func() string
}

// SignatureAgentValue returns the `Signature-Agent` URI for a configured directory URL: its origin when the URL is
// the standard DirectoryPath with no query, else the URL as given ("" stays "").
func SignatureAgentValue(directoryURL string) string {
	dir := strings.TrimSpace(directoryURL)
	u, err := url.Parse(dir)
	if err != nil || u.Scheme == "" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return dir
	}
	if strings.TrimSuffix(u.EscapedPath(), "/") != DirectoryPath {
		return dir
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// newNonce returns 32 random bytes as standard base64, the `nonce` signature parameter Cloudflare recommends.
func newNonce() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b[:])
}

func (s *Signer) nextNonce() string {
	if s.nonce != nil {
		return s.nonce()
	}
	return newNonce()
}

func (s *Signer) nonceParam() string {
	if n := s.nextNonce(); n != "" {
		return `;nonce="` + n + `"`
	}
	return ""
}

// NewSigner constructs an RFC 9421 Ed25519 request signer from an encoded seed/key and optional directory URL.
func NewSigner(encodedPrivKey, directoryURL string) (*Signer, error) {
	priv, err := ParsePrivateKey(encodedPrivKey)
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	kid, err := ComputeJWKThumbprint(pub)
	if err != nil {
		return nil, err
	}
	dir := strings.TrimSpace(directoryURL)
	return &Signer{
		priv:         priv,
		pub:          pub,
		keyID:        kid,
		directoryURL: dir,
		agent:        SignatureAgentValue(dir),
		ttl:          DefaultSignatureTTL,
		nbf:          DefaultKeyNotBefore,
	}, nil
}

// SetKeyValidity configures the JWK `nbf` (not-before) and optional `exp` (expiration) Unix timestamps.
func (s *Signer) SetKeyValidity(nbf, exp int64) {
	if s == nil {
		return
	}
	if nbf > 0 {
		s.nbf = nbf
	}
	if exp > s.nbf {
		s.exp = exp
	}
}

// KeyID returns the RFC 7638 JWK thumbprint identifying this signer's public key.
func (s *Signer) KeyID() string { return s.keyID }

// SeedB64URL returns the unpadded base64url 32-byte Ed25519 seed for pushing to authenticated worker nodes over `/agent/ws`.
func (s *Signer) SeedB64URL() string {
	if s == nil || len(s.priv) == 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(s.priv.Seed())
}

// DirectoryURL returns the configured key directory URL for this signer, or "" when unset.
func (s *Signer) DirectoryURL() string {
	if s == nil {
		return ""
	}
	return s.directoryURL
}

// PublicJWK returns the public OKP JWK for publishing at `/.well-known/http-message-signatures-directory`.
func (s *Signer) PublicJWK() PublicJWK {
	nbf := s.nbf
	if nbf <= 0 {
		nbf = DefaultKeyNotBefore
	}
	return botkeys.NewPublicJWK(base64.RawURLEncoding.EncodeToString(s.pub), s.keyID, nbf, s.exp)
}

// DirectoryJSON serializes the `/.well-known/http-message-signatures-directory` JSON document for this signer.
func (s *Signer) DirectoryJSON() ([]byte, error) {
	return botkeys.Directory{Keys: []PublicJWK{s.PublicJWK()}}.JSON(), nil
}

func authorityForRequest(req *http.Request) string {
	if req.Host != "" {
		return strings.ToLower(req.Host)
	}
	if req.URL != nil {
		return strings.ToLower(req.URL.Host)
	}
	return ""
}

// SignDirectoryResponse attaches RFC 9530 `Content-Digest` and an RFC 9421 self-signature over `("@authority";req)`
// (`tag="http-message-signatures-directory"`, label `sig1`, with a `nonce`), the form Cloudflare's Web Bot Auth
// documentation shows for the key directory.
func (s *Signer) SignDirectoryResponse(hdr http.Header, req *http.Request, body []byte, now time.Time) error {
	if s == nil || hdr == nil || req == nil {
		return nil
	}
	authority := authorityForRequest(req)
	if authority == "" {
		return errors.New("botauth: directory request missing @authority")
	}
	if now.IsZero() {
		now = time.Now()
	}
	sum := sha256.Sum256(body)
	contentDigest := "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
	sigParams, sigBase := botkeys.DirectorySignature(authority, s.keyID, s.nextNonce(), now.Unix())
	sigBytes := ed25519.Sign(s.priv, []byte(sigBase))
	hdr.Set("Content-Digest", contentDigest)
	hdr.Set("Signature-Input", "sig1="+sigParams)
	hdr.Set("Signature", "sig1=:"+base64.StdEncoding.EncodeToString(sigBytes)+":")
	return nil
}

// SignRequest attaches RFC 9421 `Signature-Input`, `Signature`, and (when DirectoryURL is set) `Signature-Agent` headers.
// `Signature-Agent` is the sf-string form Cloudflare verifies (draft directory-03), except to Shopify stores, which
// need the later dictionary form (shopify.go).
func (s *Signer) SignRequest(req *http.Request, now time.Time) error {
	if s == nil || req == nil || req.URL == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	authority := authorityForRequest(req)
	if authority == "" {
		return errors.New("botauth: request missing @authority")
	}
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}
	targetURI := req.URL.String()
	created := now.Unix()
	expires := now.Add(s.ttl).Unix()

	var comps []string
	var baseLines []string
	comps = append(comps, `"@authority"`, `"@method"`, `"@target-uri"`)
	baseLines = append(baseLines,
		fmt.Sprintf(`"@authority": %s`, authority),
		fmt.Sprintf(`"@method": %s`, method),
		fmt.Sprintf(`"@target-uri": %s`, targetURI),
	)

	if s.agent != "" {
		comp, member, header := `"signature-agent"`, `"`+s.agent+`"`, `"`+s.agent+`"`
		if isShopifyHost(req.URL.Hostname()) {
			member = `"` + fullDirectoryURL(s.directoryURL) + `"`
			comp, header = `"signature-agent";key="sig1"`, "sig1="+member
		}
		req.Header.Set("Signature-Agent", header)
		comps = append(comps, comp)
		baseLines = append(baseLines, comp+": "+member)
	}

	sigParams := fmt.Sprintf(
		`(%s);created=%d;expires=%d;keyid="%s";alg="ed25519"%s;tag="web-bot-auth"`,
		strings.Join(comps, " "),
		created,
		expires,
		s.keyID,
		s.nonceParam(),
	)
	baseLines = append(baseLines, fmt.Sprintf(`"@signature-params": %s`, sigParams))
	sigBase := strings.Join(baseLines, "\n")

	sigBytes := ed25519.Sign(s.priv, []byte(sigBase))
	req.Header.Set("Signature-Input", "sig1="+sigParams)
	req.Header.Set("Signature", "sig1=:"+base64.StdEncoding.EncodeToString(sigBytes)+":")
	return nil
}
