package crawl

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// The robots.txt check tells the crawler that a host is a Shopify store, so its first feed request already carries the
// Signature-Agent form Shopify reads. Other hosts keep the form Cloudflare reads.
func TestFirstFeedRequestToShopifyStoreUsesShopifySignature(t *testing.T) {
	var mu sync.Mutex
	agents := map[string]string{}
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Host, "shopify-") {
			w.Header().Set("Powered-By", "Shopify")
		}
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		mu.Lock()
		agents[r.Host] = r.Header.Get("Signature-Agent")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"products":[]}`))
	}))
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	const directory = "https://hub.example.com" + botauth.DirectoryPath
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, directory)
	if err != nil {
		t.Fatal(err)
	}
	c.SetBotSigner(signer)

	c.Run(context.Background(), []Request{
		{ID: "a", URL: "http://shopify-store.test/products.json", Kind: classify.KindFeed},
		{ID: "b", URL: "http://other-store.test/products.json", Kind: classify.KindFeed},
	}, Options{PauseMs: 1, RespectRobots: Bool(true)})

	for host, want := range map[string]string{
		"shopify-store.test": `sig1="` + directory + `"`,
		"other-store.test":   `"https://hub.example.com"`,
	} {
		if got := agents[host]; got != want {
			t.Errorf("%s: Signature-Agent = %s, want %s", host, got, want)
		}
	}
}
