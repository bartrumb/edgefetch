package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type robotsRoundTripper func(*http.Request) (*http.Response, error)

func (f robotsRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Some sites answer /robots.txt with a redirect to http:// on the same host. The rules are then read over HTTPS; no
// request goes out in clear text, and a site without an HTTPS copy or a redirect to another host stays refused.
func TestRobotsRedirectToHTTPOnSameHostIsReadOverHTTPS(t *testing.T) {
	redirects := map[string]string{
		"https://slash.example/robots.txt": "http://slash.example/robots.txt/",
		"https://port.example/robots.txt":  "http://port.example:80/rules",
		"https://loop.example/robots.txt":  "http://loop.example/robots.txt",
		"https://other.example/robots.txt": "http://elsewhere.example/robots.txt",
		"https://odd.example/robots.txt":   "http://odd.example:8080/robots.txt",
	}
	var asked []string
	tr := robotsRoundTripper(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		resp := &http.Response{StatusCode: 200, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /private\n"))}
		if to := redirects[r.URL.String()]; to != "" {
			resp.StatusCode = http.StatusMovedPermanently
			resp.Header.Set("Location", to)
		}
		return resp, nil
	})
	c := NewCrawler(tr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	for host, wantOK := range map[string]bool{"slash.example": true, "port.example": true, "loop.example": false, "other.example": false, "odd.example": false} {
		ent, _ := c.fetchRobots(context.Background(), &url.URL{Scheme: "https", Host: host})
		if ent.Distressed == wantOK {
			t.Errorf("%s: distressed = %v (%s)", host, ent.Distressed, ent.Reason)
		}
		if wantOK && !strings.Contains(ent.RawBody, "Disallow: /private") {
			t.Errorf("%s: the site's rules were not read: %+v", host, ent)
		}
		if !wantOK && host != "odd.example" && !strings.Contains(ent.Reason, "HTTPS-to-HTTP redirect downgrade") {
			t.Errorf("%s: reason = %q", host, ent.Reason)
		}
	}
	for _, u := range asked {
		if !strings.HasPrefix(u, "https://") {
			t.Errorf("asked in clear text: %s", u)
		}
	}
}
