package botauth

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth/botkeys"
)

// EdgeFetch only signs. These verifiers let the tests check the signatures that it and the Worker make
// (test/fullstack-otel.e2e.mjs adds a test to this package that calls them).

// ParsePublicKey decodes a base64url or standard base64 Ed25519 public key (32 bytes).
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := botkeys.DecodeBase64(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("botauth: invalid base64 public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("botauth: expected 32-byte Ed25519 public key, got %d bytes", len(raw))
	}
	return ed25519.PublicKey(raw), nil
}

var (
	reSigInput    = regexp.MustCompile(`^sig1=(\(([^)]*)\)(?:;.*)?)$`)
	reSigValue    = regexp.MustCompile(`^sig1=:([A-Za-z0-9+/=]+):$`)
	reDirSigInput = regexp.MustCompile(`^(?:directory|sig1)=(\(([^)]*)\)(?:;.*)?)$`)
	reDirSigValue = regexp.MustCompile(`^(?:directory|sig1)=:([A-Za-z0-9+/=]+):$`)
	reCreated     = regexp.MustCompile(`;created=(\d+)`)
	reExpires     = regexp.MustCompile(`;expires=(\d+)`)
)

// VerifyDirectoryResponse verifies a `draft-meunier-http-message-signatures-directory` response signature, labelled
// `sig1` or (older EdgeFetch hubs) `directory`. It covers `"@authority";req` and, in the older form, `content-digest`,
// which must then match the body.
func VerifyDirectoryResponse(req *http.Request, respHdr http.Header, body []byte, pub ed25519.PublicKey, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("botauth: invalid public key")
	}
	digestHdr := strings.TrimSpace(respHdr.Get("Content-Digest"))
	inHdr := strings.TrimSpace(respHdr.Get("Signature-Input"))
	sigHdr := strings.TrimSpace(respHdr.Get("Signature"))
	im := reDirSigInput.FindStringSubmatch(inHdr)
	sm := reDirSigValue.FindStringSubmatch(sigHdr)
	if len(im) != 3 || len(sm) != 2 {
		return errors.New("botauth: missing or malformed directory signature headers")
	}
	sigParams := im[1]
	coversDigest := false
	for _, c := range strings.Fields(im[2]) {
		switch c {
		case `"@authority";req`:
		case `"content-digest"`:
			coversDigest = true
		default:
			return fmt.Errorf("botauth: unsupported directory signature component %s", c)
		}
	}
	if !strings.Contains(sigParams, `tag="http-message-signatures-directory"`) {
		return errors.New("botauth: missing http-message-signatures-directory tag")
	}
	if !now.IsZero() {
		nowUnix := now.Unix()
		if cm := reCreated.FindStringSubmatch(sigParams); len(cm) == 2 {
			created, _ := strconv.ParseInt(cm[1], 10, 64)
			if created > nowUnix+60 {
				return errors.New("botauth: directory signature created timestamp is in the future")
			}
		}
		if em := reExpires.FindStringSubmatch(sigParams); len(em) == 2 {
			expires, _ := strconv.ParseInt(em[1], 10, 64)
			if nowUnix > expires {
				return errors.New("botauth: directory signature has expired")
			}
		}
	}
	if coversDigest || digestHdr != "" {
		sum := sha256.Sum256(body)
		expectedDigest := "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
		if digestHdr != expectedDigest {
			return errors.New("botauth: Content-Digest mismatch")
		}
	}
	lines := []string{fmt.Sprintf(`"@authority";req: %s`, authorityForRequest(req))}
	if coversDigest {
		lines = append(lines, fmt.Sprintf(`"content-digest": %s`, digestHdr))
	}
	sigBase := strings.Join(append(lines, fmt.Sprintf(`"@signature-params": %s`, sigParams)), "\n")
	sigBytes, err := base64.StdEncoding.DecodeString(sm[1])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("botauth: invalid Ed25519 directory signature bytes")
	}
	if !ed25519.Verify(pub, []byte(sigBase), sigBytes) {
		return errors.New("botauth: Ed25519 directory signature verification failed")
	}
	return nil
}

// VerifyRequest verifies an RFC 9421 `sig1` Ed25519 signature on `req` against `pub` at timestamp `now`.
func VerifyRequest(req *http.Request, pub ed25519.PublicKey, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("botauth: invalid public key")
	}
	inHdr := strings.TrimSpace(req.Header.Get("Signature-Input"))
	sigHdr := strings.TrimSpace(req.Header.Get("Signature"))
	im := reSigInput.FindStringSubmatch(inHdr)
	sm := reSigValue.FindStringSubmatch(sigHdr)
	if len(im) != 3 || len(sm) != 2 {
		return errors.New("botauth: missing or malformed Signature-Input / Signature header")
	}
	sigParams := im[1]
	compList := strings.Fields(im[2])

	if !now.IsZero() {
		nowUnix := now.Unix()
		if cm := reCreated.FindStringSubmatch(sigParams); len(cm) == 2 {
			created, _ := strconv.ParseInt(cm[1], 10, 64)
			if created > nowUnix+60 {
				return errors.New("botauth: signature created timestamp is in the future")
			}
		}
		if em := reExpires.FindStringSubmatch(sigParams); len(em) == 2 {
			expires, _ := strconv.ParseInt(em[1], 10, 64)
			if nowUnix > expires {
				return errors.New("botauth: signature has expired")
			}
		}
	}

	var baseLines []string
	for _, quotedComp := range compList {
		comp := strings.Trim(quotedComp, `"`)
		var val string
		switch comp {
		case "@authority":
			val = authorityForRequest(req)
		case "@method":
			val = strings.ToUpper(req.Method)
			if val == "" {
				val = http.MethodGet
			}
		case "@target-uri":
			val = req.URL.String()
		default:
			val = strings.TrimSpace(req.Header.Get(comp))
			if val == "" {
				return fmt.Errorf("botauth: covered header %q is missing", comp)
			}
		}
		baseLines = append(baseLines, fmt.Sprintf(`"%s": %s`, comp, val))
	}
	baseLines = append(baseLines, fmt.Sprintf(`"@signature-params": %s`, sigParams))
	sigBase := strings.Join(baseLines, "\n")

	sigBytes, err := base64.StdEncoding.DecodeString(sm[1])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("botauth: invalid Ed25519 signature bytes")
	}
	if !ed25519.Verify(pub, []byte(sigBase), sigBytes) {
		return errors.New("botauth: Ed25519 signature verification failed")
	}
	return nil
}
