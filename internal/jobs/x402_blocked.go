package jobs

import (
	"fmt"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func mergeHigherAtomicAmount(existing, incoming string, hasIncoming bool) string {
	if !hasIncoming {
		return existing
	}
	if existing == "" {
		return incoming
	}
	if compareCanonicalDigits(incoming, existing) > 0 {
		return incoming
	}
	return existing
}

// BuildBlockedInfo builds an ethical blocked diagnostic & alternative suggestion without ever bypassing blocks or paying automatically.
func BuildBlockedInfo(urlStr, outcome, problem string, status int, headers map[string]string, rawBody string) *BlockedSuggestion {
	outStr := strings.ToLower(outcome)
	probStr := problem

	host := ""
	pathname := ""
	if u, ok := parseStrictURL(urlStr); ok {
		host = strings.ToLower(u.Hostname())
		pathname = u.EscapedPath()
		if pathname == "" {
			pathname = "/"
		}
	}

	// HTTP 402 Payment Required / x402
	if status == 402 || outStr == "payment_required" {
		parsedPayment := ParseX402PaymentTerms(402, headers, rawBody, host)
		price := ""
		var termsPtr *X402PaymentTerms
		if parsedPayment != nil {
			price = parsedPayment.Price
			if !parsedPayment.Terms.IsEmpty() {
				tCopy := parsedPayment.Terms
				termsPtr = &tCopy
			}
		}
		originLabel := host
		if originLabel == "" {
			originLabel = "This origin"
		}
		suggestion := fmt.Sprintf("%s returned HTTP 402 Payment Required. EdgeFetch never pays automatically; inform the user or select a free public source.", originLabel)
		if price != "" {
			suggestion = fmt.Sprintf("%s requires payment (%s) via HTTP 402 / x402 for this resource. EdgeFetch never pays automatically; surface the price to the user or select a free public source.", originLabel, price)
		}
		return &BlockedSuggestion{
			Reason:     "payment_required",
			Host:       host,
			Price:      price,
			Terms:      termsPtr,
			Suggestion: suggestion,
		}
	}

	// Cloudflare Content Signals (`Content-Signal: ai-input=no`)
	if outStr == "content_signal_disallowed" || reContentSignalProb.MatchString(probStr) {
		hostLabel := host
		if hostLabel == "" {
			hostLabel = "This host"
		}
		return &BlockedSuggestion{
			Reason:     "content-signal",
			Host:       host,
			Signal:     "ai-input=no",
			Suggestion: fmt.Sprintf("%s declares `Content-Signal: ai-input=no` in robots.txt, opting out of agent input retrieval. Respect the publisher's preference and use an official API or opted-in source instead.", hostLabel),
		}
	}

	if classify.IsDNSNotFound(outStr, probStr) {
		return nil
	}

	isRobots := reRobotsProb.MatchString(probStr) || outStr == "robots_disallowed"
	isChallenge := outStr == "challenge" ||
		reChallengeProb.MatchString(probStr) ||
		(status == 403 && reChallenge403Prob.MatchString(probStr))

	if !isRobots && !isChallenge {
		return nil
	}

	reason := "challenge"
	if isRobots {
		reason = "robots"
	}

	if reason == "robots" && extract.IsWikimediaHost(host) {
		return &BlockedSuggestion{
			Reason:     "robots",
			Host:       host,
			Suggestion: extract.BuildWikimediaRobotsSuggestion(host),
		}
	}

	if strings.Contains(host, "api.smartrecruiters.com") {
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: "api.smartrecruiters.com disallows automated access in robots.txt. Scrape the public HTML posting on `https://jobs.smartrecruiters.com/{Company}/{JobId}` instead (it embeds structured schema.org JobPosting metadata).",
		}
	}

	if reBlockedJobBoards.MatchString(host) {
		via := "requests with an anti-bot challenge"
		if reason == "robots" {
			via = "crawlers via robots.txt"
		}
		return &BlockedSuggestion{
			Reason: reason,
			Host:   host,
			Suggestion: fmt.Sprintf("%s blocks automated %s. ", host, via) +
				"Run `jobs` or `search` with `site:job-boards.greenhouse.io OR site:jobs.ashbyhq.com OR site:jobs.lever.co OR site:myworkdayjobs.com \"<company> <role>\"` (or `builtin.com`) to read the employer's official posting directly.",
		}
	}

	if host == "pypi.org" && rePyPIJSONPath.MatchString(pathname) {
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: "pypi.org disallows /pypi/*/json in robots.txt; scrape https://pypi.org/project/<package>/ instead.",
		}
	}

	if host == "openstreetmap.org" || strings.HasSuffix(host, ".openstreetmap.org") {
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: "openstreetmap.org disallows /node/, /way/, /relation/, and /api/ in robots.txt to protect community servers. Query Nominatim, the Overpass API, or bulk Planet.osm extracts instead.",
		}
	}

	if host == "npr.org" || strings.HasSuffix(host, ".npr.org") {
		via := "bot protection"
		if reason == "robots" {
			via = "robots.txt"
		}
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: fmt.Sprintf("%s blocks automated HTML scraping via %s. Fetch NPR's official public RSS feeds instead: `https://feeds.npr.org/1001/rss.xml` (News), `https://feeds.npr.org/1003/rss.xml` (US), or `https://feeds.npr.org/1004/rss.xml` (World).", host, via),
		}
	}

	if host == "bbc.com" || strings.HasSuffix(host, ".bbc.com") || host == "bbc.co.uk" || strings.HasSuffix(host, ".bbc.co.uk") {
		via := "bot protection"
		if reason == "robots" {
			via = "robots.txt"
		}
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: fmt.Sprintf("%s restricts automated HTML scraping via %s. Fetch BBC News's official public RSS feed instead: `https://feeds.bbci.co.uk/news/rss.xml` (or `https://feeds.bbci.co.uk/news/world/rss.xml`).", host, via),
		}
	}

	if host == "apnews.com" || strings.HasSuffix(host, ".apnews.com") || host == "reuters.com" || strings.HasSuffix(host, ".reuters.com") {
		via := "anti-bot challenge"
		if reason == "robots" {
			via = "robots.txt"
		}
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: fmt.Sprintf("%s blocks automated HTML scraping via %s. Call `search` with `topic: \"news\"` or scrape official broadcaster RSS feeds (`https://www.cbsnews.com/latest/rss/main`, `https://feeds.nbcnews.com/nbcnews/public/news`, `https://feeds.npr.org/1001/rss.xml`, `https://feeds.bbci.co.uk/news/rss.xml`).", host, via),
		}
	}

	hostLabel := host
	if hostLabel == "" {
		hostLabel = "This host"
	}
	if reason == "robots" {
		return &BlockedSuggestion{
			Reason:     reason,
			Host:       host,
			Suggestion: fmt.Sprintf("%s disallows this path in robots.txt. Use `search` for official documentation, public API endpoints, or search snippets instead.", hostLabel),
		}
	}
	return &BlockedSuggestion{
		Reason:     reason,
		Host:       host,
		Suggestion: fmt.Sprintf("%s returned an anti-bot challenge. Do not retry this URL; use `search` to find an official mirror, package registry, or primary source.", hostLabel),
	}
}
