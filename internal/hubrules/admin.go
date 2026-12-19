package hubrules

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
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
