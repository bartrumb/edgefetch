package botauth

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// `Signature-Agent` changed type between protocol drafts, and the two verifiers EdgeFetch meets disagree about it.
// Cloudflare accepts only the older bare string and rejects the `key` component parameter. Shopify accepts only the
// newer dictionary, keyed by the signature label and naming the full directory URL. A request can carry one form, so
// the signer sends Shopify's to hosts known to be Shopify stores and Cloudflare's to every other host.
//
// https://shopify.dev/docs/api/usage/web-bot-auth
// https://developers.cloudflare.com/bots/reference/bot-verification/web-bot-auth/

// maxShopifyHosts bounds the remembered hosts. A full set is emptied; hosts come back with their next response.
const maxShopifyHosts = 4096

// shopifyHosts remembers the stores that said they run on Shopify. Most use their own domain, so the name alone does
// not tell. Which platform a host runs on does not depend on the signer, and signers are replaced when a node
// reconnects, so the set belongs to the process.
var shopifyHosts = struct {
	sync.RWMutex
	m map[string]struct{}
}{m: make(map[string]struct{})}

// NoteResponse records whether the host that sent resp is a Shopify store. The crawler reads a host's robots.txt before
// its pages, so the first page request is already signed in the right form.
func NoteResponse(resp *http.Response) {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil {
		return
	}
	host := strings.ToLower(resp.Request.URL.Hostname())
	if host == "" {
		return
	}
	shopify := strings.EqualFold(strings.TrimSpace(resp.Header.Get("Powered-By")), "Shopify") ||
		resp.Header.Get("X-ShopId") != ""

	shopifyHosts.RLock()
	_, known := shopifyHosts.m[host]
	shopifyHosts.RUnlock()
	// An error page may come from the edge without the store's headers, so only a success can show that a store moved away.
	succeeded := resp.StatusCode >= 200 && resp.StatusCode < 300
	if known == shopify || (known && !succeeded) {
		return
	}

	shopifyHosts.Lock()
	defer shopifyHosts.Unlock()
	if !shopify {
		delete(shopifyHosts.m, host)
		return
	}
	if len(shopifyHosts.m) >= maxShopifyHosts {
		clear(shopifyHosts.m)
	}
	shopifyHosts.m[host] = struct{}{}
}

func isShopifyHost(host string) bool {
	host = strings.ToLower(host)
	if strings.HasSuffix(host, ".myshopify.com") {
		return true
	}
	shopifyHosts.RLock()
	defer shopifyHosts.RUnlock()
	_, ok := shopifyHosts.m[host]
	return ok
}

// fullDirectoryURL returns the directory's own URL, for a directory configured either in full or as its origin.
func fullDirectoryURL(directoryURL string) string {
	u, err := url.Parse(directoryURL)
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return directoryURL
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + DirectoryPath
}
