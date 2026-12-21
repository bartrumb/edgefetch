// Package noderequest decides what of a caller's request a hub hands to one of its nodes, and what it does itself. The
// hub keeps the caller's keys, collections and language model to itself.
package noderequest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

// Caller is who asks, for which route.
type Caller struct {
	Path   string `json:"path"`
	UserID string `json:"userId"`
	// SelfHost is the hub's own host name, which no request may read. A node would not know it.
	SelfHost string `json:"selfHost"`
}

// Refusal is the answer to a request that no node gets.
type Refusal struct {
	Status int            `json:"status"`
	Body   map[string]any `json:"body"`
}

// Plan is a request split between the hub and a node.
type Plan struct {
	Refusal *Refusal       `json:"refusal"`
	ForNode map[string]any `json:"forNode"`
	Private bool           `json:"private"`
	// Site is the node the request must go to, or "".
	Site string `json:"site"`
	// KeepsSession is set when the request goes on in a browser session of that node.
	KeepsSession bool `json:"keepsSession"`
	NeedsBrowser bool `json:"needsBrowser"`
	// TakesCached is set when the caller takes an answer that was kept for a while.
	TakesCached bool `json:"takesCached"`

	// What the hub adds to a node's answer.
	CollectionID string               `json:"collectionId,omitempty"`
	Changes      *pagechange.Tracking `json:"changes,omitempty"`
	Summary      bool                 `json:"summary"`
	JSON         *JSONFormat          `json:"json,omitempty"`
}

// JSONFormat asks a language model for fields of the page.
type JSONFormat struct {
	Prompt string         `json:"prompt,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

// notForNodes are the options that the hub has dealt with. The hub picks the node and has tried the caller's connected
// servers, and with `target` "agent" a node would look for nodes of its own.
var notForNodes = []string{"site", "target", "auth", "preferMcp", "useConnectedMcp", "allowedMcpTools", "apiKeys"}

// keyHeaders carry keys for the hub, not for the site.
var keyHeaders = []string{"x-edgefetch-api-keys", "x-data-gov-api-key"}

// Read splits a request. A request it refuses has only the refusal.
func Read(payload map[string]any, caller Caller) Plan {
	p := Plan{ForNode: map[string]any{}, Private: callerinput.IsPrivate(payload, caller.UserID)}
	if namesHost(payload, caller.SelfHost) {
		return refuse(400, "invalid_url", "disallowed hostname: "+caller.SelfHost)
	}
	if callerinput.HasCookies(payload) {
		return Plan{Refusal: &Refusal{400, callerinput.CookiesRefused(true)}}
	}
	for name, v := range payload {
		if !slices.Contains(notForNodes, name) {
			p.ForNode[name] = v
		}
	}
	if headers, ok := p.ForNode["headers"].(map[string]any); ok {
		rest := map[string]any{}
		for name, v := range headers {
			if !slices.Contains(keyHeaders, strings.ToLower(strings.TrimSpace(name))) {
				rest[name] = v
			}
		}
		p.ForNode["headers"] = rest
	}
	if caller.Path == "/v1/scrape" || caller.Path == "/v1/extract" {
		if refusal := p.takeHubParts(payload, caller); refusal != nil {
			return refuse(refusal.Status, refusal.Code, refusal.Message)
		}
	}

	p.Site = strings.ToLower(callerinput.Text(payload["site"]))
	p.NeedsBrowser = needsBrowser(payload)
	p.TakesCached = takesCached(payload)
	if caller.Path == "/v1/interact" {
		p.NeedsBrowser = true
		if callerinput.Truthy(payload["sessionId"]) {
			m := reSession().FindStringSubmatch(callerinput.Text(payload["sessionId"]))
			if m == nil {
				return refuse(400, "invalid_session_id", "malformed interact sessionId")
			}
			p.Site, p.ForNode["sessionId"], p.KeepsSession = strings.ToLower(m[1]), m[2], true
		}
	}
	return p
}

func refuse(status int, code, message string) Plan {
	return Plan{Refusal: &Refusal{status, map[string]any{"ok": false, "error": code, "message": message}}}
}

// takeHubParts takes the collection, the comparison and the language model out of a request to read pages.
func (p *Plan) takeHubParts(payload map[string]any, caller Caller) *callerinput.Refusal {
	delete(p.ForNode, "collectionId")
	delete(p.ForNode, "llm")
	if name := callerinput.Text(payload["collectionId"]); name != "" {
		c, refusal := tenant.ResolveCollection(name, caller.UserID, p.Private)
		if refusal != nil {
			return refusal
		}
		p.CollectionID = c.Key
	}
	formats, _ := payload["formats"].([]any)
	if tracking, rest := pagechange.Asked(formats); tracking != nil {
		p.Changes, p.ForNode["formats"] = tracking, rest
	}
	p.Summary = slices.Contains(formats, any("summary"))
	for _, f := range formats {
		if spec, _ := f.(map[string]any); spec["type"] == "json" {
			prompt := callerinput.Text(spec["prompt"])
			if schema, _ := spec["schema"].(map[string]any); prompt != "" || schema != nil {
				p.JSON = &JSONFormat{Prompt: prompt, Schema: schema}
			}
			break
		}
	}
	return nil
}

// reSession matches `<node>.<ID>`. The node signs its ID for the caller and their client, so only they can use it.
var reSession = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9_-]{0,31})\.(efi_[0-9a-z.]+)$`)
})

func namesHost(payload map[string]any, host string) bool {
	host = strings.TrimRight(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	urls, _ := payload["urls"].([]any)
	return slices.ContainsFunc(append([]any{payload["url"]}, urls...), func(raw any) bool {
		text, _ := raw.(string)
		u, ok := weburl.Parse(text, "")
		return ok && strings.TrimRight(strings.ToLower(u.Hostname()), ".") == host
	})
}

func needsBrowser(payload map[string]any) bool {
	mode := strings.ToLower(callerinput.Text(payload["renderMode"]))
	actions, _ := payload["actions"].([]any)
	if mode == "always" || mode == "browser" || payload["mobile"] == true || len(actions) > 0 {
		return true
	}
	formats, _ := payload["formats"].([]any)
	return slices.ContainsFunc(formats, func(f any) bool {
		spec, _ := f.(map[string]any)
		return f == any("screenshot") || spec["type"] == "screenshot"
	})
}

func takesCached(payload map[string]any) bool {
	age := payload["maxAgeMs"]
	if age == nil {
		age = payload["maxAge"]
	}
	ms, ok := callerinput.Number(age)
	return ok && ms > 0 && payload["noCache"] != true
}

// SearchMode is the web search a hub can run for its nodes: "serper" when it has that provider, "any" with another one,
// and "" without any. configured are the names of the settings that are filled in.
func SearchMode(configured []string) string {
	if slices.Contains(configured, "SERPER_API_KEY") {
		return "serper"
	}
	for _, name := range []string{"BRAVE_API_KEY", "TAVILY_API_KEY", "SEARXNG_URL", "SEARCH"} {
		if slices.Contains(configured, name) {
			return "any"
		}
	}
	return ""
}

// NoNode is the answer when no node could take the request.
func (p Plan) NoNode() Refusal {
	body := func(code, message string) Refusal {
		return Refusal{503, map[string]any{"ok": false, "error": code, "message": message}}
	}
	switch {
	case p.KeepsSession:
		return body("session_node_unavailable", "The node that holds this browser session is busy or not connected.")
	case p.Site != "":
		return body("no_agents", fmt.Sprintf("The node %q is busy or not connected.", p.Site))
	case p.NeedsBrowser:
		return body("no_agents", "No connected node has a browser right now.")
	}
	return body("no_agents", "No connected node has room for this request right now.")
}
