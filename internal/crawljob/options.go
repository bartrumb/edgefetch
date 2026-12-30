// Package crawljob holds the rules of crawls and batch scrapes: what a caller may ask for, when a job has ended, what its
// webhooks say, and which finished jobs a hub drops first.
package crawljob

import (
	"encoding/json"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/pathpattern"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

const (
	MaxPages     = 200
	DefaultPages = 25
	maxDepth     = 8
	defaultDepth = 2
	maxDelayMs   = 30_000

	// StepSeconds is how long one crawl step reads pages before handing them back.
	StepSeconds = 45
	// SmallCrawlSyncLimit is the max page limit for an MCP crawl that waits synchronously for pages.
	SmallCrawlSyncLimit = 5
	// SmallCrawlSyncWaitMs is how long a small MCP crawl waits before returning a queued handle.
	SmallCrawlSyncWaitMs = 25_000
	// InlineMarkdownMaxChars caps markdown stored inline in D1 when R2 is unavailable.
	InlineMarkdownMaxChars = 262_144
	// WebhookPreviewMaxChars caps markdown previews emitted on crawl.page webhooks.
	WebhookPreviewMaxChars = 2_000
)

// FormatCrawlID formats a crawl job identifier from a raw UUID string.
func FormatCrawlID(rawUUID string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(rawUUID), "-", "")
	if len(clean) > 24 {
		clean = clean[:24]
	}
	return "crw_" + clean
}

// Options are the settings of a crawl, as a hub stores them and sends them to a node.
type Options struct {
	UserID                 string   `json:"userId,omitempty"`
	Visibility             string   `json:"visibility,omitempty"`
	RespectRobots          *bool    `json:"respectRobots,omitempty"` // only ever false
	Limit                  int      `json:"limit"`
	MaxDepth               int      `json:"maxDepth"`
	AllowSubdomains        bool     `json:"allowSubdomains"`
	AllowExternalLinks     bool     `json:"allowExternalLinks"`
	CrawlEntireDomain      bool     `json:"crawlEntireDomain"`
	RegexOnFullURL         bool     `json:"regexOnFullURL"`
	IgnoreQueryParameters  bool     `json:"ignoreQueryParameters"`
	DeduplicateSimilarURLs bool     `json:"deduplicateSimilarURLs"`
	Sitemap                string   `json:"sitemap"`
	DelayMs                *int     `json:"delayMs,omitempty"`
	IncludePaths           []string `json:"includePaths"`
	ExcludePaths           []string `json:"excludePaths"`
	CollectionID           string   `json:"collectionId,omitempty"`
	RenderMode             string   `json:"renderMode,omitempty"`
	Webhook                *Webhook `json:"webhook,omitempty"`
	Target                 string   `json:"target"`
	Site                   string   `json:"site,omitempty"`
}

// IgnoresRobots reports whether the caller asked to ignore robots.txt. The hub's owner decides for which hosts it may.
func (o Options) IgnoresRobots() bool { return o.RespectRobots != nil && !*o.RespectRobots }

// Address reads an address that a caller gave. Without one, the text says what is wrong.
type Address func(raw any) (*url.URL, string)

// PublicAddress accepts public https:// addresses. self is the hub's own host name, which a hub never fetches from.
func PublicAddress(self string) Address {
	return func(raw any) (*url.URL, string) {
		given := callerinput.Text(raw)
		if given == "" {
			return nil, "url must be a non-empty https:// string"
		}
		u, ok := weburl.Parse(given, "")
		if !ok {
			return nil, "invalid URL: " + given
		}
		if reason, message := publichost.CheckURL(u, self); reason != "" {
			return nil, message
		}
		return u, ""
	}
}

// TargetBlockedInfo returns structured SSRF refusal metadata (phase "target" and non-identifying addressClass)
// when raw is a non-public URL rejected by SSRF policy, or nil otherwise.
func TargetBlockedInfo(raw any, selfHost string) map[string]any {
	given := callerinput.Text(raw)
	if given == "" {
		return nil
	}
	u, ok := weburl.Parse(given, "")
	if !ok {
		return nil
	}
	if reason, _ := publichost.CheckURL(u, selfHost); reason != publichost.NotPublic {
		return nil
	}
	blocked := map[string]any{"reason": "ssrf", "phase": "target", "retryable": false}
	if cls := publichost.AddressClass(u.Hostname(), selfHost); cls != "" {
		blocked["addressClass"] = cls
	}
	return blocked
}

// ReadOptions reads the request of userID for a crawl. crawlID names the collection of a caller who names none;
// payload["collectionId"] is the key that tenant.ResolveCollection gave, or the name where a hub keeps names.
func ReadOptions(payload map[string]any, userID, crawlID string, address Address) (*url.URL, Options, *callerinput.Refusal) {
	var o Options
	if callerinput.HasCookies(payload) {
		refused := callerinput.CookiesRefused(true)
		return nil, o, callerinput.Refuse(callerinput.Text(refused["error"]), callerinput.Text(refused["message"]))
	}
	root, problem := address(payload["url"])
	if root == nil {
		return nil, o, callerinput.Refuse("invalid_url", problem)
	}
	weburl.ClearFragment(root)
	if payload["respectRobots"] == false || payload["robots"] == false {
		o.RespectRobots = new(bool)
	}
	var ok bool
	if o.IncludePaths, problem, ok = pathpattern.Validate(payload["includePaths"], "includePaths"); ok {
		o.ExcludePaths, problem, ok = pathpattern.Validate(payload["excludePaths"], "excludePaths")
	}
	if !ok {
		return nil, o, callerinput.Refuse("invalid_pattern", problem)
	}
	var refusal *callerinput.Refusal
	if o.Webhook, refusal = readWebhook(payload["webhook"], address); refusal != nil {
		return nil, o, refusal
	}
	if given, isText := payload["collectionId"].(string); !isText {
		o.CollectionID = crawlID
	} else if o.CollectionID = strings.TrimSpace(given); o.CollectionID != "" && !tenant.ValidCollectionKey(o.CollectionID) {
		return nil, o, callerinput.Refuse("invalid_collection_id", "Invalid collection identifier")
	}

	o.UserID = tenant.User(userID)
	o.Visibility = "public"
	if callerinput.IsPrivate(payload, o.UserID) {
		o.Visibility = "private"
	}
	depth := payload["maxDepth"]
	if _, isNumber := callerinput.Number(depth); !isNumber {
		depth = payload["maxDiscoveryDepth"]
	}
	o.Limit = callerinput.Int(payload["limit"], DefaultPages, 1, MaxPages)
	o.MaxDepth = callerinput.Int(depth, defaultDepth, 0, maxDepth)
	o.AllowSubdomains = callerinput.Truthy(payload["allowSubdomains"])
	o.AllowExternalLinks = callerinput.Truthy(payload["allowExternalLinks"])
	o.CrawlEntireDomain = payload["crawlEntireDomain"] != false
	o.RegexOnFullURL = callerinput.Truthy(payload["regexOnFullURL"])
	o.IgnoreQueryParameters = callerinput.Truthy(payload["ignoreQueryParameters"])
	o.DeduplicateSimilarURLs = payload["deduplicateSimilarURLs"] != false
	o.Sitemap = sitemapMode(strings.ToLower(callerinput.Text(payload["sitemap"])), payload["ignoreSitemap"] == true)
	if seconds, isNumber := callerinput.Number(payload["delay"]); isNumber && seconds >= 0 {
		ms := int(min(math.Round(seconds*1000), maxDelayMs))
		o.DelayMs = &ms
	}
	if mode := callerinput.Text(payload["renderMode"]); slices.Contains([]string{"off", "auto", "always"}, mode) {
		o.RenderMode = mode
	}
	o.Target = "auto"
	if payload["target"] == "agent" {
		o.Target = "agent"
	}
	o.Site = callerinput.Text(payload["site"])
	return root, o, nil
}

func sitemapMode(asked string, ignore bool) string {
	if ignore || asked == "skip" {
		return "skip"
	}
	if asked == "only" {
		return "only"
	}
	return "include"
}

// StoredOptions are the options as a database row keeps them: without the caller's webhook secret.
func StoredOptions(o Options) any {
	if o.Webhook == nil || o.Webhook.Secret == "" {
		return o
	}
	type storedWebhook struct {
		Webhook
		Secret    string `json:"secret,omitempty"` // hides the secret of Webhook
		HasSecret bool   `json:"hasSecret"`
	}
	return struct {
		Options
		Webhook storedWebhook `json:"webhook"`
	}{o, storedWebhook{Webhook: *o.Webhook, HasSecret: true}}
}

// Webhook is where a caller wants to hear about a job.
type Webhook struct {
	URL      string          `json:"url"`
	Secret   string          `json:"secret,omitempty"`
	Events   []string        `json:"events,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}
