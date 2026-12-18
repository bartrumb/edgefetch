package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// Kinds of pages that developers read. Each keeps its content, and loses the menus, banners and page footers around it.
func TestPageKindsKeepTheirContent(t *testing.T) {
	raw, err := os.ReadFile("testdata/page_kinds.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages []struct {
		Name, URL, ContentType, Body string
		Has, HasNot                  []string
	}
	if err := json.Unmarshal(raw, &pages); err != nil {
		t.Fatal(err)
	}
	for _, p := range pages {
		t.Run(p.Name, func(t *testing.T) {
			site := http.HandlerFunc(page(p.ContentType, p.Body))
			out, status := scrapeInternet(t, oneSite{site}, ScrapeRequest{URL: p.URL})
			md := strField(out["markdown"])
			if status != http.StatusOK {
				t.Fatalf("status %d: %v", status, out)
			}
			for _, want := range p.Has {
				if !strings.Contains(md, want) {
					t.Errorf("%q is missing from:\n%s", want, md)
				}
			}
			for _, noise := range p.HasNot {
				if strings.Contains(md, noise) {
					t.Errorf("%q is still in:\n%s", noise, md)
				}
			}
		})
	}
}

// oneSite answers every address with the same page, except the files a crawler looks for.
type oneSite struct{ http.Handler }

func (s oneSite) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/robots.txt") || strings.HasSuffix(r.URL.Path, "/llms.txt") {
		return internet{}.RoundTrip(r)
	}
	return internet{r.URL.Host + r.URL.Path: s.ServeHTTP}.RoundTrip(r)
}
