package crawl

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// DefaultMaxFeedBytes bounds one site feed streamed to disk (override via EDGEFETCH_MAX_FEED_BYTES, at most 1 GiB).
	DefaultMaxFeedBytes = 256 << 20
	maxFeedBytesCeiling = 1 << 30
	siteDocTimeout      = 90 * time.Second
	// maxSiteDocBytes keeps a finished document inside the hub's reply cap.
	maxSiteDocBytes = 4 << 20
)

// SiteDocSpec asks the node to run a site adapter itself when the adapter's feed is over the request's byte cap. The
// node streams the feed to disk and returns the finished document (Result.SiteDoc) instead of a cut-off body.
type SiteDocSpec struct {
	// PageURL is the page the caller asked for; the node resolves the adapter from it with its own registry.
	PageURL string `json:"pageUrl"`
	// Source is "ats" for the jobs package's board and posting feeds, otherwise a declarative adapter feed.
	Source            string `json:"source,omitempty"`
	AllowPageKeyTwins *bool  `json:"allowPageKeyTwins,omitempty"`
}

// siteDocSlot lets one large feed be spooled and parsed at a time, which bounds temp disk and memory per node.
var siteDocSlot = make(chan struct{}, 1)

// spooledResult is what the node made of a body over the byte cap: the adapter's document, the stored copy of the
// text, or both. Without a document, text is the start of the body.
type spooledResult struct {
	adapterID string
	doc       json.RawMessage
	bytes     int64
	set       *artifactset.Summary
	text      string
}

func maxFeedBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("EDGEFETCH_MAX_FEED_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return min(n, maxFeedBytesCeiling)
		}
	}
	return DefaultMaxFeedBytes
}

func siteDocTimeoutFor(ctx context.Context, r Request) time.Duration {
	if r.SiteDoc == nil && setStoreFor(ctx, r) == nil {
		return 0
	}
	return siteDocTimeout
}

// wantsSiteDoc reports whether a body over the byte cap may be finished on this node. Challenges and error pages never
// qualify: they are classified from the prefix exactly as before.
func wantsSiteDoc(r Request, resp *http.Response, prefix []byte) bool {
	return r.SiteDoc != nil && r.SiteDoc.PageURL != "" && servedNormally(resp, prefix)
}

// spoolLargeBody writes prefix plus the rest of the response to a temp file, runs the page's site adapter over it when
// the request names one, and stores the text when store is not nil. It returns nil when the body is over the disk cap
// or nothing came of it; the caller then reports it as too large.
func spoolLargeBody(r Request, resp *http.Response, prefix []byte, store SetStore) (*spooledResult, error) {
	ctx := resp.Request.Context()
	select {
	case siteDocSlot <- struct{}{}:
		defer func() { <-siteDocSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	limit := maxFeedBytes()
	if r.SiteDoc == nil {
		limit = min(limit, artifactset.MaxBytes) // nothing else can use a larger body
	}
	if resp.ContentLength > limit {
		return nil, nil
	}
	f, err := os.CreateTemp("", "edgefetch-feed-*.tmp")
	if err != nil {
		return nil, nil
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}()
	if _, err := f.Write(prefix); err != nil {
		return nil, nil
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit-int64(len(prefix))+1))
	if err != nil {
		if r.SiteDoc == nil {
			return nil, nil
		}
		return nil, err
	}
	size := n + int64(len(prefix))
	if size > limit {
		return nil, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, nil
	}
	contentType := resp.Header.Get("Content-Type")
	if r.SiteDoc == nil {
		set, text := storeSet(ctx, store, r, contentType, size, f)
		if set == nil {
			return nil, nil
		}
		return &spooledResult{bytes: size, set: set, text: text}, nil
	}
	var priced map[string]string
	if cur := cartCurrencyFromSetCookie(resp.Header); cur != "" {
		priced = map[string]string{CartCurrencyHeader: cur}
	}
	id, doc := formatSiteFeed(*r.SiteDoc, r.URL, f, size, priced)
	if doc == nil {
		return nil, nil
	}
	raw, err := json.Marshal(doc)
	if err != nil || len(raw) > maxSiteDocBytes {
		return nil, nil
	}
	set, _ := storeSet(ctx, store, r, contentType, size, f)
	return &spooledResult{adapterID: id, doc: raw, bytes: size, set: set}, nil
}

// formatSiteFeed resolves the adapter for spec.PageURL and formats the feed fetched from feedURL. The adapter must
// trust feedURL, so a caller cannot pair one site's page with another site's response. headers carries what the
// adapter may read from the response (the storefront currency, see extract.DeclarativeTwinMatch.WithResponseHeaders).
func formatSiteFeed(spec SiteDocSpec, feedURL string, feed io.Reader, size int64, headers map[string]string) (string, any) {
	if spec.Source == "ats" {
		ats := jobs.ResolveATSPreFetchSpec(spec.PageURL)
		if ats == nil || !sameHTTPSHost(ats.FetchURL, feedURL) {
			return "", nil
		}
		if doc := ats.FormatReader(feed, size, spec.PageURL, jobs.DefaultHTMLToMD); doc != nil && strings.TrimSpace(doc.Markdown) != "" {
			return ats.ID, doc
		}
		return "", nil
	}
	twin, ok := extract.ResolveDeclarativeTwinWithOptions(spec.PageURL, extract.DeclarativeResolveOptions{
		AllowPageKeyTwins: spec.AllowPageKeyTwins,
	})
	if !ok || twin == nil || !twin.ValidateRedirectTarget(feedURL) {
		return "", nil
	}
	if doc, ok := twin.WithResponseHeaders(headers).FormatReader(feed, size); ok && doc != nil && strings.TrimSpace(doc.Markdown) != "" {
		return twin.ID, doc
	}
	return "", nil
}

func sameHTTPSHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Scheme == "https" && ub.Scheme == "https" && strings.EqualFold(ua.Host, ub.Host)
}
