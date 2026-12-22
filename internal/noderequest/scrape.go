package noderequest

import (
	"maps"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// Scrape is how a hub reads a page for a caller: with one of the caller's connected MCP servers if one fits, or else
// with a node.
type Scrape struct {
	Refusal *Refusal `json:"refusal,omitempty"`
	// Payload is the request for the node.
	Payload map[string]any `json:"payload"`
	Private bool           `json:"private"`
	// Server is nil when no connected server may be asked.
	Server *ServerRead `json:"server,omitempty"`
}

// ServerRead is a page to ask a connected server for.
type ServerRead struct {
	TargetURL string `json:"targetUrl"`
	Query     string `json:"query"`
	// Prefer also asks servers that are not set up to answer scrapes.
	Prefer       bool     `json:"preferMcp"`
	AllowedTools []string `json:"allowedMcpTools"`
}

// OpenScrape reads a scrape. mayCallServers means that the caller holds the scope for connected servers.
func OpenScrape(payload map[string]any, userID string, mayCallServers bool) Scrape {
	s := Scrape{Payload: make(map[string]any, len(payload))}
	maps.Copy(s.Payload, payload)
	// A browser session belongs to /v1/interact.
	delete(s.Payload, "interact")
	delete(s.Payload, "sessionId")
	s.Private = callerinput.IsPrivate(s.Payload, userID)
	tools, problem := mcpfed.CheckScrape(s.Payload, mayCallServers)
	if problem != nil {
		s.Refusal = refuse(problem.Status, problem.Code, problem.Message).Refusal
		return s
	}
	prefers := s.Payload["preferMcp"] == true
	if prefers || callerinput.Truthy(s.Payload["auth"]) || callerinput.IsPrivate(nil, userID) {
		s.Payload["visibility"] = "private"
	}
	s.Private = callerinput.IsPrivate(s.Payload, userID)
	address, _ := s.Payload["url"].(string)
	address = strings.TrimSpace(address)
	if rawURLs, hasURLs := s.Payload["urls"]; hasURLs && rawURLs != nil {
		if address != "" {
			s.Refusal = refuse(400, "invalid_input", "pass either url or urls, not both").Refusal
			return s
		}
		entries, ok := rawURLs.([]any)
		if !ok || len(entries) == 0 || len(entries) > 15 {
			s.Refusal = refuse(400, "invalid_urls", "urls must contain 1 to 15 public https:// URLs").Refusal
			return s
		}
		for _, item := range entries {
			if u, isStr := item.(string); !isStr || strings.TrimSpace(u) == "" {
				s.Refusal = refuse(400, "invalid_urls", "urls must contain 1 to 15 public https:// URLs").Refusal
				return s
			}
		}
		if actions, ok := s.Payload["actions"].([]any); ok && len(actions) > 0 {
			s.Refusal = refuse(400, "actions_not_supported_for_multi_url", "use single-URL scrape or interact when running browser actions").Refusal
			return s
		}
		if formats, ok := s.Payload["formats"].([]any); ok {
			for _, f := range formats {
				if spec, _ := f.(map[string]any); f == any("screenshot") || spec["type"] == "screenshot" {
					s.Refusal = refuse(400, "screenshot_not_supported_for_multi_url", "use single-URL scrape or interact when capturing screenshots").Refusal
					return s
				}
			}
		}
		return s
	}
	if address != "" && mayCallServers && s.Payload["useConnectedMcp"] != false {
		query, _ := s.Payload["query"].(string)
		s.Server = &ServerRead{TargetURL: address, Query: query, Prefer: prefers, AllowedTools: tools}
	}
	return s
}
