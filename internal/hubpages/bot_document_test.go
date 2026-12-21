package hubpages

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBotDocument(t *testing.T) {
	plain, _ := json.Marshal(BotDocument(BotParams{Version: "2.9.4", UserAgent: " ", Origin: "https://hub.example.com"}))
	for _, want := range []string{
		`"userAgent":"EdgeFetch (bot@edgefetch.dev)"`,
		`"operatorContact":"https://github.com/bartrumb/edgefetch"`,
		`"robotsTxt":"strict-rfc9309"`,
		`"antiBotChallenges":"halt-immediately-never-bypass"`,
		`"contentSignals":"honored (ai-input)"`,
		`"directorySelfSigned":false`,
		`"directoryUrl":"https://hub.example.com/.well-known/http-message-signatures-directory"`,
		`"activeKeyIds":[]`,
	} {
		if !strings.Contains(string(plain), want) {
			t.Errorf("missing %s in %s", want, plain)
		}
	}
	set, _ := json.Marshal(BotDocument(BotParams{UserAgent: "Own/1", Contact: "https://c.example.com", KeyIDs: []string{"k1"}, SelfSigned: true, ExemptsHosts: true}))
	for _, want := range []string{`"userAgent":"Own/1"`, `"operatorContact":"https://c.example.com"`, `"activeKeyIds":["k1"]`, `"directorySelfSigned":true`, `"robotsTxt":"rfc9309-except-hosts-exempted-by-operator"`} {
		if !strings.Contains(string(set), want) {
			t.Errorf("missing %s in %s", want, set)
		}
	}
}
