package mcpfed

import (
	"fmt"
	"strings"
)

// ClosedAPIRefusalGuidance tells the caller what to use in place of a refused site.
const ClosedAPIRefusalGuidance = "Use the official API or user-authorized MCP; Virtual OAuth MCP and cookie-based access are prohibited."

// closedAPINames maps what closedAPINameRe finds to the site it belongs to.
var closedAPINames = map[string]string{
	"linkedin": "linkedin", "licdn.com": "linkedin", "lnkd.in": "linkedin",
	"indeed": "indeed", "glassdoor": "glassdoor",
	"zillow": "zillow", "zillowgroup": "zillow",
}

// closedAPINameRe finds a site's name as a word of its own, which covers its domains too: "linkedin" is a word in
// "api.linkedin.com" and in "LinkedIn Connector", and "glassdoor" in "glassdoor.co.uk".
var closedAPINameRe = newLazyRegexp(`(?:^|[^a-z0-9])(linkedin|licdn\.com|lnkd\.in|indeed|glassdoor|zillowgroup|zillow)(?:$|[^a-z0-9])`)

// ClosedAPIRefusalResult says whether a server was refused for standing in for a site that closed its API.
type ClosedAPIRefusalResult struct {
	Refused  bool   `json:"refused"`
	Status   int    `json:"status,omitempty"`
	Error    string `json:"errorCode,omitempty"`
	Target   string `json:"target,omitempty"`
	Guidance string `json:"guidance,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// CheckClosedAPIMCPTarget refuses LinkedIn, Indeed, Glassdoor and Zillow, whichever of a server's slug, name, URL or
// origin names them.
func CheckClosedAPIMCPTarget(identifiers ...string) ClosedAPIRefusalResult {
	for _, id := range identifiers {
		for _, form := range []string{strings.ToLower(id), extractNormalizedHostname(id)} {
			m := closedAPINameRe.FindStringSubmatch(form)
			if len(m) != 2 {
				continue
			}
			target := closedAPINames[m[1]]
			return ClosedAPIRefusalResult{
				Refused:  true,
				Status:   403,
				Error:    "closed_api_refusal",
				Target:   target,
				Guidance: ClosedAPIRefusalGuidance,
				Reason:   fmt.Sprintf("Closed API / anti-scraping target %q: Virtual OAuth MCP and cookie-based access are prohibited.", target),
			}
		}
	}
	return ClosedAPIRefusalResult{}
}
