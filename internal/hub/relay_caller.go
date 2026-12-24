package hub

import (
	"context"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// RelayCaller is the person whose request another hub handed to this one. The other hub has checked who they are and
// what they may do. It can only be set in this process (WithRelayCaller), never by a request.
type RelayCaller struct {
	// UserID is the caller's ID on that hub. Empty or "owner" is its owner.
	UserID string
	// Principal is the client they used there.
	Principal string
	// StoreArtifact keeps a page for a later read_artifact, which that hub answers, and returns its ID. It returns ""
	// when it cannot take the page.
	StoreArtifact func(markdown, visibility string) string
	// StoreRawArtifact keeps raw UTF-8 text (e.g. HTML or JSON) verbatim without Markdown sanitization and returns its
	// 64-hex SHA-256 ID, or "" when it cannot take it.
	StoreRawArtifact func(raw, visibility string) string
	// KeepPage receives each whole page that was read, before the query and maxChars. Nil when that hub has no use for it.
	KeepPage func(ReadPage)
	// OfficialAPIs are the answers of site APIs that only that hub has a key for, by the URL the site's adapter asks.
	OfficialAPIs map[string]crawl.Result
	// OnlyCached refuses a scrape that the cache does not answer, with the error `not_cached`.
	OnlyCached bool
	// Search runs a web search on that hub, which has the provider keys. Nil when it offers none. SearchMode is the mode
	// to ask for, or "".
	Search     func(ctx context.Context, req jobs.WebSearchRequest) (jobs.WebSearchReply, error)
	SearchMode string
	// KeepSalaries receives the pay ranges a jobs search read, for that hub's salaries tool.
	KeepSalaries func([]jobs.SalaryObservation)
	// MapsPlaces is that hub's Google Maps answer for a company profile: nil when the caller has no Maps access, "" when
	// it found nothing. SECContact is its operator's contact for SEC EDGAR.
	MapsPlaces *string
	SECContact string
	// KeepCatalog receives the products of a shop, one JSON object on each line, and their hashes. That hub keeps them and
	// compares them with the caller's earlier runs.
	KeepCatalog func(products string, hashes catalog.SnapshotHashBundle)
	// Describe receives what this hub's trace says about the answer, for that hub's trace.
	Describe func(attributes map[string]any)
	// CrawlStep asks for one part of a crawl, which that hub runs and stores. Nil for any other request.
	CrawlStep *CrawlStep
	// RobotsBypassHosts are the sites whose robots.txt that hub's owner lets this request ignore. This hub's own list does
	// not apply to it.
	RobotsBypassHosts []string
}

// ReadPage is a page as it was read. URL is the one that was asked for.
type ReadPage struct {
	URL, Title, Markdown, ContentState string
}

type relayCallerKey struct{}

func WithRelayCaller(ctx context.Context, c RelayCaller) context.Context {
	return context.WithValue(ctx, relayCallerKey{}, c)
}

func relayCallerOf(ctx context.Context) (RelayCaller, bool) {
	c, ok := ctx.Value(relayCallerKey{}).(RelayCaller)
	return c, ok
}

// describeAnswer puts what is known about an answer on the request's trace, here and on the hub that forwarded it.
func describeAnswer(ctx context.Context, span *otel.ActiveSpan, attributes map[string]any) {
	for name, v := range attributes {
		span.SetAttribute(name, v)
	}
	if c, _ := relayCallerOf(ctx); c.Describe != nil {
		c.Describe(attributes)
	}
}

// relayPrincipal is the principal a relayed request runs as: the owner stays the owner, anyone else is a member who can
// read and fetch.
func relayPrincipal(authenticated AuthPrincipal, c RelayCaller) AuthPrincipal {
	if c.UserID == "" || c.UserID == "owner" {
		return authenticated
	}
	return AuthPrincipal{Authenticated: true, Kind: "relay", UserID: c.UserID, Role: "member", Scopes: []string{"crawl:read", "crawl:fetch"}}
}

func (c RelayCaller) store(markdown, visibility string) string {
	if c.StoreArtifact == nil || !utf8.ValidString(markdown) {
		return ""
	}
	return c.StoreArtifact(markdown, visibility)
}

func (c RelayCaller) storeRaw(raw, visibility string) string {
	if c.StoreRawArtifact == nil || !utf8.ValidString(raw) {
		return ""
	}
	return c.StoreRawArtifact(raw, visibility)
}

// keepPage hands the whole page to the hub that asked for it.
func keepPage(ctx context.Context, out map[string]any, redact bool) {
	md := strField(out["markdown"])
	c, _ := relayCallerOf(ctx)
	compare := pageKeeperOf(ctx)
	if (c.KeepPage == nil && compare == nil) || out["ok"] != true || !utf8.ValidString(md) {
		return
	}
	title := scrapeTitle(out)
	if redact {
		title, md = extract.RedactPIIMarkdownSafe(title), extract.RedactPIIMarkdownSafe(md)
	}
	page := ReadPage{URL: strField(out["url"]), Title: title, Markdown: md, ContentState: strField(out["contentState"])}
	if compare != nil {
		compare(page)
	}
	if c.KeepPage != nil {
		c.KeepPage(page)
	}
}

// wantsWholePage reports that keepPage has a taker. A cached answer to a query is not the whole page.
func wantsWholePage(ctx context.Context) bool {
	c, _ := relayCallerOf(ctx)
	return c.KeepPage != nil || pageKeeperOf(ctx) != nil
}
