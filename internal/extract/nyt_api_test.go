package extract

import (
	"testing"
)

func TestNYTAPIRejectsErrorsAndRowsWithoutTitles(t *testing.T) {
	for name, payload := range map[string]string{
		"fault envelope": `{"fault":{"faultstring":"Invalid ApiKey"}}`,
		"status ERROR":   `{"status":"ERROR","results":[{"title":"Shadowed"}]}`,
		// Rows exist but none has a title; the hub classifier would call
		// this payload active, so it lives here rather than in the fixtures' negativeCases.
		"title-less rows":      `{"status":"OK","results":[{"url":"https://www.nytimes.com/x.html"},{"title":"   "}]}`,
		"title-less docs":      `{"status":"OK","response":{"docs":[{"headline":{"print_headline":"x"}}]}}`,
		"empty results + docs": `{"status":"OK","results":[],"response":{"docs":[]}}`,
	} {
		if _, ok := formatTwin("nyt-api", []byte(payload), nil, "https://api.nytimes.com/svc/topstories/v2/home.json"); ok {
			t.Errorf("nyt-api accepted %s", name)
		}
	}
}
