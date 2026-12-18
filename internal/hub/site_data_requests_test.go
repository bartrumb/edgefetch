package hub

import (
	"net/http"
	"strings"
	"testing"
)

const otherHost = "elsewhere.example.org"

// requestLog notes the host of each request before it is answered.
type requestLog struct {
	internet
	hosts []string
}

func (l *requestLog) RoundTrip(r *http.Request) (*http.Response, error) {
	l.hosts = append(l.hosts, r.URL.Host)
	return l.internet.RoundTrip(r)
}

func (l *requestLog) asked(host string) bool {
	for _, h := range l.hosts {
		if h == host {
			return true
		}
	}
	return false
}

// A page vouches for its own data: the API of its site, or the Markdown copy next to it. Another host does not, so a
// redirect there is refused before the host hears of it, and the page itself answers.
func TestSiteDataIsNotReadFromAnotherHost(t *testing.T) {
	away := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+otherHost+"/data", http.StatusFound)
	}
	html := page("text/html", "<html><head><title>Origin</title></head><body><main><h1>Origin</h1><p>"+strings.Repeat("The text of the page itself. ", 40)+"</p></main></body></html>")
	for name, tc := range map[string]struct {
		url   string
		sites internet
		asked string
	}{
		"site API": {"https://crates.io/crates/serde", internet{"crates.io/crates/serde": html, "crates.io/api/v1/crates/serde": away}, "crates.io"},
		"Markdown copy": {"https://docs.example.com/guide", internet{
			"docs.example.com/guide":    html,
			"docs.example.com/llms.txt": page("text/markdown", "# Docs\n\n- [Guide](https://docs.example.com/guide.md)\n"),
			"docs.example.com/guide.md": away,
		}, "docs.example.com"},
		"GitHub file": {"https://github.com/acme/widgets/blob/main/README.md", internet{
			"github.com/acme/widgets/blob/main/README.md": html, "raw.githubusercontent.com/acme/widgets/main/README.md": away,
		}, "raw.githubusercontent.com"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.sites[otherHost+"/data"] = page("text/markdown", strings.Repeat("Words from another host. ", 20))
			log := &requestLog{internet: tc.sites}
			out, status := scrapeInternet(t, log, ScrapeRequest{URL: tc.url})
			if status != http.StatusOK || !strings.Contains(strField(out["markdown"]), "The text of the page itself.") {
				t.Errorf("the page does not answer: %d %v", status, out)
			}
			if strings.Contains(toJSONText(t, out), "another host") || log.asked(otherHost) || !log.asked(tc.asked) {
				t.Errorf("requests went to %q, answer %v", log.hosts, out["markdown"])
			}
		})
	}
}

// Without a key, an API that requires one can only refuse. A node has no keys, so it reads the page.
func TestAnAPIThatNeedsAKeyIsNotAskedWithoutOne(t *testing.T) {
	log := &requestLog{internet: internet{
		"www.congress.gov/bill/119th-congress/house-bill/100": page("text/html", "<html><body><main><h1>Grid Act</h1><p>"+strings.Repeat("A bill about the grid. ", 40)+"</p></main></body></html>"),
	}}
	out, status := scrapeInternet(t, log, ScrapeRequest{URL: "https://www.congress.gov/bill/119th-congress/house-bill/100"})
	if status != http.StatusOK || !strings.Contains(strField(out["markdown"]), "A bill about the grid.") || log.asked("api.congress.gov") {
		t.Errorf("status %d, requests to %q, answer %v", status, log.hosts, out["markdown"])
	}
}
