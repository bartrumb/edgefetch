package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2dTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, opts)
}

func TestWave2dMediaVideoModePredicates(t *testing.T) {
	jsonModes := []string{
		"medium_json",
		"newsletter_ghost_json",
		"apple_podcast_lookup_json",
		"twitch_kick_json",
		"rumble_odysee_json",
	}
	for _, m := range jsonModes {
		if !IsWave2dMediaVideoJSONMode(m) {
			t.Fatalf("IsWave2dMediaVideoJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dMediaVideoJSONMode("unknown_json") {
		t.Fatalf("IsWave2dMediaVideoJSONMode(unknown_json) = true, want false")
	}

	textModes := []string{
		"npr_pbs_rss_xml",
		"medium_xssi_json",
		"medium_rss_xml",
		"newsletter_rss_xml",
		"newswire_rss_xml",
	}
	for _, m := range textModes {
		if !IsWave2dMediaVideoTextMode(m) {
			t.Fatalf("IsWave2dMediaVideoTextMode(%q) = false, want true", m)
		}
	}
	if IsWave2dMediaVideoTextMode("unknown_text") {
		t.Fatalf("IsWave2dMediaVideoTextMode(unknown_text) = true, want false")
	}

	htmlModes := []string{
		"brightspot_html",
		"wp_vip_newspack_html",
		"nyt_html",
		"npr_pbs_html",
		"medium_html",
		"newsletter_archives_html",
		"newswire_html",
		"podcasts_apple_html",
		"vimeo_html",
		"wistia_html",
		"brightcove_html",
		"jwplayer_html",
		"twitch_kick_html",
		"rumble_odysee_html",
	}
	for _, m := range htmlModes {
		if !IsWave2dMediaVideoHTMLMode(m) {
			t.Fatalf("IsWave2dMediaVideoHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dMediaVideoHTMLMode("unknown_html") {
		t.Fatalf("IsWave2dMediaVideoHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2dMediaVideoManifestsAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"brightspot",
		"gannett-usatoday-network",
		"wordpress-vip-newspack",
		"nyt-api",
		"npr-pbs",
		"ap-news",
		"medium",
		"newsletter-archives",
		"newswire-pack",
		"podcasts-apple-lookup",
		"vimeo",
		"wistia",
		"brightcove",
		"jwplayer",
		"twitch-kick",
		"rumble-odysee",
	}
	manifests := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", slug, err)
		}
		manifests[slug] = m
	}

	// #147 & #148 domain exclusions
	for _, d := range manifests["brightspot"].Domains {
		if strings.Contains(d, "deseret") {
			t.Fatalf("brightspot must not claim deseret.com")
		}
	}
	for _, d := range manifests["gannett-usatoday-network"].Domains {
		if strings.Contains(d, "statesman") {
			t.Fatalf("gannett-usatoday-network must not claim statesman.com")
		}
	}

	// #149 wordpress-vip-newspack: routes /wp-json/wp/v2/posts/*, never WooCommerce /wp-json/wc/
	if m, ok := wave2dTestResolveManifest(t, manifests["wordpress-vip-newspack"], "https://calmatters.org/wp-json/wp/v2/posts/516249", DeclarativeResolveOptions{}); !ok || m == nil {
		t.Fatalf("expected wordpress-vip-newspack to resolve wp/v2/posts/516249")
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["wordpress-vip-newspack"], "https://shop.example.com/wp-json/wc/store/v1/products/42", DeclarativeResolveOptions{}); ok {
		t.Fatalf("wordpress-vip-newspack must not match WooCommerce /wp-json/wc/ routes")
	}

	// #153 medium routing
	if m, ok := wave2dTestResolveManifest(t, manifests["medium"], "https://medium.com/@medium/updating-our-rules-june-2023-62edea66ffa4", DeclarativeResolveOptions{}); !ok || m == nil || m.FetchURL != "https://medium.com/@medium/updating-our-rules-june-2023-62edea66ffa4?format=json" {
		t.Fatalf("unexpected medium @handle twin: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dTestResolveManifest(t, manifests["medium"], "https://medium.com/p/62edea66ffa4", DeclarativeResolveOptions{}); !ok || m == nil || m.FetchURL != "https://medium.com/p/62edea66ffa4?format=json" {
		t.Fatalf("unexpected medium /p/ twin: ok=%v m=%+v", ok, m)
	}

	// #154 newsletter-archives must NOT match generic /feed/ on arbitrary domains (avoids #144 product-feed-discovery collision)
	if _, ok := wave2dTestResolveManifest(t, manifests["newsletter-archives"], "https://shop.example.com/feed/", DeclarativeResolveOptions{}); ok {
		t.Fatalf("newsletter-archives must not match generic /feed/ on arbitrary domain")
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["newsletter-archives"], "https://milkroad.beehiiv.com/feed", DeclarativeResolveOptions{}); !ok {
		t.Fatalf("newsletter-archives should match .beehiiv.com/feed")
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["newsletter-archives"], "https://demo.example.com/ghost/api/content/posts/?key=abc", DeclarativeResolveOptions{}); !ok {
		t.Fatalf("newsletter-archives should match /ghost/api/content/posts/")
	}

	// #156 podcasts-apple-lookup: itunes.apple.com/lookup resolves, podcasts.apple.com uses htmlRoutes only
	if _, ok := wave2dTestResolveManifest(t, manifests["podcasts-apple-lookup"], "https://itunes.apple.com/lookup?id=1200361736&entity=podcast", DeclarativeResolveOptions{}); !ok {
		t.Fatalf("expected itunes.apple.com/lookup to resolve twin")
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["podcasts-apple-lookup"], "https://podcasts.apple.com/us/podcast/the-daily/id1200361736", DeclarativeResolveOptions{}); ok {
		t.Fatalf("podcasts.apple.com must use htmlRoutes, not a cross-domain twin")
	}

	// #158 wistia: /embed/iframe -> /embed/medias/*.json, NOT /oembed
	if m, ok := wave2dTestResolveManifest(t, manifests["wistia"], "https://fast.wistia.com/embed/iframe/29b0fbf547", DeclarativeResolveOptions{}); !ok || m == nil || m.FetchURL != "https://fast.wistia.com/embed/medias/29b0fbf547.json" {
		t.Fatalf("unexpected wistia iframe twin: ok=%v m=%+v", ok, m)
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["wistia"], "https://fast.wistia.com/oembed?url=https://fast.wistia.com/medias/29b0fbf547", DeclarativeResolveOptions{}); ok {
		t.Fatalf("wistia must not match disallowed /oembed")
	}

	// #159 brightcove: page-key defaults ON; opt-out when AllowPageKeyTwins=false
	bcURL := "https://edge.api.brightcove.com/playback/v1/accounts/1752604059001/videos/4093643993001"
	if _, ok := wave2dTestResolveManifest(t, manifests["brightcove"], bcURL, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(false)}); ok {
		t.Fatalf("brightcove page-key twin must be disabled when AllowPageKeyTwins=false")
	}
	if mDef, okDef := wave2dTestResolveManifest(t, manifests["brightcove"], bcURL, DeclarativeResolveOptions{}); !okDef || mDef == nil || !mDef.RequiresPageKeyOptIn {
		t.Fatalf("brightcove page-key twin failed with default AllowPageKeyTwins: ok=%v m=%+v", okDef, mDef)
	}
	if m, ok := wave2dTestResolveManifest(t, manifests["brightcove"], bcURL, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)}); !ok || m == nil || !m.RequiresPageKeyOptIn {
		t.Fatalf("brightcove page-key twin failed when AllowPageKeyTwins=true: ok=%v m=%+v", ok, m)
	}

	// #162 rumble-odysee: 2-segment Odysee video claim -> same-origin /$/oembed, 1-segment channel -> no twin, rumble /api/ -> no twin
	if m, ok := wave2dTestResolveManifest(t, manifests["rumble-odysee"], "https://odysee.com/@Odysee:8/channel-roundup-may-2026:e", DeclarativeResolveOptions{}); !ok || m == nil || m.FetchURL != "https://odysee.com/$/oembed?url=https%3A%2F%2Fodysee.com%2F%40Odysee%3A8%2Fchannel-roundup-may-2026%3Ae&format=json" {
		t.Fatalf("unexpected odysee video oEmbed fetchUrl: ok=%v m=%+v", ok, m)
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["rumble-odysee"], "https://odysee.com/@Odysee:8", DeclarativeResolveOptions{}); ok {
		t.Fatalf("odysee channel URL without video claim must fall back to HTML")
	}
	if _, ok := wave2dTestResolveManifest(t, manifests["rumble-odysee"], "https://rumble.com/api/Media/oembed.json", DeclarativeResolveOptions{}); ok {
		t.Fatalf("rumble /api/ must never resolve twin")
	}
}

func TestWave2dMediaVideoJSONAndAntiXSSIFormatters(t *testing.T) {
	// #153 Medium anti-XSSI linear strip + HTML rejection + textMode alias
	mediumRaw := "])}while(1);</x>{\"success\":true,\"payload\":{\"value\":{\"id\":\"62edea66ffa4\",\"title\":\"Updating our rules\",\"creatorId\":\"u1\",\"firstPublishedAt\":1687305600000,\"virtuals\":{\"subtitle\":\"June 2023 update\",\"readingTime\":3.5},\"canonicalUrl\":\"https://medium.com/@medium/updating-our-rules-june-2023-62edea66ffa4\",\"content\":{\"bodyModel\":{\"paragraphs\":[{\"type\":1,\"text\":\"We are updating our Medium rules.\"}]}}},\"references\":{\"User\":{\"u1\":{\"name\":\"Medium Staff\"}}}}}"
	doc, ok := FormatWave2dMediaVideoJSONDoc("medium_json", []byte(mediumRaw), nil, "https://medium.com/p/62edea66ffa4?format=json")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Updating our rules") || !strings.Contains(doc.Markdown, "Medium Staff") {
		t.Fatalf("medium_json failed: ok=%v doc=%+v", ok, doc)
	}
	if txtDoc, txtOK := FormatWave2dMediaVideoTextDoc("medium_xssi_json", "\xEF\xBB\xBF  "+mediumRaw, nil, "https://medium.com/p/62edea66ffa4?format=json"); !txtOK || txtDoc == nil || txtDoc.Title != "Updating our rules" {
		t.Fatalf("medium_xssi_json failed: ok=%v doc=%+v", txtOK, txtDoc)
	}
	if _, htmlErr := FormatWave2dMediaVideoJSONDoc("medium_json", []byte("<!doctype html><html><title>403 Forbidden</title></html>"), nil, "https://medium.com/p/bad"); htmlErr {
		t.Fatalf("medium_json must reject HTML payloads")
	}
	if _, errEnv := FormatWave2dMediaVideoJSONDoc("medium_json", []byte(`])}while(1);</x>{"success":false,"error":"Not found"}`), nil, "https://medium.com/p/bad"); errEnv {
		t.Fatalf("medium_json must reject success=false error payloads")
	}

	loadManifest := func(id string) *DeclarativeAdapterManifest {
		raw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}
		return m
	}

	// #149 wordpress-vip-newspack dsl:2 single + >25 cap + error reject
	wpManifest := loadManifest("wordpress-vip-newspack")
	wpSingle := `{"id":516249,"date_gmt":"2026-11-20T12:00:00","slug":"cal-funders","link":"https://calmatters.org/commentary/2026/11/cal-funders/","title":{"rendered":"California Funders Give Bravely"},"excerpt":{"rendered":"<p>Summary here.</p>"},"content":{"rendered":"<p>Full article body text.</p>","protected":false},"yoast_head_json":{"author":"Jane Reporter"}}`
	wpSingleURL := "https://calmatters.org/wp-json/wp/v2/posts/516249"
	if d, ok := FormatTwinOnManifest(wpManifest, wpSingleURL, wpSingle, wpSingleURL); !ok || !strings.Contains(d.Markdown, "California Funders Give Bravely") || d.Author != "Jane Reporter" {
		t.Fatalf("wordpress-vip-newspack dsl:2 single failed: ok=%v d=%+v", ok, d)
	}
	var wpItems []string
	for i := 1; i <= 30; i++ {
		wpItems = append(wpItems, fmt.Sprintf(`{"id":%d,"date_gmt":"2026-11-20T12:00:00","slug":"p-%d","link":"https://calmatters.org/p-%d/","title":{"rendered":"Post %d"}}`, i, i, i, i))
	}
	wpArrURL := "https://calmatters.org/wp-json/wp/v2/posts"
	wpArrDoc, wpArrOK := FormatTwinOnManifest(wpManifest, wpArrURL, "["+strings.Join(wpItems, ",")+"]", wpArrURL)
	if !wpArrOK || len(wpArrDoc.Records) != 25 || *wpArrDoc.Total != 30 || !*wpArrDoc.Truncated || wpArrDoc.NextCursor != "25" {
		t.Fatalf("wordpress-vip-newspack dsl:2 25-record cap failed: ok=%v doc=%+v", wpArrOK, wpArrDoc)
	}
	if _, wpErr := FormatTwinOnManifest(wpManifest, "https://calmatters.org/wp-json/wp/v2/posts/0", `{"code":"rest_post_invalid_id","message":"Invalid post ID.","data":{"status":404}}`, "https://calmatters.org/wp-json/wp/v2/posts/0"); wpErr {
		t.Fatalf("wordpress-vip-newspack dsl:2 must reject REST 404 envelope")
	}

	// #150 nyt-api migrated to dsl: 2 (TestDSLV2MigrationGolden); the twin must still format and reject faults.
	nytPayload := `{"status":"OK","section":"Home","num_results":1,"results":[{"section":"U.S.","title":"Major Policy Shift","abstract":"Details on the policy announcement.","url":"https://www.nytimes.com/2026/11/28/us/policy.html","byline":"By Alice Smith","published_date":"2026-11-28T06:00:00-05:00"}]}`
	nytTM, nytOK := ResolveDeclarativeTwinWithOptions("https://api.nytimes.com/svc/topstories/v2/home.json", DeclarativeResolveOptions{})
	if !nytOK || nytTM.route.DSLV2 == nil {
		t.Fatalf("nyt-api top stories twin must resolve to a dsl: 2 route")
	}
	if d, ok := nytTM.Format(nytPayload); !ok || !strings.Contains(d.Markdown, "Major Policy Shift") {
		t.Fatalf("nyt-api dsl:2 failed: ok=%v d=%+v", ok, d)
	}
	if _, nytErr := nytTM.Format(`{"fault":{"faultstring":"Invalid ApiKey"}}`); nytErr {
		t.Fatalf("nyt-api dsl:2 must reject fault envelope")
	}
	if _, nytErr := nytTM.Format(`{"status":"ERROR","results":[{"title":"x"}]}`); nytErr {
		t.Fatalf("nyt-api dsl:2 must reject status ERROR via guard.rejectWhen")
	}

	// #154 newsletter_ghost_json
	ghostPayload := `{"posts":[{"title":"Ghost Editor Release","slug":"editor-release","published_at":"2026-11-15T10:00:00.000Z","url":"https://ghost.org/changelog/editor-release/","primary_author":{"name":"Ghost Team"},"html":"<p>New visibility controls.</p>"}]}`
	if d, ok := FormatWave2dMediaVideoJSONDoc("newsletter_ghost_json", []byte(ghostPayload), nil, "https://demo.ghost.io/ghost/api/content/posts/"); !ok || !strings.Contains(d.Markdown, "Ghost Editor Release") {
		t.Fatalf("newsletter_ghost_json failed: ok=%v d=%+v", ok, d)
	}

	// #156 apple_podcast_lookup_json
	itunesPayload := `{"resultCount":1,"results":[{"collectionId":1200361736,"collectionName":"The Daily","artistName":"The New York Times","feedUrl":"https://feeds.simplecast.com/54nAGcIl","collectionViewUrl":"https://podcasts.apple.com/us/podcast/the-daily/id1200361736","primaryGenreName":"News","trackCount":2400,"releaseDate":"2026-11-28T10:45:00Z"}]}`
	if d, ok := FormatWave2dMediaVideoJSONDoc("apple_podcast_lookup_json", []byte(itunesPayload), nil, "https://itunes.apple.com/lookup?id=1200361736&entity=podcast"); !ok || !strings.Contains(d.Markdown, "The Daily") {
		t.Fatalf("apple_podcast_lookup_json failed: ok=%v d=%+v", ok, d)
	}

	// #157 vimeo dsl:2
	vimeoManifest := loadManifest("vimeo")
	vimeoPayload := `{"type":"video","title":"The New Vimeo Player","author_name":"Vimeo","author_url":"https://vimeo.com/staff","video_id":76979871,"duration":62,"upload_date":"2013-10-15 11:00:00","description":"Official demo video."}`
	if d, ok := FormatTwinOnManifest(vimeoManifest, "https://vimeo.com/76979871", vimeoPayload, "https://vimeo.com/76979871"); !ok || !strings.Contains(d.Markdown, "76979871") || strings.Contains(d.Markdown, "<iframe") {
		t.Fatalf("vimeo dsl:2 failed: ok=%v d=%+v", ok, d)
	}

	// #158 wistia dsl:2
	wistiaManifest := loadManifest("wistia")
	wistiaPayload := `{"media":{"hashedId":"29b0fbf547","name":"Wistia Launch Video","duration":95.4,"createdAt":1700000000,"description":"<p>Product walkthrough.</p>","assets":[{"type":"OriginalFile","width":1920,"height":1080,"url":"https://embed-ssl.wistia.com/deliveries/demo.mp4"}]}}`
	wistiaURL := "https://fast.wistia.com/embed/medias/29b0fbf547.json"
	if d, ok := FormatTwinOnManifest(wistiaManifest, wistiaURL, wistiaPayload, wistiaURL); !ok || !strings.Contains(d.Markdown, "29b0fbf547") {
		t.Fatalf("wistia dsl:2 failed: ok=%v d=%+v", ok, d)
	}

	// #159 brightcove dsl:2 + error array reject
	bcManifest := loadManifest("brightcove")
	bcPayload := `{"id":"4093643993001","account_id":"1752604059001","name":"Tiger Video","description":"Brightcove sample clip","duration":31200,"published_at":"2015-03-05T15:12:00Z","tags":["nature"],"sources":[{"type":"application/x-mpegURL","src":"https://manifest.prod.boltdns.net/sample.m3u8"}]}`
	bcURL := "https://edge.api.brightcove.com/playback/v1/accounts/1752604059001/videos/4093643993001"
	if d, ok := FormatTwinOnManifest(bcManifest, bcURL, bcPayload, bcURL); !ok || !strings.Contains(d.Markdown, "Tiger Video") {
		t.Fatalf("brightcove dsl:2 failed: ok=%v d=%+v", ok, d)
	}
	bcBadURL := "https://edge.api.brightcove.com/playback/v1/accounts/1752604059001/videos/4093643993001"
	if _, bcErr := FormatTwinOnManifest(bcManifest, bcBadURL, `[{"error_code":"VIDEO_NOT_FOUND"}]`, bcBadURL); bcErr {
		t.Fatalf("brightcove dsl:2 must reject error array")
	}

	// #160 jwplayer dsl:2
	jwManifest := loadManifest("jwplayer")
	jwPayload := `{"title":"JW Sample Playlist","playlist":[{"mediaid":"1b02B03R","title":"JW Sample Video","description":"Demo clip","duration":45,"pubdate":1700000000,"link":"https://cdn.jwplayer.com/previews/1b02B03R"}]}`
	jwURL := "https://cdn.jwplayer.com/v2/media/1b02B03R"
	if d, ok := FormatTwinOnManifest(jwManifest, jwURL, jwPayload, jwURL); !ok || !strings.Contains(d.Markdown, "1b02B03R") {
		t.Fatalf("jwplayer dsl:2 failed: ok=%v d=%+v", ok, d)
	}

	// #161 twitch_kick_json (Kick v2 + Twitch Helix)
	kickPayload := `{"id":1,"slug":"kick","followers_count":500000,"user":{"username":"Kick"},"livestream":{"session_title":"Featured Stream","viewer_count":1200}}`
	if d, ok := FormatWave2dMediaVideoJSONDoc("twitch_kick_json", []byte(kickPayload), nil, "https://kick.com/api/v2/channels/kick"); !ok || !strings.Contains(d.Markdown, "Featured Stream") {
		t.Fatalf("twitch_kick_json kick v2 failed: ok=%v d=%+v", ok, d)
	}
	twitchPayload := `{"data":[{"id":"12826","login":"twitch","display_name":"Twitch","description":"Official Twitch channel"}]}`
	if d, ok := FormatWave2dMediaVideoJSONDoc("twitch_kick_json", []byte(twitchPayload), nil, "https://api.twitch.tv/helix/users?login=twitch"); !ok || !strings.Contains(d.Markdown, "Twitch") {
		t.Fatalf("twitch_kick_json helix failed: ok=%v d=%+v", ok, d)
	}

	// #162 rumble_odysee_json + oEmbed error reject
	odyseePayload := `{"type":"video","title":"Channel Roundup May 2026","author_name":"Odysee","author_url":"https://odysee.com/@Odysee:8","provider_name":"Odysee"}`
	if d, ok := FormatWave2dMediaVideoJSONDoc("rumble_odysee_json", []byte(odyseePayload), nil, "https://odysee.com/@Odysee:8/channel-roundup-may-2026:e"); !ok || !strings.Contains(d.Markdown, "Channel Roundup May 2026") {
		t.Fatalf("rumble_odysee_json failed: ok=%v d=%+v", ok, d)
	}
	if _, odErr := FormatWave2dMediaVideoJSONDoc("rumble_odysee_json", []byte(`{"error":"The URL is not associated with a video claim."}`), nil, "https://odysee.com/@Odysee:8"); odErr {
		t.Fatalf("rumble_odysee_json must reject oEmbed error")
	}
}

func TestWave2dMediaVideoRSSAndHTMLModes(t *testing.T) {
	rssXML := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>NPR News</title><link>https://www.npr.org</link><item><title>Morning Edition</title><link>https://www.npr.org/2026/11/28/1</link><pubDate>Sat, 28 Nov 2026 06:00:00 +0000</pubDate><description>Top headlines.</description></item></channel></rss>`
	for _, tm := range []string{"npr_pbs_rss_xml", "medium_rss_xml", "newsletter_rss_xml", "newswire_rss_xml"} {
		d, ok := FormatWave2dMediaVideoTextDoc(tm, rssXML, nil, "https://feeds.npr.org/1001/rss.xml")
		if !ok || d == nil || !strings.Contains(d.Markdown, "Morning Edition") {
			t.Fatalf("%s failed: ok=%v d=%+v", tm, ok, d)
		}
		if _, htmlErr := FormatWave2dMediaVideoTextDoc(tm, "<html><body>403 Forbidden</body></html>", nil, "https://feeds.npr.org/1001/rss.xml"); htmlErr {
			t.Fatalf("%s must reject HTML payloads", tm)
		}
	}

	// #149 wp_vip_newspack_html must ignore WooCommerce & generic WordPress, accept Newspack
	wooHTML := `<!doctype html><html><head><title>Woo Product</title></head><body class="woocommerce"><div class="wc-block-grid">Buy widget</div></body></html>`
	if res := Wave2dMediaVideoRunHTML("wp_vip_newspack_html", wooHTML, "https://shop.example.com/product/widget", "wordpress-vip-newspack"); res != nil {
		t.Fatalf("wp_vip_newspack_html must return nil on WooCommerce pages")
	}
	genericWP := `<!doctype html><html><head><title>Plain Blog</title><meta name="generator" content="WordPress 6.6"></head><body><article><h1>Hello World</h1><p>Just a generic personal WordPress blog post.</p></article></body></html>`
	if res := Wave2dMediaVideoRunHTML("wp_vip_newspack_html", genericWP, "https://personalblog.example.com/hello-world", "wordpress-vip-newspack"); res != nil {
		t.Fatalf("wp_vip_newspack_html must return nil on generic WordPress pages")
	}
	newspackHTML := `<!doctype html><html><head><title>CalMatters Story</title><link rel="stylesheet" href="/wp-content/themes/newspack-theme/style.css"><script type="application/ld+json">{"@type":"NewsArticle","headline":"State Budget Update","author":{"name":"Staff Reporter"},"datePublished":"2026-11-27T10:00:00Z","articleBody":"Lawmakers reviewed the budget update on Friday."}</script></head><body><article><h1>State Budget Update</h1></article></body></html>`
	if res := Wave2dMediaVideoRunHTML("wp_vip_newspack_html", newspackHTML, "https://calmatters.org/politics/budget-update/", "wordpress-vip-newspack"); res == nil || !strings.Contains(res.Markdown, "State Budget Update") {
		t.Fatalf("wp_vip_newspack_html failed on Newspack page: %+v", res)
	}

	// #156 podcasts_apple_html schema:show + serialized-server-data
	appleHTML := `<!doctype html><html><head><title>The Daily</title><script id="schema:show" type="application/ld+json">{"@type":"PodcastSeries","name":"The Daily","author":{"name":"The New York Times"},"genre":"News","description":"Twenty minutes a day.","workExample":[{"name":"Episode One","datePublished":"2026-11-28","url":"https://podcasts.apple.com/us/podcast/episode-one/id1200361736"}]}</script><script id="serialized-server-data" type="application/json">[{"data":{"feedUrl":"https://feeds.simplecast.com/54nAGcIl"}}]</script></head><body><h1>The Daily</h1></body></html>`
	if res := Wave2dMediaVideoRunHTML("podcasts_apple_html", appleHTML, "https://podcasts.apple.com/us/podcast/the-daily/id1200361736", "podcasts-apple-lookup"); res == nil || !strings.Contains(res.Markdown, "https://feeds.simplecast.com/54nAGcIl") || !strings.Contains(res.Markdown, "Episode One") {
		t.Fatalf("podcasts_apple_html failed: %+v", res)
	}

	loadMediaManifest := func(slug string) *DeclarativeAdapterManifest {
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

	// #158 wistia_html login wall rejection & #148 Access Restricted rejection & #152 Cloudflare rejection
	if res := Wave2dMediaVideoRunHTML("wistia_html", `<html><head><title>Sign in to your Wistia account</title></head><body><h1>Sign in to your Wistia account</h1></body></html>`, "https://fast.wistia.com/medias/29b0fbf547", "wistia"); res != nil {
		t.Fatalf("wistia_html must reject Wistia login wall")
	}
	if _, ok := ExtractHTMLOnManifest(loadMediaManifest("gannett-usatoday-network"), `<html><head><title>Access Restricted</title></head><body><h1>Access Restricted</h1><p>We're unable to allow access.</p></body></html>`, "https://www.usatoday.com/", "", nil); ok {
		t.Fatalf("gannett-usatoday-network dsl_v2 must reject HTTP 402 Access Restricted page")
	}
	if _, ok := ExtractHTMLOnManifest(loadMediaManifest("ap-news"), `<html><head><title>Just a moment...</title></head><body><div>Checking your browser</div></body></html>`, "https://apnews.com/", "", nil); ok {
		t.Fatalf("ap-news dsl_v2 must reject Cloudflare challenge")
	}

	// #159 brightcove_html fallback + #147 brightspot_html + #154 newsletter_archives_html
	bcHTML := `<!doctype html><html><head><title>Tiger Clip</title><meta property="og:title" content="Tiger Clip"><meta property="og:description" content="Sample Brightcove player video."></head><body><video-js data-account="1752604059001" data-video-id="4093643993001"></video-js></body></html>`
	if res := Wave2dMediaVideoRunHTML("brightcove_html", bcHTML, "https://players.brightcove.net/1752604059001/default_default/index.html?videoId=4093643993001", "brightcove"); res == nil || !strings.Contains(res.Markdown, "4093643993001") {
		t.Fatalf("brightcove_html failed: %+v", res)
	}
	bsHTML := `<!doctype html><html><head><title>LA Guides</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"Los Angeles Neighborhood Guides","articleBody":"Explore neighborhoods across Los Angeles."}</script></head><body><div class="RichTextArticleBody"><p>Explore neighborhoods across Los Angeles.</p></div></body></html>`
	if res := Wave2dMediaVideoRunHTML("brightspot_html", bsHTML, "https://www.latimes.com/travel/story/2023-10-19/los-angeles-neighborhood-city-guides", "brightspot"); res == nil || !strings.Contains(res.Markdown, "Los Angeles Neighborhood Guides") {
		t.Fatalf("brightspot_html failed: %+v", res)
	}
	// #154 non-newsletter site must return nil
	if res := Wave2dMediaVideoRunHTML("newsletter_archives_html", `<!doctype html><html><head><title>Generic Store</title></head><body><article><h1>Widgets</h1><p>Buy widgets online today.</p></article></body></html>`, "https://store.example.com/about", "newsletter-archives"); res != nil {
		t.Fatalf("newsletter_archives_html must return nil on unrelated site")
	}

	// Verify JSON serialization works cleanly for all structs
	rawOut, err := json.Marshal(Wave2dMediaVideoRunHTML("npr_pbs_html", `<!doctype html><html><head><title>NPR Text Story</title></head><body><h1>NPR Text Story</h1><div class="story-text"><p>Clean text story body.</p></div></body></html>`, "https://text.npr.org/nx-s1-6037854", "npr-pbs"))
	if err != nil || !strings.Contains(string(rawOut), "Clean text story body.") {
		t.Fatalf("npr_pbs_html text.npr.org failed: err=%v out=%s", err, string(rawOut))
	}

	if res, ok := ExtractHTMLOnManifest(loadMediaManifest("gannett-usatoday-network"), `<!doctype html><html><head><title>USA TODAY</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"Transit Report","articleBody":"Winter transit report details."}</script></head><body><h1>Transit Report</h1></body></html>`, "https://www.usatoday.com/", "", nil); !ok || res == nil || !strings.Contains(res.Markdown, "Winter transit report details.") {
		t.Fatalf("gannett-usatoday-network dsl_v2 failed: ok=%v res=%+v", ok, res)
	}
	if res, ok := ExtractHTMLOnManifest(loadMediaManifest("ap-news"), `<!doctype html><html><head><title>AP News</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"AP Budget Update","articleBody":"Negotiators met Friday."}</script></head><body><div class="RichTextStoryBody"><p>Negotiators met Friday.</p></div></body></html>`, "https://apnews.com/hub/us-news", "", nil); !ok || res == nil || !strings.Contains(res.Markdown, "Negotiators met Friday.") {
		t.Fatalf("ap-news dsl_v2 failed: ok=%v res=%+v", ok, res)
	}

	// Remaining HTML modes positive & negative checks
	htmlChecks := []struct {
		mode     string
		url      string
		id       string
		html     string
		contains string
	}{
		{"nyt_html", "https://www.nytimes.com/2026/11/28/us/policy.html", "nyt-api", `<!doctype html><html><head><title>NYT Story</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"Energy Grid Plan","articleBody":"Regional transmission plan approved."}</script></head><body><h1>Energy Grid Plan</h1></body></html>`, "Regional transmission plan approved."},
		{"medium_html", "https://custom.blog.com/post", "medium", `<!doctype html><html><head><title>Custom Medium</title><meta property="al:ios:app_name" content="Medium"><script type="application/ld+json">{"@type":"BlogPosting","headline":"Engineering Post","articleBody":"Scaling systems cleanly."}</script></head><body><article><h1>Engineering Post</h1></article></body></html>`, "Scaling systems cleanly."},
		{"newsletter_archives_html", "https://buttondown.com/hillelwayne/archive/example/", "newsletter-archives", `<!doctype html><html><head><title>Newsletter Issue</title><meta name="generator" content="Buttondown"></head><body><article><h1>Newsletter Issue</h1><p>Deep dive on formal methods.</p></article></body></html>`, "Deep dive on formal methods."},
		{"newswire_html", "https://www.prnewswire.com/news-releases/sample.html", "newswire-pack", `<!doctype html><html><head><title>Press Release</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"Grid Alliance Expansion","articleBody":"New capacity announced."}</script></head><body><section class="release-body"><p>New capacity announced.</p></section></body></html>`, "New capacity announced."},
		{"vimeo_html", "https://vimeo.com/76979871", "vimeo", `<!doctype html><html><head><title>Vimeo Video</title><script type="application/ld+json">{"@type":"VideoObject","name":"Vimeo Player Clip","description":"Smooth playback demo."}</script></head><body><h1>Vimeo Player Clip</h1></body></html>`, "Smooth playback demo."},
		{"wistia_html", "https://wistia.com/learn/production/what-is-a-video-podcast", "wistia", `<!doctype html><html><head><title>Video Podcast Guide</title></head><body><article><h1>Video Podcast Guide</h1><p>Studio lighting and audio basics.</p></article></body></html>`, "Studio lighting and audio basics."},
		{"jwplayer_html", "https://cdn.jwplayer.com/previews/1b02B03R", "jwplayer", `<!doctype html><html><head><title>JW Sample</title><meta property="og:title" content="JW Sample"><meta property="og:description" content="HLS playback demo."></head><body></body></html>`, "HLS playback demo."},
		{"twitch_kick_html", "https://www.twitch.tv/twitch", "twitch-kick", `<!doctype html><html><head><title>Twitch</title><meta property="og:title" content="Twitch"><meta property="og:description" content="Official Twitch channel stream."></head><body></body></html>`, "Official Twitch channel stream."},
		{"rumble_odysee_html", "https://odysee.com/@Odysee:8", "rumble-odysee", `<!doctype html><html><head><title>Odysee Channel</title><script type="application/ld+json">{"@type":"VideoObject","name":"Odysee Channel Roundup","description":"Monthly creator roundup."}</script></head><body></body></html>`, "Monthly creator roundup."},
	}
	for _, tc := range htmlChecks {
		res := Wave2dMediaVideoRunHTML(tc.mode, tc.html, tc.url, tc.id)
		if res == nil || !strings.Contains(res.Markdown, tc.contains) {
			t.Fatalf("%s failed: got %+v", tc.mode, res)
		}
	}
	if res := Wave2dMediaVideoRunHTML("medium_html", `<!doctype html><html><head><title>Unrelated</title></head><body><article><h1>Unrelated Blog</h1><p>No medium markers.</p></article></body></html>`, "https://unrelated.example.com/post", "medium"); res != nil {
		t.Fatalf("medium_html must return nil on unrelated domain without Medium markers")
	}
	if res := Wave2dMediaVideoRunHTML("twitch_kick_html", `<!doctype html><html><head><title>Twitch</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`, "https://www.twitch.tv/twitch", "twitch-kick"); res != nil {
		t.Fatalf("twitch_kick_html must reject empty SPA shell")
	}
	if res := Wave2dMediaVideoRunHTML("rumble_odysee_html", `<!doctype html><html><head><title>Attention Required! | Cloudflare</title></head><body><div>Cloudflare check</div></body></html>`, "https://rumble.com/", "rumble-odysee"); res != nil {
		t.Fatalf("rumble_odysee_html must reject Cloudflare challenge")
	}
}

func TestWave2dMediumNoRouteCollisionAndPerfFixes(t *testing.T) {
	// 1. Non-Medium pages with outbound https://medium.com/... hyperlinks, data-post-id, or miro.medium.com images
	// must NOT match medium_html.
	calMattersLikeHTML := `<!doctype html><html><head>
		<title>California News Story</title>
		<script type="importmap">{"imports":{"jetpack-woocommerce-stats-pkg":"https://calmatters.org/wp-content/plugins/jetpack/stats.js"}}</script>
		<link rel="stylesheet" href="/wp-content/themes/newspack-theme/style.css">
		<script type="application/ld+json">{"@type":"NewsArticle","headline":"California Civic Funding Report","author":{"name":"Staff"},"datePublished":"2026-11-27T10:00:00Z","articleBody":"Foundations increased local journalism grants across California counties this quarter to expand statewide civic reporting."}</script>
	</head><body>
		<article data-post-id="516249"><h1>California Civic Funding Report</h1><p>Foundations increased local journalism grants.</p></article>
		<footer><a href="https://medium.com/@calmatters">Follow us on Medium</a><img src="https://miro.medium.com/v2/resize:fit:600/promo.png" alt="promo"></footer>
	</body></html>`

	if res := Wave2dMediaVideoRunHTML("medium_html", calMattersLikeHTML, "https://calmatters.org/commentary/2026/11/test/", "medium"); res != nil {
		t.Fatalf("medium_html must NOT match non-Medium pages linking to medium.com/, got: %+v", res)
	}
	if res := Wave2dMediaVideoRunHTML("wp_vip_newspack_html", calMattersLikeHTML, "https://calmatters.org/commentary/2026/11/test/", "wordpress-vip-newspack"); res == nil || res.ExtractorID != "wordpress-vip-newspack" {
		t.Fatalf("wp_vip_newspack_html must match CalMatters even with jetpack-woocommerce-stats-pkg importmap, got: %+v", res)
	}
	fullCal, okCal := ApplyDeclarativeHTMLExtractor(calMattersLikeHTML, "https://calmatters.org/commentary/2026/11/test/", "", nil)
	if !okCal || fullCal == nil || fullCal.ExtractorID != "wordpress-vip-newspack" {
		t.Fatalf("ApplyDeclarativeHTMLExtractor(calmatters) got %+v (ok=%v), want wordpress-vip-newspack", fullCal, okCal)
	}

	nonMediumPages := []struct {
		name string
		url  string
		html string
	}{
		{
			"ebike_state_laws",
			"https://peopleforbikes.org/state-ebike-laws/",
			`<!doctype html><html><head><title>California E-Bike Laws</title></head><body><main><h1>State Laws</h1><p>See our summary on <a href="https://medium.com/@ebike/laws">Medium</a>.</p></main></body></html>`,
		},
		{
			"xenforo_thread",
			"https://forums.electricbikereview.com/threads/battery-care.9912/",
			`<!doctype html><html><head><title>Battery Care</title></head><body><article data-post-id="9912"><p>Post linking to <a href="https://medium.com/post-123">guide</a>.</p></article></body></html>`,
		},
		{
			"generic_meta_medium",
			"https://example.org/steaks",
			`<!doctype html><html><head><title>Steak Guide</title><meta name="doneness" content="medium"></head><body><article><p>Cooking temperatures.</p></article></body></html>`,
		},
	}
	for _, tc := range nonMediumPages {
		if res := Wave2dMediaVideoRunHTML("medium_html", tc.html, tc.url, "medium"); res != nil {
			t.Fatalf("%s must NOT match medium_html, got: %+v", tc.name, res)
		}
	}

	// Custom-domain Medium blog with reversed attribute order MUST still match.
	customMediumReversed := `<!doctype html><html><head><title>Custom Medium</title><meta content="Medium" property="al:ios:app_name"><script type="application/ld+json">{"@type":"BlogPosting","headline":"Distributed Queues","articleBody":"Designing bounded work queues with clear backpressure guarantees."}</script></head><body><article><h1>Distributed Queues</h1></article></body></html>`
	if res := Wave2dMediaVideoRunHTML("medium_html", customMediumReversed, "https://eng.customblog.example/queues", "medium"); res == nil || res.ExtractorID != "medium" {
		t.Fatalf("custom Medium domain with reversed al:ios:app_name must match medium_html, got: %+v", res)
	}

	// 2. wave2dFormatFeedXML preserves accurate Total count beyond 25 items while capping Records at 25.
	var itemsBuf strings.Builder
	for i := 1; i <= 35; i++ {
		fmt.Fprintf(&itemsBuf, "<item><title>Post %d</title><link>https://newsletter.example.com/p/%d</link><description><![CDATA[<p>Summary <b>%d</b> body.</p>]]></description></item>", i, i, i)
	}
	largeRSS := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Big Feed</title><link>https://newsletter.example.com/</link>` + itemsBuf.String() + `</channel></rss>`
	feedDoc, okFeed := FormatWave2dMediaVideoTextDoc("newsletter_rss_xml", largeRSS, nil, "https://newsletter.example.com/rss")
	if !okFeed || feedDoc == nil || len(feedDoc.Records) != 25 || feedDoc.Total == nil || *feedDoc.Total != 35 || feedDoc.Truncated == nil || !*feedDoc.Truncated {
		t.Fatalf("large RSS feed cap/total mismatch: ok=%v doc=%+v", okFeed, feedDoc)
	}

	// 3. Large serialized-server-data Apple Podcasts page extracts feedUrl cleanly via linear scan.
	largeAppleHTML := `<!doctype html><html><head><title>Show</title>` +
		`<script id=schema:show type="application/ld+json">{"@type":"PodcastSeries","name":"Tech Show","author":{"name":"Host Org"},"description":"Weekly engineering conversations."}</script>` +
		`<script id="serialized-server-data" type="application/json">[{"blob":"` + strings.Repeat("x", 250000) + `","data":{"feedUrl":"https://feeds.example.org/tech-show.xml"}}]</script>` +
		`</head><body><h1>Tech Show</h1></body></html>`
	podRes := Wave2dMediaVideoRunHTML("podcasts_apple_html", largeAppleHTML, "https://podcasts.apple.com/us/podcast/tech-show/id999", "podcasts-apple-lookup")
	if podRes == nil || podRes.Title != "Tech Show" || !strings.Contains(podRes.Markdown, "https://feeds.example.org/tech-show.xml") {
		t.Fatalf("large Apple Podcasts linear extraction failed: %+v", podRes)
	}
}
