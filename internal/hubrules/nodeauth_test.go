package hubrules

import (
	"encoding/base64"
	"strings"
	"testing"
)

const (
	tokenA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	tokenC = "cccccccccccccccccccccccccccccccc"
)

func TestMatchesSecret(t *testing.T) {
	for _, c := range []struct {
		name, presented string
		secrets         []string
		want            bool
	}{
		{"the right one", tokenA, []string{tokenB, tokenA}, true},
		{"nothing presented, nothing set", "", []string{""}, false},
		{"a short secret lets nobody in", "short", []string{"short"}, false},
		{"23 characters are too few", tokenA[:23], []string{tokenA[:23]}, false},
		{"24 characters are enough", tokenA[:24], []string{tokenA[:24]}, true},
		{"a prefix of the secret", tokenA[:31], []string{tokenA}, false},
		{"the secret and more", tokenA + "a", []string{tokenA}, false},
		{"a zero byte is not the end", tokenA + "\x00", []string{tokenA}, false},
	} {
		if got := MatchesSecret(c.presented, c.secrets...); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestPresentedToken(t *testing.T) {
	for _, c := range []struct{ authorization, apiKey, want string }{
		{"Bearer tok", "", "tok"},
		{"bEaReR \t tok", "", "tok"},
		{"Bearer one two", "", ""},
		{"Bearertok", "", ""},
		{"Bearer", "", ""},
		{"", " key ", "key"},
		{"", "has space", ""},
		{"Bearer tok", "key", "tok"},
		{"Basic dXNlcjpwYXNz", "key", "key"},
		{"Basic dXNlcjpwYXNz", "", ""},
	} {
		if got := PresentedToken(c.authorization, c.apiKey); got != c.want {
			t.Errorf("%q, %q: got %q, want %q", c.authorization, c.apiKey, got, c.want)
		}
	}
}

func TestTokenHintNeverShowsASecret(t *testing.T) {
	for token, want := range map[string]string{
		"":                    "len:0",
		"efn_abcdefSECRET":    "efn_abcdef",
		"efn_abc":             "len:7",
		tokenA:                "len:32",
		"ef_abcdefghijkl_xyz": "len:19",
	} {
		if got := TokenHint(token); got != want {
			t.Errorf("%q: got %q, want %q", token, got, want)
		}
	}
}

func TestValidSiteID(t *testing.T) {
	for s, want := range map[string]bool{
		"a": true, "site-1_x": true, "0": true, strings.Repeat("a", 32): true,
		"": false, "-a": false, "_a": false, "A": false, "a b": false, "a\n": false, "é": false, strings.Repeat("a", 33): false,
	} {
		if ValidSiteID(s) != want {
			t.Errorf("%q: want %v", s, want)
		}
	}
}

func TestNodeCredentials(t *testing.T) {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(tokenA))
	socket := func(change func(*NodeRequest)) NodeRequest {
		r := NodeRequest{Method: "GET", Path: "/agent/ws", Upgrade: "websocket"}
		change(&r)
		return r
	}
	for _, c := range []struct {
		name        string
		request     NodeRequest
		token, site string
	}{
		{"bearer before the node header", NodeRequest{Authorization: "Bearer " + tokenA, AgentToken: tokenB, AgentSite: " S1 "}, tokenA, "s1"},
		{"node header", NodeRequest{AgentToken: tokenB}, tokenB, ""},
		{"another scheme is skipped", NodeRequest{Authorization: "Basic x", AgentToken: tokenB}, tokenB, ""},
		{"protocol v1", socket(func(r *NodeRequest) { r.Protocols = "edgefetch-agent, edgefetch-v1." + encoded; r.SiteParam = "S1" }), tokenA, "s1"},
		{"protocol auth", socket(func(r *NodeRequest) { r.Protocols = "edgefetch-auth." + encoded }), tokenA, ""},
		{"protocol bearer", socket(func(r *NodeRequest) { r.Protocols = "bearer." + tokenA }), tokenA, ""},
		{"the header names the site, not the URL", socket(func(r *NodeRequest) { r.AgentSite = "s1"; r.SiteParam = "s2" }), "", "s1"},
		{"not base64", socket(func(r *NodeRequest) { r.Protocols = "edgefetch-v1.!!!" }), "", ""},
		{"not UTF-8", socket(func(r *NodeRequest) { r.Protocols = "edgefetch-v1.__4" }), "", ""},
		{"empty values", socket(func(r *NodeRequest) { r.Protocols = "edgefetch-v1., edgefetch-auth., bearer.   " }), "", ""},
		{"unknown protocol", socket(func(r *NodeRequest) { r.Protocols = "custom.abc" }), "", ""},
		{"no protocol token on POST", NodeRequest{Method: "POST", Path: "/agent/ws", Upgrade: "websocket", Protocols: "bearer." + tokenA, SiteParam: "s1"}, "", ""},
		{"no protocol token without an upgrade", NodeRequest{Method: "GET", Path: "/agent/ws", Protocols: "bearer." + tokenA, SiteParam: "s1"}, "", ""},
		{"no protocol token on another path", NodeRequest{Method: "GET", Path: "/agent/reply", Upgrade: "websocket", Protocols: "bearer." + tokenA, SiteParam: "s1"}, "", ""},
	} {
		if token, site := c.request.Credentials(); token != c.token || site != c.site {
			t.Errorf("%s: got %q, %q", c.name, token, site)
		}
	}
}

func TestAuthorizeNode(t *testing.T) {
	secrets := NodeSecrets{Sites: map[string]string{"mapped": tokenC, "broken": ""}, Shared: tokenA}
	none := &IssuedNodeToken{}
	for _, c := range []struct {
		name        string
		token, site string
		secrets     NodeSecrets
		issued      *IssuedNodeToken
		want        NodeDecision
	}{
		{"no token", "", "s1", secrets, none, NodeDecision{Reason: "no_token"}},
		{"own token, own site", tokenC, "mapped", secrets, nil, NodeDecision{OK: true, Site: "mapped"}},
		{"own token, no site", tokenC, "", secrets, nil, NodeDecision{OK: true, Site: "mapped"}},
		{"own token, another site", tokenC, "other", secrets, none, NodeDecision{Reason: "site_mismatch"}},
		{"the store is asked before the shared token counts", tokenA, "free", secrets, nil, NodeDecision{NeedsLookup: true}},
		{"shared token, free site", tokenA, "free", secrets, none, NodeDecision{OK: true, Site: "free"}},
		{"shared token, site with its own token", tokenA, "mapped", secrets, none, NodeDecision{Reason: "shared_token_site_reserved"}},
		{"shared token, site whose entry is unusable", tokenA, "broken", secrets, none, NodeDecision{Reason: "shared_token_site_reserved"}},
		{"shared token, site with a dashboard token", tokenA, "home", secrets, &IssuedNodeToken{SiteHasToken: true}, NodeDecision{Reason: "shared_token_site_reserved"}},
		{"shared token, no site", tokenA, "", secrets, none, NodeDecision{Reason: "shared_token_site_reserved"}},
		{"shared token, bad site", tokenA, "bad!", secrets, none, NodeDecision{Reason: "shared_token_site_reserved"}},
		{"short shared token", "short", "s1", NodeSecrets{Shared: "short"}, none, NodeDecision{Reason: "unknown_token"}},
		{"dashboard token, own site", tokenB, "home", secrets, &IssuedNodeToken{MatchedSite: "home", SiteHasToken: true}, NodeDecision{OK: true, Site: "home"}},
		{"dashboard token, another site", tokenB, "free", secrets, &IssuedNodeToken{MatchedSite: "home"}, NodeDecision{Reason: "site_mismatch"}},
		{"dashboard token stored for a bad site", tokenB, "", secrets, &IssuedNodeToken{MatchedSite: "BAD!"}, NodeDecision{Reason: "site_mismatch"}},
		{"unknown token", tokenB, "free", secrets, none, NodeDecision{Reason: "unknown_token"}},
		{"unreadable secrets let nobody in", tokenA, "free", NodeSecrets{Shared: tokenA, Malformed: true}, &IssuedNodeToken{MatchedSite: "free"}, NodeDecision{Reason: "secrets_malformed"}},
	} {
		if got := AuthorizeNode(c.token, c.site, c.secrets, c.issued); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestParseNodeTokens(t *testing.T) {
	for _, raw := range []string{"{bad", "[]", "null", `"str"`, "1"} {
		if _, _, err := ParseNodeTokens(raw); err == nil {
			t.Errorf("%s: want an error", raw)
		}
	}
	sites, problems, err := ParseNodeTokens(`{"BAD SITE!":"` + tokenA + `"," Home ":"` + tokenB + `","home":"` + tokenC + `","num":123,"short":"abc"}`)
	if err != nil || len(problems) != 4 {
		t.Fatalf("got %v, %v", problems, err)
	}
	if len(sites) != 3 || sites["home"] != tokenB || sites["num"] != "" || sites["short"] != "" {
		t.Errorf("got %v", sites)
	}
	if text := strings.Join(problems, " "); strings.Contains(text, tokenA) || strings.Contains(text, "abc") {
		t.Errorf("a problem shows a token: %s", text)
	}
}

func TestNodeRouteHelpers(t *testing.T) {
	if !ValidJobHeader("job_123-ABC") || ValidJobHeader("") || ValidJobHeader("bad space") || ValidJobHeader(strings.Repeat("a", 65)) {
		t.Fatal("ValidJobHeader failed")
	}
	for _, on := range []string{"1", "true", "TRUE", " yes ", "On"} {
		if !AuthLogEnabled(on) {
			t.Errorf("AuthLogEnabled(%q) = false, want true", on)
		}
	}
	for _, off := range []string{"", "0", "false", "no", "off", "2"} {
		if AuthLogEnabled(off) {
			t.Errorf("AuthLogEnabled(%q) = true, want false", off)
		}
	}
	if got := VerifiedNodeIP("1.2.3.4", "5.6.7.8, 9.10.11.12"); got != "1.2.3.4" {
		t.Errorf("VerifiedNodeIP cf = %q", got)
	}
	if got := VerifiedNodeIP("", "5.6.7.8, , 9.10.11.12 "); got != "9.10.11.12" {
		t.Errorf("VerifiedNodeIP xff = %q", got)
	}
	if got := VerifiedNodeIP("", " , "); got != "" {
		t.Errorf("VerifiedNodeIP blank = %q", got)
	}
	if got := SelectNodeShard(" shard-b ", []string{"shard-a", "shard-b"}); got != "shard-b" {
		t.Errorf("SelectNodeShard match = %q", got)
	}
	if got := SelectNodeShard("unknown", []string{"shard-a", "shard-b"}); got != "shard-a" {
		t.Errorf("SelectNodeShard fallback = %q", got)
	}
}
