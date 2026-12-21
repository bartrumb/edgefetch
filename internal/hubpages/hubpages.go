// Package hubpages holds the pages that a hub shows in a browser: the admin dashboard, its sign-in page, the sign-in
// error page and the OAuth consent page. Both hubs serve these; the page text lives in the files next to this one.
package hubpages

import (
	"cmp"
	"embed"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/trackerlist"
)

//go:embed *.html dashboard
var files embed.FS

// Parts of the dashboard that only a hub with the matching endpoints shows.
const (
	MCPClients           = "mcp_clients"
	HostGaps             = "host_gaps"
	ConnectorOAuth       = "connector_oauth"
	CallerKeys           = "caller_keys"
	NodeTokens           = "node_tokens"
	Secrets              = "secrets"
	AccessPolicy         = "access_policy"
	Sharing              = "sharing"
	WorkersObservability = "workers_observability"
)

// WorkerFeatures is what the Cloudflare hub offers. The self-hosted hub has none of these.
func WorkerFeatures() []string {
	return []string{MCPClients, HostGaps, ConnectorOAuth, CallerKeys, NodeTokens, Secrets, AccessPolicy, Sharing, WorkersObservability}
}

// scripts are the parts of the dashboard's script, in the order in which they run: a later part uses what an earlier
// one declares. A part with a feature is left out together with its card.
var scripts = []struct{ file, feature string }{
	{"setup.js", ""},
	{"state.js", ""},
	{"connectors.js", ""},
	{"connector_oauth.js", ConnectorOAuth},
	{"admin_api.js", ""},
	{"secret_info.js", Secrets},
	{"caller_keys.js", CallerKeys},
	{"node_tokens.js", NodeTokens},
	{"secrets.js", Secrets},
	{"robots_bypass.js", ""},
	{"access_policy.js", AccessPolicy},
	{"sharing.js", Sharing},
	{"role_cards.js", ""},
	{"actions.js", ""},
}

// DashboardParams are the values of the dashboard page. Everything else it shows comes from /admin/api/state.
type DashboardParams struct {
	ServiceName   string   `json:"serviceName"`
	McpSlug       string   `json:"mcpSlug"`
	SampleURL     string   `json:"sampleUrl"`
	Origin        string   `json:"origin"`
	CSRF          string   `json:"csrf"`
	UserID        string   `json:"userId"`
	GitHubLogin   string   `json:"githubLogin"`
	Role          string   `json:"role"`
	Targets       []string `json:"targets"`
	DefaultTarget string   `json:"defaultTarget"`
	Features      []string `json:"-"`
}

// Dashboard renders the admin page.
func Dashboard(p DashboardParams) string {
	show := map[string]bool{"owner": p.Role == "owner"}
	for _, feature := range p.Features {
		show[feature] = true
	}
	var script []string
	for _, part := range scripts {
		if part.feature == "" || show[part.feature] {
			script = append(script, strings.TrimSuffix(read("dashboard/"+part.file), "\n"))
		}
	}
	page := filePattern().ReplaceAllStringFunc(read("dashboard/page.html"), func(m string) string {
		return strings.TrimSuffix(read("dashboard/"+filePattern().FindStringSubmatch(m)[1]), "\n")
	})
	page = strings.Replace(page, "{{script}}", strings.Join(script, "\n\n"), 1)

	viewer := p.UserID
	if p.GitHubLogin != "" {
		viewer = "@" + p.GitHubLogin
	}
	var targets strings.Builder
	for _, target := range p.Targets {
		label, selected := "agent (connected nodes only; pin one with a site)", ""
		if target == "auto" {
			label = "auto (any connected node, load-balanced)"
		}
		if target == p.DefaultTarget {
			selected = " selected"
		}
		targets.WriteString(`<option value="` + escape(target) + `"` + selected + `>` + label + `</option>`)
	}
	return fill(page, show, map[string]string{
		"service":        escape(p.ServiceName),
		"viewer":         escape(viewer + " (" + p.Role + ")"),
		"csrf":           escape(p.CSRF),
		"csrfJSON":       scriptJSON(p.CSRF),
		"originJSON":     scriptJSON(p.Origin),
		"slugJSON":       scriptJSON(p.McpSlug),
		"sampleUrl":      escape(p.SampleURL),
		"slug":           escape(p.McpSlug),
		"origin":         escape(p.Origin),
		"targets":        targets.String(),
		"trackerSource":  escape(trackerlist.SourceURL),
		"trackerLicence": escape(trackerlist.LicenseURL),
	})
}

// LoginParams are the values of the dashboard's sign-in page.
type LoginParams struct {
	ServiceName string `json:"serviceName"`
	Error       string `json:"error"`
	GitHub      bool   `json:"github"`
	OwnerToken  bool   `json:"ownerToken"`
}

// Login renders the dashboard's sign-in page.
func Login(p LoginParams) string {
	autofocus := " autofocus"
	if p.GitHub {
		autofocus = ""
	}
	return fill(read("login.html"), map[string]bool{
		"error": p.Error != "", "github": p.GitHub, "token": p.OwnerToken, "token_only": !p.GitHub, "github_and_token": p.GitHub && p.OwnerToken,
	}, map[string]string{"service": escape(p.ServiceName), "error": escape(p.Error), "autofocus": autofocus})
}

// SignInErrorParams are the values of the page shown when a sign-in with GitHub fails.
type SignInErrorParams struct {
	ServiceName string `json:"serviceName"`
	Title       string `json:"title"`
	Message     string `json:"message"`
}

// SignInError renders the page shown when a sign-in with GitHub fails.
func SignInError(p SignInErrorParams) string {
	return fill(read("sign_in_error.html"), nil, map[string]string{
		"service": escape(p.ServiceName), "title": escape(p.Title), "message": escape(p.Message),
	})
}

// ConsentParams are the values of the page on which a user lets an MCP client in.
type ConsentParams struct {
	ServiceName string   `json:"serviceName"`
	ClientName  string   `json:"clientName"`
	RedirectURI string   `json:"redirectUri"`
	Scopes      []string `json:"scopes"`
	Sealed      string   `json:"sealed"`
	CSRF        string   `json:"csrf"`
	// SignedIn means that the browser's session is enough to approve, so no token is asked for.
	SignedIn       bool   `json:"signedIn"`
	SignedInLabel  string `json:"signedInLabel"`
	GitHubLoginURL string `json:"githubLoginUrl"`
	OwnerToken     bool   `json:"ownerToken"`
	Error          string `json:"error"`
}

// Consent renders the page on which a user lets an MCP client in.
func Consent(p ConsentParams) string {
	var scopes strings.Builder
	for _, scope := range p.Scopes {
		text := "Inspect connected standby sites &amp; affinity pins"
		switch scope {
		case "mcp:call":
			text = "<strong>Invoke external tools</strong> on your connected federated MCP servers"
		case "crawl:fetch":
			text = "Trigger polite HTTPS fetches across container &amp; standby sites"
		}
		scopes.WriteString("<li><code>" + escape(scope) + "</code> — " + text + "</li>")
	}
	redirectHost := p.RedirectURI
	if u, err := url.Parse(p.RedirectURI); err == nil && u.Host != "" {
		// Written as a URL, so that letters that only look like Latin ones show up as %-codes.
		redirectHost = strings.TrimPrefix((&url.URL{Host: strings.ToLower(u.Host)}).String(), "//")
	}
	githubAction, approveDisabled := "Sign in with GitHub", ""
	if p.SignedIn {
		githubAction = "Switch GitHub Account"
	}
	if !p.SignedIn && !p.OwnerToken {
		approveDisabled = " disabled"
	}
	askToken := p.OwnerToken && !p.SignedIn
	return fill(read("consent.html"), map[string]bool{
		"error": p.Error != "", "signed_in": p.SignedIn, "github": p.GitHubLoginURL != "", "token": askToken,
		"github_and_token": askToken && p.GitHubLoginURL != "", "no_token": !p.SignedIn && !p.OwnerToken,
	}, map[string]string{
		"service": escape(p.ServiceName), "client": escape(p.ClientName), "redirectHost": escape(redirectHost),
		"redirect": escape(p.RedirectURI), "scopes": scopes.String(), "sealed": escape(p.Sealed), "csrf": escape(p.CSRF),
		"signedInLabel": escape(cmp.Or(p.SignedInLabel, "active Admin Portal session")), "github": escape(p.GitHubLoginURL), "githubAction": githubAction,
		"approveDisabled": approveDisabled, "error": escape(p.Error),
	})
}

var filePattern = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\{\{file ([a-z_.]+)\}\}`) })

func read(name string) string {
	text, err := files.ReadFile(name)
	if err != nil {
		panic(err) // the files are part of the binary
	}
	return string(text)
}

// fill leaves out the lines between {{if name}} and {{end}} unless name is shown, and then puts the values in. The
// values must be escaped already. They go in all at once, so a value that looks like a placeholder stays what it is.
func fill(page string, show map[string]bool, values map[string]string) string {
	var out strings.Builder
	var hidden []bool // one entry for each open {{if}}
	for line := range strings.Lines(page) {
		mark := strings.TrimSpace(line)
		if name, isIf := strings.CutPrefix(mark, "{{if "); isIf {
			hidden = append(hidden, !show[strings.TrimSuffix(name, "}}")])
		} else if mark == "{{end}}" {
			hidden = hidden[:len(hidden)-1]
		} else if !slices.Contains(hidden, true) {
			out.WriteString(line)
		}
	}
	pairs := make([]string, 0, 2*len(values))
	for name, value := range values {
		pairs = append(pairs, "{{"+name+"}}", value)
	}
	return strings.NewReplacer(pairs...).Replace(strings.TrimSuffix(out.String(), "\n"))
}

// escape makes a value safe in the text of a page and in a quoted attribute.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}

// scriptJSON writes a string for use in an inline script. json.Marshal also escapes <, > and &, so the value cannot
// end the script.
func scriptJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
