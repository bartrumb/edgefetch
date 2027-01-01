package company

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
)

const aboutPageOrgJSONLD = `{"@context":"https://schema.org","@type":"Organization","name":"Acme Rockets Inc.","url":"https://acmerockets.example/",` +
	`"foundingDate":"2011-03-04","description":"Acme Rockets builds reusable sounding rockets.",` +
	`"address":{"@type":"PostalAddress","addressLocality":"Reno","addressRegion":"NV","addressCountry":"US"},` +
	`"sameAs":["https://www.linkedin.com/company/acme-rockets","https://twitter.com/acmerockets"]}`

func buildWithPages(t *testing.T, homeJSONLD string, aboutPage func(ctx context.Context) *HomepageInput) (BuiltProfile, []string) {
	t.Helper()
	page := func(title, jsonLD string) string {
		return `<!doctype html><html><head><title>` + title + `</title><script type="application/ld+json">` + jsonLD +
			`</script></head><body><h1>` + title + `</h1><p>We build rockets.</p></body></html>`
	}
	var mu sync.Mutex
	var fetched []string
	no := false
	out, err := Build(context.Background(), Request{Domain: "acmerockets.example", IncludeHiring: &no, IncludePlaces: &no, SECDisabledReason: "test"}, Fetchers{
		Page: func(ctx context.Context, u string) *HomepageInput {
			mu.Lock()
			fetched = append(fetched, u)
			mu.Unlock()
			switch {
			case strings.HasSuffix(u, "/about"):
				if aboutPage != nil {
					return aboutPage(ctx)
				}
				return &HomepageInput{URL: u, FinalURL: u, Title: "About Acme Rockets", HTML: page("About Acme Rockets", aboutPageOrgJSONLD)}
			case strings.HasSuffix(u, "acmerockets.example/"):
				return &HomepageInput{URL: u, FinalURL: u, Title: "Acme Rockets", HTML: page("Acme Rockets", homeJSONLD)}
			}
			return nil
		},
		JSON: func(context.Context, string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	return out, fetched
}

func aboutSkipReason(out BuiltProfile) string {
	for _, s := range out.SkippedSources {
		if s.Source == "about" {
			return s.Reason
		}
	}
	return ""
}

// TestBuildReadsAboutPageUnlessHomepageDescribesTheCompany covers homepages whose JSON-LD is about the site, not the
// company. The about page is where such sites keep the Organization object.
func TestBuildReadsAboutPageUnlessHomepageDescribesTheCompany(t *testing.T) {
	for name, homeJSONLD := range map[string]string{
		"WebSite only":            `{"@context":"https://schema.org","@type":"WebSite","url":"https://acmerockets.example/","potentialAction":{"@type":"SearchAction","target":"https://acmerockets.example/?s={q}"}}`,
		"BreadcrumbList only":     `{"@context":"https://schema.org","@type":"BreadcrumbList","itemListElement":[]}`,
		"Organization, name only": `{"@context":"https://schema.org","@type":"Organization","name":"Acme Rockets","url":"https://acmerockets.example/"}`,
		"Organization, no socials": `{"@context":"https://schema.org","@type":"Organization","name":"Acme Rockets","url":"https://acmerockets.example/","foundingDate":"2011",` +
			`"description":"Rockets.","address":{"@type":"PostalAddress","addressLocality":"Reno","addressCountry":"US"}}`,
	} {
		out, fetched := buildWithPages(t, homeJSONLD, nil)
		if !slices.Contains(fetched, "https://acmerockets.example/about") {
			t.Errorf("%s: the about page was not read; fetched %v", name, fetched)
			continue
		}
		if out.Founded != 2011 || out.Headquarters == nil || out.Headquarters.City != "Reno" || out.Socials == nil || out.Socials.LinkedIn == "" || out.Description == "" {
			t.Errorf("%s: profile lacks what the about page holds: %+v", name, out.Profile)
		}
		if reason := aboutSkipReason(out); reason != "" {
			t.Errorf("%s: about page reported as skipped (%s) although it was read", name, reason)
		}
	}
}

func TestBuildSkipsAboutPageWhenHomepageCoversItAndSaysSo(t *testing.T) {
	out, fetched := buildWithPages(t, aboutPageOrgJSONLD, nil)
	if slices.Contains(fetched, "https://acmerockets.example/about") {
		t.Fatalf("the about page was read although the homepage holds every field it adds; fetched %v", fetched)
	}
	if reason := aboutSkipReason(out); reason != "covered_by_homepage" {
		t.Fatalf("skipped about page must be reported, got reason %q in %+v", reason, out.SkippedSources)
	}
	if out.Founded != 2011 || out.Socials == nil || out.Socials.LinkedIn == "" {
		t.Fatalf("profile lacks the homepage's own fields: %+v", out.Profile)
	}
}

func TestBuildReportsAboutPageLostToTheDeadline(t *testing.T) {
	out, _ := buildWithPages(t, `{"@context":"https://schema.org","@type":"WebSite"}`, func(ctx context.Context) *HomepageInput {
		return nil
	})
	if reason := aboutSkipReason(out); reason != "" {
		t.Fatalf("an about page that does not exist is not a skipped source, got %q", reason)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	no := false
	expired, err := Build(ctx, Request{Domain: "acmerockets.example", IncludeHiring: &no, IncludePlaces: &no}, Fetchers{
		Page: func(context.Context, string) *HomepageInput { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if reason := aboutSkipReason(expired); reason != "deadline_exceeded" {
		t.Fatalf("want deadline_exceeded for the about page, got %q in %+v", reason, expired.SkippedSources)
	}
}
