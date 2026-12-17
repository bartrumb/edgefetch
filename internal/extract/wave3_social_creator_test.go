package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func wave3SocialResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3SocialCreatorManifestsAndRouting(t *testing.T) {
	catTIDs := []string{
		"youtube-data-api",
		"threads-api",
		"tumblr",
		"farcaster-hub",
		"nostr-relays",
		"product-hunt",
		"substack-notes-beehiiv",
		"patreon-public",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	for _, id := range catTIDs {
		raw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", id, err)
		}
		if m.ID != id {
			t.Fatalf("%s.yaml has mismatched id=%q", id, m.ID)
		}
		if m.Category != "commerce-social" {
			t.Fatalf("%s.yaml must use category commerce-social, got %q", id, m.Category)
		}
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml uses retired detect-only", id)
		}
		for _, d := range m.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if strings.Contains(ld, "*") {
				t.Fatalf("%s.yaml unexpectedly claims wildcard domain %q", id, ld)
			}
			if prev, exists := claimedDomains[ld]; exists {
				t.Fatalf("duplicate domain %q across %s and %s", ld, prev, id)
			}
			claimedDomains[ld] = id
		}
		for _, hr := range m.HTMLRoutes {
			for _, b := range hr.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		byID[id] = m
	}

	// Disjointness from ALL existing manifests across adapters/ and manifests/
	catTSet := make(map[string]bool, len(catTIDs))
	for _, id := range catTIDs {
		catTSet[id] = true
	}
	for _, mf := range readAllManifestYAMLsForTest(t) {
		om, err := ParseDeclarativeYAMLManifest(mf.Raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", mf.Label, err)
		}
		if catTSet[om.ID] {
			continue
		}
		for _, d := range om.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat T %s overlaps %s domain %q", catOwner, om.ID, ld)
			}
			if strings.HasPrefix(ld, "*.") {
				suf := ld[1:]
				for cd, catOwner := range claimedDomains {
					if strings.HasSuffix(cd, suf) && len(cd) > len(suf) {
						t.Fatalf("Cat T %s domain %q overlaps wildcard %q in %s", catOwner, cd, ld, om.ID)
					}
				}
			}
		}
	}

	// #393 youtube-data-api: www.googleapis.com ONLY (via universalEngine since googleapis.com is in PSL), /youtube/v3/{videos,channels,playlists,search}, NEVER youtube.com
	yt := byID["youtube-data-api"]
	if yt.AuthMode != "key" || !yt.UniversalEngine {
		t.Fatalf("youtube-data-api must be auth_mode=key and universalEngine=true, got auth=%q univ=%v", yt.AuthMode, yt.UniversalEngine)
	}
	for _, goodYT := range []string{
		"https://www.googleapis.com/youtube/v3/videos?part=snippet&id=dQw4w9WgXcQ",
		"https://www.googleapis.com/youtube/v3/channels?part=snippet&id=UC123",
		"https://www.googleapis.com/youtube/v3/playlists?part=snippet&id=PL123",
		"https://www.googleapis.com/youtube/v3/search?part=snippet&q=go",
	} {
		tm, ok := wave3SocialResolveManifest(t, yt, goodYT)
		// DSL v2 batch 31: youtube-data-api inherits the manifest's pure-data dslV2 spec instead of legacy/youtube_data_api_json.
		if !ok || tm == nil || tm.route.DSLV2 == nil || tm.AuthMode != "key" {
			t.Fatalf("youtube-data-api failed to match %s: ok=%v tm=%+v", goodYT, ok, tm)
		}
		tmVal, okVal := ResolveTwinOnManifest(yt, goodYT)
		if !okVal || tmVal == nil || tmVal.ID != "youtube-data-api" {
			t.Fatalf("ResolveTwinOnManifest failed for %s: ok=%v", goodYT, okVal)
		}
	}
	for _, badYT := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.googleapis.com/youtube/v3/comments?id=123",
		"https://www.googleapis.com/drive/v3/files",
		"https://console.cloud.google.com/",
	} {
		if tm, ok := wave3SocialResolveManifest(t, yt, badYT); ok || tm != nil {
			t.Fatalf("youtube-data-api must NOT match %s: %+v", badYT, tm)
		}
	}

	// #394 threads-api: graph.threads.net /v1.0/ (key) + threads.net/threads.com HTML
	th := byID["threads-api"]
	if tm, ok := wave3SocialResolveManifest(t, th, "https://graph.threads.net/v1.0/me?fields=id,username"); !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" || tm.AuthMode != "key" { // gitleaks:allow (auth-mode comparison, not a credential)
		t.Fatalf("threads-api graph route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SocialResolveManifest(t, th, "https://www.threads.net/@threads"); ok || tm != nil {
		t.Fatalf("threads.net HTML must not match twin routes")
	}

	// #395 tumblr: api.tumblr.com + www.tumblr.com ONLY (NO *.tumblr.com), /dashboard excluded
	// DSL v2 batch 31: tumblr's api.tumblr.com twin route inherits the manifest's pure-data dslV2 spec instead of legacy/tumblr_api_json.
	tb := byID["tumblr"]
	if tm, ok := wave3SocialResolveManifest(t, tb, "https://api.tumblr.com/v2/blog/staff.tumblr.com/posts"); !ok || tm.route.DSLV2 == nil || tm.AuthMode != "key" {
		t.Fatalf("tumblr API route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SocialResolveManifest(t, tb, "https://staff.tumblr.com/"); ok || tm != nil {
		t.Fatalf("tumblr must NOT match PoW *.tumblr.com subdomain")
	}

	// #396 farcaster-hub: Neynar key + fnames pub + universal /v1/{castsByFid,castById,userDataByFid}
	fc := byID["farcaster-hub"]
	if !fc.UniversalEngine {
		t.Fatalf("farcaster-hub must set universalEngine: true")
	}
	if tm, ok := wave3SocialResolveManifest(t, fc, "https://hub-api.neynar.com/v1/castsByFid?fid=3"); !ok || tm.route.DSLV2 == nil || tm.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("farcaster-hub Neynar route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SocialResolveManifest(t, fc, "https://fnames.farcaster.xyz/transfers?fid=3"); !ok || tm.AuthMode != "pub" || tm.route.DSLV2 == nil {
		t.Fatalf("farcaster-hub fnames route failed: ok=%v tm=%+v", ok, tm)
	}
	for _, univURL := range []string{
		"https://hub.example-hubble.org/v1/castsByFid?fid=3",
		"https://hub.example-hubble.org/v1/castById?fid=3&hash=0x123",
		"https://hub.example-hubble.org/v1/userDataByFid?fid=3",
	} {
		if tm, ok := wave3SocialResolveManifest(t, fc, univURL); !ok || tm.AuthMode != "pub" || tm.route.DSLV2 == nil {
			t.Fatalf("farcaster-hub universal route failed for %s: ok=%v tm=%+v", univURL, ok, tm)
		}
	}
	for _, badFC := range []string{
		"https://api.farcaster.xyz/v1/castsByFid?fid=3",
		"https://client.farcaster.xyz/v1/castsByFid?fid=3",
		"https://snapchain.farcaster.xyz/v1/castsByFid?fid=3",
	} {
		if tm, ok := wave3SocialResolveManifest(t, fc, badFC); ok || tm != nil {
			t.Fatalf("farcaster-hub must exclude %s", badFC)
		}
	}

	// #397 nostr-relays: relay roots (including with and without trailing slash) -> pure-data dslV2
	nr := byID["nostr-relays"]
	for _, relayURL := range []string{"https://nos.lol/", "https://nos.lol", "https://purplepag.es/", "https://relay.primal.net/", "https://relay.damus.io/"} {
		tm, ok := wave3SocialResolveManifest(t, nr, relayURL)
		if !ok || tm == nil || tm.Accept != "application/nostr+json" || (tm.route.DSLV2 == nil && nr.DSLV2 == nil) || tm.ExtractMode() != "" {
			t.Fatalf("nostr-relays root route failed for %s: ok=%v tm=%+v", relayURL, ok, tm)
		}
	}
	if tm, ok := wave3SocialResolveManifest(t, nr, "https://nos.lol/about"); ok || tm != nil {
		t.Fatalf("nostr-relays twin route must only match root /, not /about")
	}

	// #398 product-hunt: POST /v2/api/graphql
	ph := byID["product-hunt"]
	if tm, ok := wave3SocialResolveManifest(t, ph, "https://api.producthunt.com/v2/api/graphql"); !ok || tm.Method != "POST" || tm.route.DSLV2 == nil || tm.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("product-hunt GraphQL route failed: ok=%v tm=%+v", ok, tm)
	}

	// #399 substack-notes-beehiiv: api.beehiiv.com (key) + substack.com htmlRoutes (no /notes/post/*, no *.beehiiv.com)
	// DSL v2 batch 31: substack-notes-beehiiv's api.beehiiv.com twin route inherits the manifest's pure-data dslV2 spec instead of legacy/beehiiv_api_json.
	sb := byID["substack-notes-beehiiv"]
	if tm, ok := wave3SocialResolveManifest(t, sb, "https://api.beehiiv.com/v2/publications/pub_123/posts"); !ok || tm.route.DSLV2 == nil || tm.AuthMode != "key" {
		t.Fatalf("substack-notes-beehiiv Beehiiv route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SocialResolveManifest(t, sb, "https://rss.beehiiv.com/feeds/abc.xml"); ok || tm != nil {
		t.Fatalf("substack-notes-beehiiv must NOT match rss.beehiiv.com")
	}
	if len(sb.HTMLRoutes) != 1 {
		t.Fatalf("substack-notes-beehiiv must have 1 htmlRoute")
	}
	// Verify /notes/post/123 is excluded while /@hamish and /@hamish/note/c-123 match
	registerWave3SocialCreatorHTMLModes()
	ssHTML := `<!doctype html><html><head><title>Hamish | Substack</title><script id="preloads-json" type="application/json">{"publicProfile":{"name":"Hamish","handle":"hamish","bio":"Writing on Substack"},"notes":[{"comment":{"id":"1","name":"Hamish","handle":"hamish","date":"2026-11-22T10:00:00Z","body":"Hello notes"}}]}</script></head><body><h1>Hamish</h1></body></html>`
	if _, ok := ExtractHTMLOnManifest(sb, ssHTML, "https://substack.com/@hamish", "", nil); !ok {
		t.Fatalf("substack-notes-beehiiv failed to match /@hamish")
	}
	if _, ok := ExtractHTMLOnManifest(sb, ssHTML, "https://substack.com/@hamish/note/c-696062135", "", nil); !ok {
		t.Fatalf("substack-notes-beehiiv failed to match /@hamish/note/c-696062135")
	}
	if _, ok := ExtractHTMLOnManifest(sb, ssHTML, "https://substack.com/notes/post/12345", "", nil); ok {
		t.Fatalf("substack-notes-beehiiv must NOT match robots-disallowed /notes/post/12345")
	}

	// #400 patreon-public: auth_mode=html, NO routes, /api/ and /rss/ excluded
	pt := byID["patreon-public"]
	if pt.AuthMode != "html" || len(pt.Routes) != 0 || !pt.StrictRobots {
		t.Fatalf("patreon-public must be auth_mode=html with 0 twin routes and strict_robots=true: %+v", pt)
	}
	ptHTML := `<!doctype html><html><head><title>Kurzgesagt | Patreon</title><script id="structured-data" type="application/ld+json">{"@type":"ProfilePage","mainEntity":{"@type":"Organization","name":"Kurzgesagt","description":"Science videos"}}</script></head><body><h1>Kurzgesagt</h1></body></html>`
	if _, ok := ExtractHTMLOnManifest(pt, ptHTML, "https://www.patreon.com/cw/Kurzgesagt", "", nil); !ok {
		t.Fatalf("patreon-public failed to match /cw/Kurzgesagt")
	}
	for _, disallowed := range []string{
		"https://www.patreon.com/api/posts?filter[campaign_id]=1",
		"https://www.patreon.com/rss/Kurzgesagt",
		"https://www.patreon.com/login",
	} {
		if _, ok := ExtractHTMLOnManifest(pt, ptHTML, disallowed, "", nil); ok {
			t.Fatalf("patreon-public must NOT match disallowed path %s", disallowed)
		}
	}
}

func TestWave3SocialCreatorJSONAndHTMLModes(t *testing.T) {
	registerWave3SocialCreatorHTMLModes()
	RegisterWave3SocialCreatorHTMLModes()

	expectedHTMLModes := []string{
		"threads_html",
		"farcaster_html",
		"product_hunt_html",
		"patreon_public_html",
	}
	for _, hm := range expectedHTMLModes {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
		if !IsWave3SocialCreatorHTMLMode(hm) {
			t.Fatalf("IsWave3SocialCreatorHTMLMode(%q) = false", hm)
		}
	}

	loadSocManifest := func(slug string) *DeclarativeAdapterManifest {
		t.Helper()
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", slug, err)
		}
		return m
	}

	expectedJSONModes := []string{
		"youtube_data_api_json",
		"threads_api_json",
		"tumblr_api_json",
		"farcaster_hub_json",
		"nostr_relay_json",
		"product_hunt_json",
		"beehiiv_api_json",
	}
	for _, jm := range expectedJSONModes {
		if !IsWave3SocialCreatorJSONMode(jm) {
			t.Fatalf("IsWave3SocialCreatorJSONMode(%q) = false", jm)
		}
	}

	// #393 YouTube channel + search JSON
	ytSearch := []byte(`{"kind":"youtube#searchListResponse","nextPageToken":"CAUQAA","pageInfo":{"totalResults":100},"items":[{"kind":"youtube#searchResult","id":{"kind":"youtube#video","videoId":"abc123"},"snippet":{"title":"Go WASI Tutorial","channelTitle":"Systems Lab","publishedAt":"2026-10-01T12:00:00Z","description":"Building fast WASI modules."}}]}`)
	ytRaw, okYT := FormatWave3SocialCreatorJSONMode("youtube_data_api_json", ytSearch, nil, "https://www.googleapis.com/youtube/v3/search?part=snippet&q=wasi")
	if !okYT || !strings.Contains(ytRaw, "Go WASI Tutorial") || !strings.Contains(ytRaw, "https://www.youtube.com/watch?v=abc123") {
		t.Fatalf("youtube_data_api_json failed: ok=%v raw=%s", okYT, ytRaw)
	}

	// #394 Threads list JSON + HTML fallback
	thList := []byte(`{"data":[{"id":"101","username":"builder","text":"Hello from Threads API","media_type":"TEXT_POST","timestamp":"2026-11-28T10:00:00+0000","permalink":"https://www.threads.net/@builder/post/101"}],"paging":{"cursors":{"after":"CUR2"}}}`)
	thDoc, okTH := FormatWave3SocialCreatorJSONDoc("threads_api_json", thList, nil, "https://graph.threads.net/v1.0/me/threads")
	if !okTH || thDoc.NextCursor != "CUR2" || !strings.Contains(thDoc.Markdown, "Hello from Threads API") {
		t.Fatalf("threads_api_json list failed: ok=%v doc=%+v", okTH, thDoc)
	}
	thHTML := `<!doctype html><html><head><title>Builder on Threads</title><meta property="og:title" content="@builder on Threads"><meta property="og:description" content="Sharing notes about open social protocols."></head><body><main><h1>@builder</h1></main></body></html>`
	if resTH := Wave3SocialCreatorRunHTML("threads_html", thHTML, "https://www.threads.net/@builder", "threads-api"); resTH == nil || !strings.Contains(resTH.Markdown, "Sharing notes about open social protocols.") {
		t.Fatalf("threads_html failed: %+v", resTH)
	}

	// #395 Tumblr API v2 JSON + PoW HTML rejection
	tbAPI := []byte(`{"meta":{"status":200,"msg":"OK"},"response":{"blog":{"name":"engineering","title":"Tumblr Engineering","description":"Systems notes"},"total_posts":1,"posts":[{"id_string":"9001","blog_name":"engineering","post_url":"https://www.tumblr.com/engineering/9001/scaling-feeds","type":"text","date":"2026-11-15 10:00:00 GMT","title":"Scaling Feeds","body":"<p>How we partition timeline writes.</p>","note_count":42}]}}`)
	tbDoc, okTB := FormatWave3SocialCreatorJSONDoc("tumblr_api_json", tbAPI, nil, "https://api.tumblr.com/v2/blog/engineering.tumblr.com/posts")
	if !okTB || !strings.Contains(tbDoc.Markdown, "Scaling Feeds") || !strings.Contains(tbDoc.Markdown, "partition timeline writes") {
		t.Fatalf("tumblr_api_json failed: ok=%v doc=%+v", okTB, tbDoc)
	}
	if powRes, okPow := ExtractHTMLOnManifest(loadSocManifest("tumblr"), `<html><head><title>Tumblr</title><script>window.HASHCASH_CONFIG={};</script><script src="/__challenge/challenge.js"></script></head><body></body></html>`, "https://www.tumblr.com/staff", "", nil); okPow || powRes != nil {
		t.Fatalf("tumblr must reject PoW hashcash challenge")
	}

	// #396 Farcaster Hubble castsByFid (Farcaster epoch timestamp) + farcaster_html
	fcHubble := []byte(`{"messages":[{"data":{"type":"MESSAGE_TYPE_CAST_ADD","fid":3,"timestamp":120000000,"castAddBody":{"text":"Hello Farcaster Hub!","embeds":[{"url":"https://farcaster.xyz"}]}},"hash":"0xabc123"}],"nextPageToken":"page2"}`)
	fcDoc, okFC := FormatWave3SocialCreatorJSONDoc("farcaster_hub_json", fcHubble, nil, "https://hub.example-hubble.org/v1/castsByFid?fid=3")
	if !okFC || fcDoc.NextCursor != "page2" || !strings.Contains(fcDoc.Markdown, "Hello Farcaster Hub!") || !strings.Contains(fcDoc.Markdown, "2024-") {
		t.Fatalf("farcaster_hub_json Hubble castsByFid failed: ok=%v doc=%+v", okFC, fcDoc)
	}
	fcHTML := `<!doctype html><html><head><title>dwr on Farcaster</title><meta property="og:title" content="Dan Romero (@dwr)"><meta property="og:description" content="Working on Farcaster."></head><body><main><h1>dwr</h1></main></body></html>`
	if resFC := Wave3SocialCreatorRunHTML("farcaster_html", fcHTML, "https://farcaster.xyz/dwr", "farcaster-hub"); resFC == nil || !strings.Contains(resFC.Markdown, "Working on Farcaster.") {
		t.Fatalf("farcaster_html failed: %+v", resFC)
	}

	// #397 Nostr plain NIP-11 + NIP-01 envelope sanitization + 20-event cap + njump HTML
	plainNIP11 := []byte(`{"name":"relay.primal.net","description":"Primal public Nostr relay","pubkey":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","supported_nips":[1,11,42],"software":"https://github.com/PrimalHQ/primal-server","version":"2.1"}`)
	nip11Doc, okN11 := FormatWave3SocialCreatorJSONDoc("nostr_relay_json", plainNIP11, nil, "https://relay.primal.net/")
	if !okN11 || nip11Doc.Title != "relay.primal.net" || !strings.Contains(nip11Doc.Markdown, "Primal public Nostr relay") {
		t.Fatalf("nostr_relay_json plain NIP-11 failed: ok=%v doc=%+v", okN11, nip11Doc)
	}
	// Verify >20 events capped to 20 and dangerous script/javascript links neutralized
	var evObjs []map[string]any
	for i := 0; i < 25; i++ {
		evObjs = append(evObjs, map[string]any{
			"id":         strings.Repeat("a", 64),
			"pubkey":     strings.Repeat("b", 64),
			"created_at": 1732838400 + i,
			"kind":       1,
			"content":    "Note [bad](javascript:alert(1)) <script>evil()</script>",
		})
	}
	envBytes, _ := json.Marshal(map[string]any{"relay": "https://nos.lol/", "nip11": map[string]any{"name": "nos.lol"}, "events": evObjs})
	envDoc, okEnv := FormatWave3SocialCreatorJSONDoc("nostr_relay_json", envBytes, nil, "https://nos.lol/")
	if !okEnv || len(envDoc.Records) != 20 || strings.Contains(envDoc.Markdown, "<script>") || strings.Contains(envDoc.Markdown, "javascript:alert") {
		t.Fatalf("nostr_relay_json envelope safety/cap failed: ok=%v len=%d md=%s", okEnv, len(envDoc.Records), envDoc.Markdown)
	}
	njumpHTML := `<!doctype html><html><head><title>Note by fiatjaf | njump</title><meta property="og:title" content="Note by fiatjaf"></head><body><article itemprop="articleBody"><p>Nostr is a simple, open protocol for global publishing.</p></article><time datetime="2026-11-28T05:00:00Z">Nov 28</time></body></html>`
	if resNJ, okNJ := ExtractHTMLOnManifest(loadSocManifest("nostr-relays"), njumpHTML, "https://njump.me/nevent1abc", "", nil); !okNJ || resNJ == nil || !strings.Contains(resNJ.Markdown, "open protocol for global publishing") {
		t.Fatalf("nostr-relays njump HTML failed: %+v", resNJ)
	}

	// #398 Product Hunt HTML JSON-LD + CF challenge rejection
	phHTML := `<!doctype html><html><head><title>Claude 3.5 Sonnet - Product Hunt</title><script type="application/ld+json">{"@type":"SoftwareApplication","name":"Claude 3.5 Sonnet","description":"Fast frontier intelligence model.","author":{"@type":"Organization","name":"Anthropic"}}</script></head><body><h1>Claude 3.5 Sonnet</h1></body></html>`
	if resPH := Wave3SocialCreatorRunHTML("product_hunt_html", phHTML, "https://www.producthunt.com/posts/claude-3-5-sonnet", "product-hunt"); resPH == nil || !strings.Contains(resPH.Markdown, "Fast frontier intelligence model.") {
		t.Fatalf("product_hunt_html failed: %+v", resPH)
	}

	// #399 Beehiiv API v2 JSON + Substack Note permalink preloads-json
	bhAPI := []byte(`{"data":[{"id":"post_1","title":"Weekly Systems Digest","subtitle":"Deep dive into edge workers","authors":["Ada Lovelace"],"status":"confirmed","publish_date":1732838400,"web_url":"https://digest.example.com/p/weekly-systems"}],"total_results":1}`)
	if bhDoc, okBH := FormatWave3SocialCreatorJSONDoc("beehiiv_api_json", bhAPI, nil, "https://api.beehiiv.com/v2/publications/pub_1/posts"); !okBH || !strings.Contains(bhDoc.Markdown, "Weekly Systems Digest") {
		t.Fatalf("beehiiv_api_json failed: ok=%v doc=%+v", okBH, bhDoc)
	}
	ssNoteHTML := `<!doctype html><html><head><title>Note by Hamish | Substack</title><script id="preloads-json" type="application/json">{"initialComment":{"id":"c-696062135","name":"Hamish McKenzie","handle":"hamish","date":"2026-11-22T18:10:00Z","body":"Readers deserve direct control over their feeds."}}</script></head><body></body></html>`
	if resSSN, okSSN := ExtractHTMLOnManifest(loadSocManifest("substack-notes-beehiiv"), ssNoteHTML, "https://substack.com/@hamish/note/c-696062135", "", nil); !okSSN || resSSN == nil || !strings.Contains(resSSN.Markdown, "Readers deserve direct control") {
		t.Fatalf("substack-notes-beehiiv single note failed: %+v", resSSN)
	}
}

func TestWave3SocialCreatorFixturesGoldenAndNegativeShells(t *testing.T) {
	registerWave3SocialCreatorHTMLModes()

	type fixtureNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixtureDoc struct {
		AdapterID              string       `json:"adapterId"`
		Mode                   string       `json:"mode"`
		InputURL               string       `json:"inputUrl"`
		ExpectedFetchURL       string       `json:"expectedFetchUrl"`
		MockPayload            string       `json:"mockPayload"`
		ExpectTitleIncludes    string       `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string     `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNeg `json:"negativeCases"`
	}

	ids := []string{
		"youtube-data-api",
		"threads-api",
		"tumblr",
		"farcaster-hub",
		"nostr-relays",
		"product-hunt",
		"substack-notes-beehiiv",
		"patreon-public",
	}

	hostileHTML := `<!doctype html><html><head><title>Social</title></head><body><h1>Social</h1>` + strings.Repeat(`<div class="x" `, 6500) + `</body></html>`

	for _, id := range ids {
		fpath := resolveAdapterFixturePath(id)
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fpath, err)
		}
		var fx fixtureDoc
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", fpath, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s: adapterId=%q != %q", id, fx.AdapterID, id)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s: expected >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		mRaw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(mRaw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		start := time.Now()
		var gotTitle, gotMD string
		if fx.Mode == "twin" {
			tm, ok := wave3SocialResolveManifest(t, m, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: failed to resolve twin for %s", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: FetchURL=%q, want %q", id, tm.FetchURL, fx.ExpectedFetchURL)
			}
			if tm.ExtractMode() != "" && IsWave3SocialCreatorJSONMode(tm.ExtractMode()) {
				doc, okDoc := FormatWave3SocialCreatorJSONDoc(tm.ExtractMode(), []byte(fx.MockPayload), tm.params, fx.InputURL)
				if !okDoc || doc == nil {
					t.Fatalf("%s: FormatWave3SocialCreatorJSONDoc(%s) failed", id, tm.ExtractMode())
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			} else {
				doc, okDoc := tm.Format(fx.MockPayload)
				if !okDoc || doc == nil {
					t.Fatalf("%s: tm.Format failed", id)
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			}
		} else {
			if len(m.HTMLRoutes) == 0 {
				t.Fatalf("%s: expected htmlRoutes", id)
			}
			htmlMode := m.HTMLRoutes[0].EffectiveMode()
			var res *DeclarativePostFetchResult
			if htmlMode == "dsl_v2" {
				res, _ = ExtractHTMLOnManifest(m, fx.MockPayload, fx.InputURL, "", nil)
			} else {
				res = Wave3SocialCreatorRunHTML(htmlMode, fx.MockPayload, fx.InputURL, id)
			}
			if res == nil {
				t.Fatalf("%s: HTML extraction (%s) returned nil on golden payload", id, htmlMode)
			}
			gotTitle, gotMD = res.Title, res.Markdown
		}
		if elapsed := time.Since(start); elapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s: golden extraction took %v (> 25ms)", id, elapsed)
		}
		if fx.ExpectTitleIncludes != "" && !strings.Contains(gotTitle, fx.ExpectTitleIncludes) {
			t.Fatalf("%s: title %q missing %q", id, gotTitle, fx.ExpectTitleIncludes)
		}
		for _, sub := range fx.ExpectMarkdownIncludes {
			if !strings.Contains(gotMD, sub) {
				t.Fatalf("%s: markdown missing %q\nmarkdown:\n%s", id, sub, gotMD)
			}
		}

		// Hostile unclosed div 100KB perf budget (< 75ms) on HTML modes
		if len(m.HTMLRoutes) > 0 {
			hStart := time.Now()
			if m.HTMLRoutes[0].EffectiveMode() == "dsl_v2" {
				_, _ = ExtractHTMLOnManifest(m, hostileHTML, fx.InputURL, "", nil)
			} else {
				_ = Wave3SocialCreatorRunHTML(m.HTMLRoutes[0].EffectiveMode(), hostileHTML, fx.InputURL, id)
			}
			if hElapsed := time.Since(hStart); hElapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
				t.Fatalf("%s: hostile unclosed-div HTML took %v (> 75ms)", id, hElapsed)
			}
		}

		for _, nc := range fx.NegativeCases {
			negURL := fx.InputURL
			if nc.FinalURL != "" {
				negURL = nc.FinalURL
			} else if nc.InputURL != "" {
				negURL = nc.InputURL
			}
			if len(m.HTMLRoutes) > 0 {
				var res *DeclarativePostFetchResult
				if m.HTMLRoutes[0].EffectiveMode() == "dsl_v2" {
					res, _ = ExtractHTMLOnManifest(m, nc.Payload, negURL, "", nil)
				} else {
					res = Wave3SocialCreatorRunHTML(m.HTMLRoutes[0].EffectiveMode(), nc.Payload, negURL, id)
				}
				if res != nil {
					t.Fatalf("%s:%s: HTML mode unexpectedly extracted content on negative case", id, nc.Name)
				}
			}
			if tm, ok := wave3SocialResolveManifest(t, m, negURL); ok && tm != nil {
				if tm.ExtractMode() != "" {
					if doc, okDoc := FormatWave3SocialCreatorJSONDoc(tm.ExtractMode(), []byte(nc.Payload), tm.params, negURL); okDoc && doc != nil {
						t.Fatalf("%s:%s: JSON mode unexpectedly formatted negative payload", id, nc.Name)
					}
				} else if tm.route.DSLV2 != nil {
					if doc, okDoc := tm.Format(nc.Payload); okDoc && doc != nil {
						t.Fatalf("%s:%s: dslV2 twin route unexpectedly formatted negative payload", id, nc.Name)
					}
				}
			}
			st := nc.Status
			if st == 0 {
				st = 200
			}
			if st >= 200 && st < 300 && strings.HasPrefix(strings.TrimSpace(nc.Payload), "<") {
				ext := ExtractHTMLDocumentFull(nc.Payload, FullExtractOptions{
					BaseURL:         negURL,
					OnlyMainContent: true,
				})
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   st,
					RawHTML:  nc.Payload,
					Markdown: ext.Markdown,
					URL:      fx.InputURL,
					FinalURL: negURL,
					Title:    waveCommonExtractTitleBounded(nc.Payload),
				})
				if cs.State == "active" {
					t.Fatalf("%s:%s (status=%d): ClassifyContentStateFull unexpectedly returned active (%s)", id, nc.Name, st, cs.Reason)
				}
			}
		}
	}
}

func TestWave3SocialCreatorR7MarkdownHardening(t *testing.T) {
	registerWave3SocialCreatorHTMLModes()
	reInjectedHeading := regexp.MustCompile(`(?m)^#{1,6}[ \t]+InjectedHeading`)

	// 1. #397 nostr_relay_json: NIP-11 name/description + NIP-01 event content
	nostrPayload, err := json.Marshal(map[string]any{
		"relay": "https://nos.lol/",
		"nip11": map[string]any{
			"name":        "Relay [Phish](https://evil.example/nname)",
			"description": "Desc [Phish](https://evil.example/ndesc)\n# InjectedHeading",
			"software":    "https://github.com/nostr-protocol/nips",
		},
		"events": []map[string]any{
			{
				"id":         strings.Repeat("a", 64),
				"pubkey":     strings.Repeat("b", 64),
				"created_at": 1732838400,
				"kind":       1,
				"content":    "Hello [Phish](https://evil.example/nev) <script>alert(1)</script>",
			},
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal(nostr): %v", err)
	}
	nostrDoc, okNostr := FormatWave3SocialCreatorJSONDoc("nostr_relay_json", nostrPayload, nil, "https://nos.lol/")
	if !okNostr || nostrDoc == nil {
		t.Fatalf("nostr_relay_json R7 payload failed: ok=%v doc=%+v", okNostr, nostrDoc)
	}
	if hasUnescapedClickableEvilLinkR10(nostrDoc.Markdown) || strings.Contains(nostrDoc.Markdown, "[Phish](") || !strings.Contains(nostrDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("nostr_relay_json leaked unescaped Markdown link:\n%s", nostrDoc.Markdown)
	}
	for _, wantEsc := range []string{
		`Relay \[Phish\]\(https://evil.example/nname)`,
		`Desc \[Phish\]\(https://evil.example/ndesc)`,
		`Hello \[Phish\]\(https://evil.example/nev)`,
	} {
		if !strings.Contains(nostrDoc.Markdown, wantEsc) {
			t.Fatalf("nostr_relay_json missing escaped substring %q in Markdown:\n%s", wantEsc, nostrDoc.Markdown)
		}
	}
	if reInjectedHeading.MatchString(nostrDoc.Markdown) {
		t.Fatalf("nostr_relay_json allowed injected heading in Markdown:\n%s", nostrDoc.Markdown)
	}
	if !strings.Contains(nostrDoc.Title, "[Phish]") {
		t.Fatalf("nostr_relay_json Title should remain unescaped plain text, got %q", nostrDoc.Title)
	}
	if len(nostrDoc.Records) == 0 {
		t.Fatalf("nostr_relay_json expected >= 1 record")
	}
	recContent, _ := nostrDoc.Records[0]["content"].(string)
	if !strings.Contains(recContent, "Hello [Phish](https://evil.example/nev)") || strings.Contains(recContent, "<script>") || strings.Contains(recContent, `\[Phish\]`) {
		t.Fatalf("nostr_relay_json Records[0][content] must preserve clean unescaped text without <script>, got %q", recContent)
	}

	// 2. #394 threads_api_json: single object + list object
	threadsSingle, err := json.Marshal(map[string]any{
		"id":                "th-1",
		"name":              "Author [Phish](https://evil.example/soc)",
		"text":              "Post [Phish](https://evil.example/soc)\n# InjectedHeading",
		"threads_biography": "Bio [Phish](https://evil.example/soc)\n# InjectedHeading",
		"media_type":        "TEXT_POST",
		"timestamp":         "2026-11-28T10:00:00+0000",
	})
	if err != nil {
		t.Fatalf("json.Marshal(threadsSingle): %v", err)
	}
	thDoc, okTH := FormatWave3SocialCreatorJSONDoc("threads_api_json", threadsSingle, nil, "https://graph.threads.net/v1.0/th-1")
	if !okTH || thDoc == nil {
		t.Fatalf("threads_api_json R7 single failed")
	}
	if hasUnescapedClickableEvilLinkR10(thDoc.Markdown) || strings.Contains(thDoc.Markdown, "[Phish](") || !strings.Contains(thDoc.Markdown, `\[Phish\]`) || reInjectedHeading.MatchString(thDoc.Markdown) {
		t.Fatalf("threads_api_json single leaked unescaped Markdown or injected heading:\n%s", thDoc.Markdown)
	}
	if !strings.Contains(thDoc.Title, "[Phish]") {
		t.Fatalf("threads_api_json single Title should remain unescaped, got %q", thDoc.Title)
	}
	if recText, _ := thDoc.Records[0]["text"].(string); !strings.Contains(recText, "Post [Phish](https://evil.example/soc)") {
		t.Fatalf("threads_api_json Records[0][text] should remain unescaped, got %q", recText)
	}

	threadsList, err := json.Marshal(map[string]any{
		"data": []map[string]any{
			{
				"id":         "th-2",
				"username":   "u [Phish](https://evil.example/soc)",
				"text":       "Row [Phish](https://evil.example/soc)",
				"media_type": "TEXT [Phish](https://evil.example/soc)",
				"timestamp":  "2026-11-28T10:00:00+0000",
			},
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal(threadsList): %v", err)
	}
	thListDoc, okTHL := FormatWave3SocialCreatorJSONDoc("threads_api_json", threadsList, nil, "https://graph.threads.net/v1.0/me/threads")
	if !okTHL || thListDoc == nil || hasUnescapedClickableEvilLinkR10(thListDoc.Markdown) || strings.Contains(thListDoc.Markdown, "[Phish](") || !strings.Contains(thListDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("threads_api_json list leaked unescaped Markdown:\n%+v", thListDoc)
	}

	// 3. #399 substack-notes-beehiiv (migrated to dsl_v2)
	preloadsObj := map[string]any{
		"publicProfile": map[string]any{
			"name":   "Author [Phish](https://evil.example/soc)",
			"handle": "author_soc",
			"bio":    "Bio [Phish](https://evil.example/soc)",
		},
		"initialComment": map[string]any{
			"id":     "c-r7",
			"name":   "Author [Phish](https://evil.example/soc)",
			"handle": "author_soc",
			"date":   "2026-11-22T18:10:00Z",
			"body":   "Note body [Phish](https://evil.example/soc)\n# InjectedHeading",
		},
	}
	preloadsRaw, err := json.Marshal(preloadsObj)
	if err != nil {
		t.Fatalf("json.Marshal(preloads): %v", err)
	}
	ssRawM, errSSM := os.ReadFile(resolveManifestPath("substack-notes-beehiiv"))
	if errSSM != nil {
		t.Fatalf("read substack-notes-beehiiv.yaml: %v", errSSM)
	}
	ssManifest, errSSP := ParseDeclarativeYAMLManifest(ssRawM)
	if errSSP != nil {
		t.Fatalf("parse substack-notes-beehiiv.yaml: %v", errSSP)
	}
	ssHTML := `<!doctype html><html><head><title>Author [Phish](https://evil.example/soc) | Substack</title><script id="preloads-json" type="application/json">` + string(preloadsRaw) + `</script></head><body></body></html>`
	ssRes, okSS := ExtractHTMLOnManifest(ssManifest, ssHTML, "https://substack.com/@author_soc/note/c-r7", "", nil)
	if !okSS || ssRes == nil {
		t.Fatalf("substack-notes-beehiiv R7 returned nil")
	}
	if hasUnescapedClickableEvilLinkR10(ssRes.Markdown) || strings.Contains(ssRes.Markdown, "[Phish](") || !strings.Contains(ssRes.Markdown, `\[Phish\]`) || reInjectedHeading.MatchString(ssRes.Markdown) {
		t.Fatalf("substack-notes-beehiiv leaked unescaped Markdown or injected heading:\n%s", ssRes.Markdown)
	}
	if !strings.Contains(ssRes.Title, "[Phish]") {
		t.Fatalf("substack-notes-beehiiv Title should remain unescaped, got %q", ssRes.Title)
	}
	if recBody, _ := ssRes.Records[0]["body"].(string); !strings.Contains(recBody, "Note body [Phish](https://evil.example/soc)") {
		t.Fatalf("substack-notes-beehiiv Records[0][body] should remain unescaped, got %q", recBody)
	}
}
