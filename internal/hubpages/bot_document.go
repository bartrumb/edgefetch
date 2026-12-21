package hubpages

import (
	"cmp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const sourceURL = "https://github.com/bartrumb/edgefetch"

// BotParams are the facts about one hub that its bot document states.
type BotParams struct {
	Version      string   `json:"version"`
	UserAgent    string   `json:"userAgent"`
	Contact      string   `json:"contact"`
	Origin       string   `json:"origin"`
	KeyIDs       []string `json:"keyIds"`
	SelfSigned   bool     `json:"selfSigned"`   // the hub signs its key directory
	ExemptsHosts bool     `json:"exemptsHosts"` // the owner lets some sites' robots.txt be ignored
}

// BotDocument tells site owners who this crawler is and which rules it keeps. It is served at
// /.well-known/edgefetch-bot.json.
func BotDocument(p BotParams) map[string]any {
	robots := "strict-rfc9309"
	if p.ExemptsHosts {
		robots = "rfc9309-except-hosts-exempted-by-operator"
	}
	keyIDs := p.KeyIDs
	if keyIDs == nil {
		keyIDs = []string{}
	}
	return map[string]any{
		"bot":             "EdgeFetch",
		"version":         p.Version,
		"category":        "user-triggered-agent-retrieval",
		"userAgent":       cmp.Or(strings.TrimSpace(p.UserAgent), extract.DefaultPolicyUserAgent),
		"operatorContact": cmp.Or(strings.TrimSpace(p.Contact), sourceURL),
		"policies": map[string]any{
			"robotsTxt":         robots,
			"contentSignals":    "honored (ai-input)",
			"crawlDelay":        "honored",
			"retryAfter":        "honored",
			"antiBotChallenges": "halt-immediately-never-bypass",
			"aiModelTraining":   false,
		},
		"webBotAuth": map[string]any{
			"rfc9421Supported":    true,
			"directorySelfSigned": p.SelfSigned,
			"directoryUrl":        p.Origin + "/.well-known/http-message-signatures-directory",
			"activeKeyIds":        keyIDs,
		},
	}
}
