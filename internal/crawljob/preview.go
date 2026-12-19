package crawljob

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

// What a prompt can say about a crawl.
type promptRules struct {
	include, exclude, separator, limit, depth, subdomains, noSubdomains, sitemapOnly, noSitemap *regexp.Regexp
}

var readPromptRules = sync.OnceValue(func() promptRules {
	const paths = `\s+((?:/[a-z0-9._*-]+(?:\s*(?:,|and|or)\s*)?)+)`
	re := func(pattern string) *regexp.Regexp { return regexp.MustCompile("(?i)" + pattern) }
	return promptRules{
		include:      re(`(?:only|include|under)` + paths),
		exclude:      re(`(?:skip|exclude|ignore|avoid|without)` + paths),
		separator:    re(`\s*,\s*|\s+(?:and|or)(?:\s+|$)`),
		limit:        re(`\b(?:limit|max|up\s+to)\s+(\d{1,4})\s*(?:pages?|urls?)?\b`),
		depth:        re(`\b(?:depth|levels?)\s*(?:of|:|=|up\s+to)?\s*(\d)\b`),
		subdomains:   re(`\b(?:include|allow|across)\s+subdomains?\b`),
		noSubdomains: re(`\bno\s+subdomains?\b`),
		sitemapOnly:  re(`\bsitemap\s+only\b`),
		noSitemap:    re(`\b(?:skip|ignore|no)\s+sitemaps?\b`),
	}
})

// Preview turns instructions in plain words (`prompt`) into the parameters of a crawl. It returns the reply's body.
func Preview(payload map[string]any, address Address) (map[string]any, *callerinput.Refusal) {
	root, problem := address(payload["url"])
	if root == nil {
		return nil, callerinput.Refuse("invalid_url", problem)
	}
	weburl.ClearFragment(root)
	prompt, rules := callerinput.Text(payload["prompt"]), readPromptRules()

	pathsOf := func(re *regexp.Regexp) (paths []string) {
		for _, m := range re.FindAllStringSubmatch(prompt, -1) {
			for _, path := range rules.separator.Split(m[1], -1) {
				if path = strings.TrimSpace(path); strings.HasPrefix(path, "/") && !slices.Contains(paths, path) {
					paths = append(paths, path)
				}
			}
		}
		return paths
	}
	number := func(re *regexp.Regexp, fallback, lowest, highest int) int {
		if m := re.FindStringSubmatch(prompt); m != nil {
			n, _ := strconv.Atoi(m[1])
			return min(max(n, lowest), highest)
		}
		return fallback
	}

	include, exclude := pathsOf(rules.include), pathsOf(rules.exclude)
	data := map[string]any{
		"url":               root.String(),
		"limit":             number(rules.limit, DefaultPages, 1, MaxPages),
		"maxDiscoveryDepth": number(rules.depth, defaultDepth, 0, maxDepth),
		"allowSubdomains":   rules.subdomains.MatchString(prompt) && !rules.noSubdomains.MatchString(prompt),
		"crawlEntireDomain": len(include) == 0 && weburl.Path(root) == "/",
		"sitemap":           "include",
	}
	if rules.sitemapOnly.MatchString(prompt) {
		data["sitemap"] = "only"
	} else if rules.noSitemap.MatchString(prompt) {
		data["sitemap"] = "skip"
	}
	if len(include) > 0 {
		data["includePaths"] = include
	}
	if len(exclude) > 0 {
		data["excludePaths"] = exclude
	}
	return map[string]any{"ok": true, "success": true, "data": data}, nil
}
