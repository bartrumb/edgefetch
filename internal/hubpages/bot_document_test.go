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
		`"robotsToken":"EdgeFetch"`,
		`"operatorContact":"https://github.com/bartrumb/edgefetch"`,
		`"documentation":"https://edgefetch.dev/site-owners/"`,
		`"sourceRepository":"https://github.com/bartrumb/edgefetch"`,
		`"robotsTxt":"enforced"`,
		`"robotsTxtUnreachable":"proceed-when-no-rules-returned"`,
		`"http402":"reported-never-auto-paid"`,
		`"antiBotChallenges":"halt-immediately-never-bypass"`,
		`"contentSignals":"honored (ai-input)"`,
		`"keyScope":"per-hub-deployment"`,
		`"directorySelfSigned":false`,
		`"activeKeyIds":[]`,
	} {
		if !strings.Contains(string(plain), want) {
			t.Errorf("missing %s in %s", want, plain)
		}
	}
	if strings.Contains(string(plain), `"directoryUrl"`) {
		t.Errorf("expected directoryUrl omitted when no keys are active, got %s", plain)
	}
	set, _ := json.Marshal(BotDocument(BotParams{UserAgent: "Own/1", Contact: "https://c.example.com", Origin: "https://hub.example.com", KeyIDs: []string{"k1"}, SelfSigned: true, ExemptsHosts: true}))
	for _, want := range []string{`"userAgent":"Own/1"`, `"robotsToken":"Own"`, `"operatorContact":"https://c.example.com"`, `"directoryUrl":"https://hub.example.com/.well-known/http-message-signatures-directory"`, `"activeKeyIds":["k1"]`, `"directorySelfSigned":true`, `"robotsTxt":"enforced-except-hosts-exempted-by-operator"`} {
		if !strings.Contains(string(set), want) {
			t.Errorf("missing %s in %s", want, set)
		}
	}
}

func TestBotPageHTML(t *testing.T) {
	html := BotPageHTML(BotParams{
		Version:      "2.9.22",
		UserAgent:    `EdgeFetch <script>alert(1)</script>`,
		Contact:      `https://example.com/bot?a=1&b="2"`,
		Origin:       "https://hub.example.com/",
		KeyIDs:       []string{"kid_<1>"},
		SelfSigned:   true,
		ExemptsHosts: true,
	})
	if strings.Contains(html, "<script>") {
		t.Fatalf("expected HTML escaping, got raw script tag: %s", html)
	}
	for _, want := range []string{
		"<!doctype html>",
		"EdgeFetch Bot Documentation",
		"EdgeFetch &lt;script&gt;alert(1)&lt;/script&gt;",
		"except on hosts explicitly exempted by this hub operator",
		"retrying non-challenge 429s at most twice when the wait is 30 seconds or less",
		"directory self-signed",
		"<code>kid_&lt;1&gt;</code>",
		"https://hub.example.com/.well-known/http-message-signatures-directory",
		"https://hub.example.com/.well-known/edgefetch-bot.json",
		`href="https://example.com/bot?a=1&amp;b=&quot;2&quot;"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in HTML output", want)
		}
	}
	plain := BotPageHTML(BotParams{Origin: "https://hub.example.com"})
	if !strings.Contains(plain, "none configured") || strings.Contains(plain, "exempted") {
		t.Errorf("unexpected default BotPageHTML output: %s", plain)
	}
}

func TestBotPageHTMLRejectsUnsafeOriginSchemes(t *testing.T) {
	for _, badOrigin := range []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,<h1>x</h1>",
		"//evil.example.com",
		"ftp://evil.example.com",
	} {
		html := BotPageHTML(BotParams{Origin: badOrigin, KeyIDs: []string{"k1"}})
		if !strings.Contains(html, `href="/.well-known/http-message-signatures-directory"`) {
			t.Errorf("origin %q: expected relative directory href, got %s", badOrigin, html)
		}
		if !strings.Contains(html, `href="/.well-known/edgefetch-bot.json"`) {
			t.Errorf("origin %q: expected relative policy JSON href, got %s", badOrigin, html)
		}
		if strings.Contains(strings.ToLower(html), "javascript:") || strings.Contains(strings.ToLower(html), "data:text") || strings.Contains(html, "evil.example.com") {
			t.Errorf("origin %q: unsafe origin leaked into BotPageHTML", badOrigin)
		}
		doc, _ := json.Marshal(BotDocument(BotParams{Origin: badOrigin, KeyIDs: []string{"k1"}, SelfSigned: true}))
		if strings.Contains(string(doc), `"directoryUrl"`) {
			t.Errorf("origin %q: expected directoryUrl omitted in BotDocument, got %s", badOrigin, doc)
		}
	}

	for _, good := range []struct {
		in, want string
	}{
		{"http://127.0.0.1:8787/", "http://127.0.0.1:8787"},
		{"HTTPS://hub.example.com/", "HTTPS://hub.example.com"},
	} {
		html := BotPageHTML(BotParams{Origin: good.in})
		if !strings.Contains(html, `href="`+good.want+`/.well-known/edgefetch-bot.json"`) {
			t.Errorf("origin %q: expected preserved safe origin %q", good.in, good.want)
		}
	}
}
