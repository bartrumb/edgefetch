package botauth

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"testing"
	"time"
)

const testDirectory = "https://hub.example.com" + DirectoryPath

func noteFrom(rawURL string, status int, headers ...string) {
	u, _ := url.Parse(rawURL)
	h := http.Header{}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	NoteResponse(&http.Response{StatusCode: status, Header: h, Request: &http.Request{URL: u}})
}

func signatureAgentFor(t *testing.T, rawURL string) string {
	t.Helper()
	kp, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewSigner(kp.PrivateKeySeedB64URL, testDirectory)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := signer.SignRequest(req, time.Unix(1_760_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	return req.Header.Get("Signature-Agent")
}

const (
	cloudflareForm = `"https://hub.example.com"`
	shopifyForm    = `sig1="` + testDirectory + `"`
)

// Rebuilds the signature base from Shopify's published rules rather than from the signer's own code.
func TestShopifyRequestMeetsShopifysPublishedRules(t *testing.T) {
	noteFrom("https://shop-rules.example/robots.txt", 200, "Powered-By", "Shopify")
	kp, _ := GenerateKeyPair()
	pub, _ := ParsePublicKey(kp.PublicKeyB64URL)
	for name, dir := range map[string]string{"full URL": testDirectory, "origin": "https://hub.example.com", "origin with slash": "https://hub.example.com/"} {
		t.Run(name, func(t *testing.T) {
			signer, err := NewSigner(kp.PrivateKeySeedB64URL, dir)
			if err != nil {
				t.Fatal(err)
			}
			target := "https://shop-rules.example/products.json?limit=1"
			req, _ := http.NewRequest(http.MethodGet, target, nil)
			if err := signer.SignRequest(req, time.Unix(1_760_000_000, 0)); err != nil {
				t.Fatal(err)
			}
			if got := req.Header.Get("Signature-Agent"); got != shopifyForm {
				t.Fatalf("Signature-Agent = %s, want %s", got, shopifyForm)
			}
			in := regexp.MustCompile(`^sig1=(\("@authority" "@method" "@target-uri" "signature-agent";key="sig1"\);created=(\d+);expires=(\d+);keyid="([^"]+)";alg="ed25519";.*tag="web-bot-auth")$`).
				FindStringSubmatch(req.Header.Get("Signature-Input"))
			if in == nil {
				t.Fatalf("Signature-Input = %s", req.Header.Get("Signature-Input"))
			}
			created, _ := strconv.Atoi(in[2])
			expires, _ := strconv.Atoi(in[3])
			if life := expires - created; life <= 0 || life > 3600 {
				t.Fatalf("signature lives %d s, Shopify allows up to 3600", life)
			}
			if in[4] != kp.KeyID {
				t.Fatalf("keyid = %s, want %s", in[4], kp.KeyID)
			}
			base := `"@authority": shop-rules.example` + "\n" +
				`"@method": GET` + "\n" +
				`"@target-uri": ` + target + "\n" +
				`"signature-agent";key="sig1": "` + testDirectory + `"` + "\n" +
				`"@signature-params": ` + in[1]
			raw := req.Header.Get("Signature")
			sig, err := base64.StdEncoding.DecodeString(raw[len("sig1=:") : len(raw)-1])
			if err != nil {
				t.Fatal(err)
			}
			if !ed25519.Verify(pub, []byte(base), sig) {
				t.Fatal("signature does not match the base Shopify rebuilds")
			}
		})
	}
}

func TestSignatureAgentFormFollowsTheHost(t *testing.T) {
	check := func(when, rawURL, want string) {
		t.Helper()
		if got := signatureAgentFor(t, rawURL); got != want {
			t.Errorf("%s: Signature-Agent = %s, want %s", when, got, want)
		}
	}
	const store = "https://form-store.example/products.json"
	check("unknown host", store, cloudflareForm)
	check("shared Shopify domain", "https://Some-Store.myshopify.com/", shopifyForm)
	check("lookalike domain", "https://notmyshopify.com/", cloudflareForm)

	noteFrom("https://Form-Store.example/robots.txt", 301, "Powered-By", "Shopify")
	check("after a Shopify response", store, shopifyForm)
	check("another host", "https://www.form-store.example/", cloudflareForm)

	noteFrom(store, 429)
	check("after a refusal without the header", store, shopifyForm)
	noteFrom(store, 200)
	check("after the store moved away", store, cloudflareForm)

	noteFrom(store, 429, "X-ShopId", "123")
	check("after a refusal that names the store", store, shopifyForm)
}

func TestShopifyHostSetStaysBounded(t *testing.T) {
	for i := range maxShopifyHosts + 10 {
		noteFrom("https://bounded-"+strconv.Itoa(i)+".example/", 200, "Powered-By", "Shopify")
	}
	shopifyHosts.RLock()
	defer shopifyHosts.RUnlock()
	if n := len(shopifyHosts.m); n == 0 || n > maxShopifyHosts {
		t.Fatalf("%d hosts remembered, limit %d", n, maxShopifyHosts)
	}
}

func TestNoteResponseIgnoresIncompleteResponses(t *testing.T) {
	NoteResponse(nil)
	NoteResponse(&http.Response{})
	NoteResponse(&http.Response{Request: &http.Request{}})
	noteFrom("/relative", 200, "Powered-By", "Shopify")
}

func TestFullDirectoryURLRejectsSchemeRelativeInput(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"//hub.example.com", "//hub.example.com"},
		{"//hub.example.com/", "//hub.example.com/"},
		{"https://Hub.Example.COM", "https://hub.example.com" + DirectoryPath},
		{"https://hub.example.com/", "https://hub.example.com" + DirectoryPath},
		{testDirectory, testDirectory},
	} {
		if got := fullDirectoryURL(tc.in); got != tc.want {
			t.Errorf("fullDirectoryURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
