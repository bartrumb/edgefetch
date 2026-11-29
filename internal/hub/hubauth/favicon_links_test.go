package hubauth

import (
	"strings"
	"testing"
)

func TestAdminHTMLPagesLinkRavenFavicon(t *testing.T) {
	pages := map[string]string{
		"sign-in":        renderAdminLoginHTML("EdgeFetch Hub", "", true, true),
		"control-center": renderAdminDashboardHTML("EdgeFetch Hub", "edgefetch", "https://hub.example.com", "csrf", "owner", "owner"),
		"github-error":   renderGitHubErrorHTML("EdgeFetch Hub", "Sign-in failed", "nope"),
		"oauth-consent":  renderOAuthConsentHTML(oauthConsentView{ServiceName: "EdgeFetch Hub", ClientName: "c", RedirectURI: "https://c.example/cb"}),
	}
	for name, html := range pages {
		head, _, ok := strings.Cut(html, "</head>")
		if !ok {
			t.Fatalf("%s: no </head>", name)
		}
		for _, want := range []string{
			`<link rel="icon" type="image/png" href="/favicon.png">`,
			`<link rel="apple-touch-icon" href="/apple-touch-icon.png">`,
		} {
			if !strings.Contains(head, want) {
				t.Fatalf("%s <head> missing %s", name, want)
			}
		}
	}
}
