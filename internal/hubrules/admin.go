package hubrules

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The kinds of request the crawl tester of the dashboard may send.
var testFetchKinds = []string{"feed", "page", "scrape", "render", "pdf", "json"}

// TestFetch is what the crawl tester of the dashboard asks for.
type TestFetch struct {
	URL           string `json:"url"`
	Kind          string `json:"kind"`
	Target        string `json:"target"`
	Site          string `json:"site,omitempty"`
	PauseMs       int    `json:"pauseMs"`
	PauseJitterMs int    `json:"pauseJitterMs"`
	RespectRobots bool   `json:"respectRobots"`
	IncludeBody   bool   `json:"includeBody"`
}

// ReadTestFetch reads the crawl tester's request. The second value is the error code to answer with, or "".
func ReadTestFetch(fields map[string]json.RawMessage, defaultTarget string, targets []string) (TestFetch, string) {
	text := func(name string) string {
		value, _ := jsonText(fields[name])
		return strings.TrimSpace(value)
	}
	flag := func(name string, missing bool) bool {
		var value *bool
		if json.Unmarshal(fields[name], &value) != nil || value == nil {
			return missing
		}
		return *value
	}
	pause := func(name string, missing, longest float64) int {
		var value *float64
		if json.Unmarshal(fields[name], &value) != nil || value == nil {
			value = &missing
		}
		return int(math.Floor(min(longest, max(0, *value))))
	}
	f := TestFetch{
		URL: text("url"), Kind: text("kind"), Target: strings.ToLower(text("target")), Site: strings.ToLower(text("site")),
		PauseMs: pause("pauseMs", 1500, 30_000), PauseJitterMs: pause("pauseJitterMs", 750, 15_000),
		RespectRobots: flag("respectRobots", flag("robots", true)), IncludeBody: flag("includeBody", false),
	}
	if f.Target == "" {
		f.Target = defaultTarget
	}
	if f.Target == "container" {
		f.Target = "auto"
	}
	if !slices.Contains(testFetchKinds, f.Kind) {
		f.Kind = "scrape"
	}
	switch {
	case f.URL == "":
		return f, "missing_url"
	case !slices.Contains(targets, f.Target):
		return f, "invalid_target"
	case f.Site != "" && !ValidSiteID(f.Site):
		return f, "invalid_site"
	}
	return f, ""
}

var apiKeyProvider = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`) })

// ReadAPIKeyChange reads a request to store a key for a provider, or to delete it. A deletion can name the provider in
// the address instead.
func ReadAPIKeyChange(fields map[string]json.RawMessage, queryProvider string, remove bool) (provider, key string, refusal *AdminRefusal) {
	provider, _ = OptionalText(fields, "provider")
	if remove && strings.TrimSpace(queryProvider) != "" {
		provider = queryProvider
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !apiKeyProvider().MatchString(provider) {
		return "", "", &AdminRefusal{400, "invalid_provider", "Invalid provider identifier."}
	}
	if remove {
		return provider, "", nil
	}
	if key, _ = jsonText(fields["apiKey"]); strings.TrimSpace(key) == "" {
		return provider, "", &AdminRefusal{400, "invalid_api_key", "API key must be non-empty."}
	}
	return provider, key, nil
}
