package otlp

import "strings"

// Audience says whose request the spans of a trace come from. The Worker limits how many traces of strangers it exports.
type Audience string

const (
	Authenticated Audience = "authenticated"
	SecurityAudit Audience = "security_audit"
	PublicUnauth  Audience = "public_unauth"
	// UnauthRejected traces are not exported at all: anyone can make as many as they like.
	UnauthRejected Audience = "unauth_rejected"
)

// protectedRoutes are the spans that only start once the caller is known.
var protectedRoutes = map[string]bool{
	"edgefetch.scrape": true, "edgefetch.batch_scrape": true, "edgefetch.ingest_tab": true, "edgefetch.extract": true,
	"edgefetch.search": true, "edgefetch.collection_search": true, "edgefetch.jobs": true, "edgefetch.catalog": true,
	"edgefetch.map": true, "edgefetch.crawl": true, "edgefetch.interact": true, "edgefetch.agent": true, "edgefetch.agents": true,
	"edgefetch.fetch": true, "edgefetch.capabilities": true, "edgefetch.extractors": true, "edgefetch.mcp_registry": true,
	"edgefetch.mcp_query": true, "edgefetch.hosts": true, "edgefetch.artifacts": true,
}

// AudienceOf tells whose spans these are. A trace without a request, such as the one of a cron job, is our own.
func AudienceOf(spans []Span) Audience {
	var request *Span
	for i := range spans {
		if spans[i].Name == "edgefetch.http" && spans[i].Kind == 2 {
			request = &spans[i]
			break
		}
	}
	if request == nil {
		return Authenticated
	}
	status := numberOf(request.Attributes["http.response.status_code"])
	path, _ := request.Attributes["url.path"].(string)
	if status >= 200 && status < 400 && (strings.HasPrefix(path, "/admin/api/") || strings.HasPrefix(path, "/admin/mcp/")) {
		return Authenticated
	}
	audited := false
	for _, s := range spans {
		if showsKnownCaller(s, status) {
			return Authenticated
		}
		audited = audited || strings.HasPrefix(s.Name, "edgefetch.admin.") || strings.HasPrefix(s.Name, "edgefetch.oauth.")
	}
	switch {
	case audited:
		return SecurityAudit
	case status == 401 || status == 403:
		return UnauthRejected
	}
	return PublicUnauth
}

func showsKnownCaller(s Span, status float64) bool {
	admin, _ := s.Attributes["admin.outcome"].(string)
	oauth, _ := s.Attributes["oauth.outcome"].(string)
	switch {
	case s.Kind == 3, s.Name == "edgefetch.dispatch", admin == "authenticated", admin == "logged_out":
		return true
	case strings.HasPrefix(s.Name, "edgefetch.fetch."), strings.HasPrefix(s.Name, "edgefetch.mcp."), strings.HasPrefix(s.Name, "edgefetch.agent."):
		return true
	case protectedRoutes[s.Name]:
		return status != 401 && status != 403
	}
	switch s.Name {
	case "edgefetch.admin.login", "edgefetch.admin.github_login", "edgefetch.admin.github_callback":
		return false
	case "edgefetch.oauth.authorize":
		return oauth == "approved"
	case "edgefetch.oauth.token", "edgefetch.oauth.refresh", "edgefetch.oauth.revoke":
		return (status >= 200 && status < 300) || oauth == "replay_detected"
	}
	return strings.HasPrefix(s.Name, "edgefetch.admin.") && status != 401 && admin != "unauthorized"
}

func numberOf(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}
