package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWave3CommunityHTMLModesPositiveAndNegative(t *testing.T) {
	// 1. #242 chambermaster-growthzone (via Round2RunHTML chambermaster_html)
	cmHTML := `<!doctype html><html><head><title>Business Directory Search | Brownstown Chamber</title><meta property="og:site_name" content="Brownstown Chamber of Commerce"></head><body><h1>Business Directory Search</h1><div class="mn-content"><div class="mn-module-content"><div class="mn-listing"><a href="/list/member/main-street-bakery-101">Main Street Bakery</a><p>Artisan sourdough and pastries in downtown Brownstown.</p></div><div class="mn-event"><a href="/events/details/chamber-mixer-42">Monthly Chamber Networking Mixer</a></div></div></div></body></html>`
	cmRes := ApplyAdapterDSLV2HTML("chambermaster-growthzone", cmHTML, "https://www.brownstownchamber.org/list/")
	if cmRes == nil || cmRes.ExtractorID != "chambermaster-growthzone" {
		t.Fatalf("chambermaster positive failed: %+v", cmRes)
	}
	if !strings.Contains(cmRes.Markdown, "Main Street Bakery") || !strings.Contains(cmRes.Markdown, "Monthly Chamber Networking Mixer") {
		t.Fatalf("chambermaster missing expected items:\n%s", cmRes.Markdown)
	}
	cmEmpty := `<!doctype html><html><head><title>Directory</title></head><body><div class="mn-content"></div></body></html>`
	if got := ApplyAdapterDSLV2HTML("chambermaster-growthzone", cmEmpty, "https://www.brownstownchamber.org/list/"); got != nil {
		t.Fatalf("chambermaster empty mn-content must return nil, got %+v", got)
	}
	if got := ApplyAdapterDSLV2HTML("chambermaster-growthzone", cmHTML, "https://example.chambermaster.com/login"); got != nil {
		t.Fatalf("chambermaster /login must return nil")
	}

	// 2. #243 wild-apricot (skips "Wrong document context!" first h1, rejects /sys/login & WaGadgetLoginButton-only shell)
	waHTML := `<!doctype html><html><head><title>North Dakota Society of Health-System Pharmacists - Dakota Night</title><meta property="og:site_name" content="NDSHP"></head><body><div class="WaGadgetLoginButton"><a href="/sys/login">Log in</a></div><h1>Wrong document context!</h1><h1>Dakota Night ASHP Mid-Year Clinical Meeting</h1><div class="WaGadgetEvents WaGadgetEventsStateDetails" id="idEvent6925405"><p>Annual clinical networking reception for North Dakota pharmacists and pharmacy residents.</p><a href="/event-6925405">Event Details</a></div></body></html>`
	waRes := Wave3CommunityRunHTML("wild_apricot_html", waHTML, "https://www.ndshp.org/event-6925405", "")
	if waRes == nil || waRes.ExtractorID != "wild-apricot" {
		t.Fatalf("wild-apricot positive failed: %+v", waRes)
	}
	if strings.Contains(waRes.Title, "Wrong document context") || !strings.Contains(waRes.Title, "Dakota Night ASHP Mid-Year Clinical Meeting") {
		t.Fatalf("wild-apricot must skip Wrong document context h1, got title=%q", waRes.Title)
	}
	waGated := `<!doctype html><html><head><title>Members Only</title></head><body><div class="WaGadgetLoginButton"><form action="/sys/login"><input type="password" name="password"/></form><p>Members only content. Log in to continue.</p></div></body></html>`
	if got := Wave3CommunityRunHTML("wild_apricot_html", waGated, "https://members.mbbi.org/private", ""); got != nil {
		t.Fatalf("wild-apricot WaGadgetLoginButton-only shell must return nil, got %+v", got)
	}
	if got := Wave3CommunityRunHTML("wild_apricot_html", waHTML, "https://www.ndshp.org/sys/login", ""); got != nil {
		t.Fatalf("wild-apricot /sys/login must return nil")
	}

	// 3. #244 association-ams-pack (Novi AMS + MemberClicks/Personify)
	noviHTML := `<!doctype html><html><head><title>Events - Austin Apartment Association</title><link rel="stylesheet" href="/novi-core-assets/site.css"></head><body><h1>Events</h1><div class="novi-content-wrapper"><div class="event-list-container"><a href="/events/2026-annual-trade-show">2026 Annual Trade Show &amp; Expo</a><p>Connect with multifamily property managers and suppliers across Central Texas.</p></div></div></body></html>`
	noviRes := Wave3CommunityRunHTML("association_ams_html", noviHTML, "https://www.austinaptassoc.com/events", "")
	if noviRes == nil || noviRes.ExtractorID != "association-ams-pack" || !strings.Contains(noviRes.Markdown, "Novi AMS") || !strings.Contains(noviRes.Markdown, "2026 Annual Trade Show") {
		t.Fatalf("novi AMS positive failed: %+v", noviRes)
	}
	mcHTML := `<!doctype html><html><head><title>Events | Arlington Chamber of Commerce</title></head><body><div class="wc-EventCalendarSmallBox"><a href="/external/wcpages/v12/event-detail.aspx?id=55">Chamber Breakfast Roundtable</a><p>Monthly civic and business leadership briefing at Arlington Chamber headquarters.</p></div></body></html>`
	mcRes := Wave3CommunityRunHTML("association_ams_html", mcHTML, "https://web.arlingtonchamber.org/events", "")
	if mcRes == nil || mcRes.ExtractorID != "association-ams-pack" || !strings.Contains(mcRes.Markdown, "MemberClicks / Personify") || !strings.Contains(mcRes.Markdown, "Chamber Breakfast Roundtable") {
		t.Fatalf("memberclicks positive failed: %+v", mcRes)
	}

	loadCommManifest := func(slug string) *DeclarativeAdapterManifest {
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

	// 4. #245 runsignup HTML SportsEvent JSON-LD (migrated to dsl_v2)
	rsHTML := `<!doctype html><html><head><title>Bacon &amp; Bubbles 5K</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"SportsEvent","name":"Bacon & Bubbles 5K or 1 Mile","startDate":"2027-06-12T09:00:00-04:00","location":{"@type":"Place","name":"DoubleTree by Hilton","address":{"@type":"PostalAddress","addressLocality":"Port Huron","addressRegion":"MI","postalCode":"48060"}},"description":"Annual 5K run and 1 mile walk fundraiser along the St. Clair River."}</script></head><body><h1>Bacon &amp; Bubbles 5K</h1></body></html>`
	rsRes, okRS := ExtractHTMLOnManifest(loadCommManifest("runsignup"), rsHTML, "https://runsignup.com/Race/MI/PortHuron/BaconandBubbles5k1Mile", "", nil)
	if !okRS || rsRes == nil || rsRes.ExtractorID != "runsignup" || !strings.Contains(rsRes.Markdown, "2027-06-12") || !strings.Contains(rsRes.Markdown, "Port Huron, MI, 48060") {
		t.Fatalf("runsignup dsl_v2 HTML positive failed: ok=%v res=%+v", okRS, rsRes)
	}

	// 5. #246 bikereg-usacycling Sport80 Inertia FindEventsPage & ResultsPage + CF rejection
	s80EventsHTML := `<!doctype html><html><head><title>Events</title></head><body><div id="app" data-page="{&quot;component&quot;:&quot;Public/EventLocator/FindEventsPage&quot;,&quot;props&quot;:{&quot;_shared&quot;:{&quot;subdomain_data&quot;:{&quot;name&quot;:&quot;USA Cycling&quot;}},&quot;title&quot;:&quot;Events&quot;,&quot;result_count&quot;:56,&quot;events&quot;:[{&quot;id&quot;:&quot;15104&quot;,&quot;name&quot;:&quot;Sunshine State Criterium Series&quot;,&quot;date&quot;:{&quot;day&quot;:&quot;22&quot;,&quot;month&quot;:&quot;Feb&quot;,&quot;year&quot;:&quot;2026&quot;},&quot;location&quot;:&quot;Hypoluxo, Florida, 33462&quot;,&quot;full_details_url&quot;:&quot;https://usacycling.sport80.com/pub/e_locator/events/view/15104&quot;}]}}"></div></body></html>`
	s80EvRes := Wave3CommunityRunHTML("bikereg_usacycling_html", s80EventsHTML, "https://usacycling.sport80.com/pub/e_locator/events/find?from_date=today", "")
	if s80EvRes == nil || s80EvRes.ExtractorID != "bikereg-usacycling" || !strings.Contains(s80EvRes.Markdown, "Sunshine State Criterium Series") || !strings.Contains(s80EvRes.Markdown, "USA Cycling") {
		t.Fatalf("sport80 FindEventsPage failed: %+v", s80EvRes)
	}
	s80ResultsHTML := `<!doctype html><html><head><title>Results</title></head><body><div id="app" data-page="{&quot;component&quot;:&quot;Public/ResultsAndRankings/ResultsPage&quot;,&quot;props&quot;:{&quot;_shared&quot;:{&quot;subdomain_data&quot;:{&quot;name&quot;:&quot;USA Cycling&quot;}},&quot;title&quot;:&quot;Results&quot;,&quot;results_page&quot;:{&quot;results_heading&quot;:&quot;USA Cycling Results&quot;,&quot;results_and_rankings_overview_text&quot;:&quot;&lt;p&gt;Search sanctioned cycling race results and rider rankings.&lt;/p&gt;&quot;}}}"></div></body></html>`
	s80ResRes := Wave3CommunityRunHTML("bikereg_usacycling_html", s80ResultsHTML, "https://usacycling.sport80.com/pub/results", "")
	if s80ResRes == nil || s80ResRes.ExtractorID != "bikereg-usacycling" || !strings.Contains(s80ResRes.Markdown, "USA Cycling Results") {
		t.Fatalf("sport80 ResultsPage failed: %+v", s80ResRes)
	}
	cfHTML := `<!doctype html><html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`
	if got := Wave3CommunityRunHTML("bikereg_usacycling_html", cfHTML, "https://www.bikereg.com/", ""); got != nil {
		t.Fatalf("bikereg CF challenge must return nil, got %+v", got)
	}

	// 6. #247 race-results-pack (active.com Event JSON-LD + strict CSR shell rejection, migrated to dsl_v2)
	rrManifest := loadCommManifest("race-results-pack")
	activeHTML := `<!doctype html><html><head><title>9th Annual Homewood Holiday 5k</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Event","name":"9th Annual Homewood Holiday 5k - Baltimore, MD December 06, 2026","url":"https://www.active.com/baltimore-md/running/distance-running-races/9th-annual-homewood-holiday-5k-2026","startDate":"2026-12-06T09:15:00-05:00","location":{"@type":"Place","name":"Johns Hopkins Homewood Field","address":{"@type":"PostalAddress","streetAddress":"111 W. University Parkway","addressLocality":"Baltimore","addressRegion":"MD","postalCode":"21210"}},"description":"Festive holiday 5k race through Baltimore."}</script></head><body><h1>9th Annual Homewood Holiday 5k</h1></body></html>`
	rrRes, okRR := ExtractHTMLOnManifest(rrManifest, activeHTML, "https://www.active.com/baltimore-md/running/distance-running-races/9th-annual-homewood-holiday-5k-2026", "", nil)
	if !okRR || rrRes == nil || rrRes.ExtractorID != "race-results-pack" || !strings.Contains(rrRes.Markdown, "Homewood Holiday 5k") || !strings.Contains(rrRes.Markdown, "2026-12-06") {
		t.Fatalf("race-results-pack positive failed: ok=%v res=%+v", okRR, rrRes)
	}
	athlinksCSR := `<!doctype html><html lang="en"><head><meta name="fragment" content="!"/><title>Athlinks</title><script>isNotPrerender=!1</script></head><body><div id="root"></div></body></html>`
	if got, okNeg := ExtractHTMLOnManifest(rrManifest, athlinksCSR, "https://www.athlinks.com/event/382820", "", nil); okNeg || got != nil {
		t.Fatalf("race-results-pack must strictly reject Athlinks CSR shell, got %+v", got)
	}

	// 7. #248 lemmy HTML fallback + non-Lemmy prefilter
	lemmyHTML := `<!doctype html><html><head><title>Memes - lemmy.ml</title><meta property="og:site_name" content="lemmy.ml"><meta name="description" content="Federated link aggregator post on lemmy-ui"></head><body><h1>Open Source Weekend Thread</h1><main><p>Share the open source projects you have been testing this week across the Fediverse.</p></main><script>window.isoData={};</script></body></html>`
	lemRes := Wave3CommunityRunHTML("lemmy_html", lemmyHTML, "https://lemmy.ml/post/55819348", "")
	if lemRes == nil || lemRes.ExtractorID != "lemmy" || !strings.Contains(lemRes.Markdown, "Open Source Weekend Thread") {
		t.Fatalf("lemmy_html positive failed: %+v", lemRes)
	}
	nonLemmyBlog := `<!doctype html><html><head><title>Rock History</title></head><body><p>A tribute article about Lemmy Kilmister and classic rock albums.</p></body></html>`
	if got := Wave3CommunityRunHTML("lemmy_html", nonLemmyBlog, "https://blog.example.org/rock", ""); got != nil {
		t.Fatalf("lemmy_html must not match unrelated blog mentioning lemmy")
	}

	// 8. #249 peertube HTML fallback (migrated to dsl_v2)
	ptHTML := `<!doctype html><html><head><title>Blender Today LIVE #294 - PeerTube</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"VideoObject","name":"PAINT features + Bye 2026 - Blender Today LIVE #294","description":"Weekly Blender community livestream from Amsterdam.","duration":"PT45M12S","uploadDate":"2026-11-25","author":{"@type":"Person","name":"Pablo Vazquez"},"embedUrl":"https://video.blender.org/videos/embed/eb2c8482-d8aa-4e21-893f-868d1df60869"}</script></head><body><h1>Blender Today LIVE #294</h1></body></html>`
	ptRes, okPT := ExtractHTMLOnManifest(loadCommManifest("peertube"), ptHTML, "https://video.blender.org/w/v3kudnbEWnLVG5Fzormny6", "", nil)
	if !okPT || ptRes == nil || ptRes.ExtractorID != "peertube" || !strings.Contains(ptRes.Markdown, "Pablo Vazquez") {
		t.Fatalf("peertube dsl_v2 positive failed: ok=%v res=%+v", okPT, ptRes)
	}

	// 9. #250 fediverse-pack Mbin/Kbin SSR HTML + Anubis PoW + Misskey CSR rejection
	mbinHTML := `<!doctype html><html><head><title>Federated Thread | kbin.earth</title><meta property="og:site_name" content="kbin.earth"></head><body><h1>Open Web Standards Update</h1><div class="page-entry-single"><div class="entry--single"><div class="magazine-inline">news@lemmy.world</div><p>New W3C working draft improves interoperable ActivityPub discovery across community servers.</p></div><div class="comments-tree"><div class="entry-comment">Great progress for federated threads!</div></div></div></body></html>`
	mbRes := Wave3CommunityRunHTML("fediverse_pack_html", mbinHTML, "https://kbin.earth/m/news@lemmy.world/t/3423982", "")
	if mbRes == nil || mbRes.ExtractorID != "fediverse-pack" || !strings.Contains(mbRes.Markdown, "Great progress for federated threads") {
		t.Fatalf("fediverse_pack_html positive failed: %+v", mbRes)
	}
	anubisHTML := `<!doctype html><html lang="en"><head><title>Making sure you&#39;re not a bot!</title><link rel="stylesheet" href="/.within.website/x/xess/xess.min.css"><script id="anubis_version" type="application/json">"v1.27.0"</script></head><body><p>Making sure you&#39;re not a bot!</p></body></html>`
	if got := Wave3CommunityRunHTML("fediverse_pack_html", anubisHTML, "https://gehirneimer.de/", ""); got != nil {
		t.Fatalf("fediverse_pack_html must reject Anubis PoW, got %+v", got)
	}
	misskeyShell := `<!doctype html><html><head><meta name="application-name" content="Misskey"><title>Misskey</title></head><body><div id="misskey_app"></div></body></html>`
	if got := Wave3CommunityRunHTML("fediverse_pack_html", misskeyShell, "https://misskey.io/notes/au4n1wud00cl0t3s", ""); got != nil {
		t.Fatalf("fediverse_pack_html must reject Misskey empty CSR shell")
	}
}

func TestWave3CommunityJSONModes(t *testing.T) {
	// 1. runsignup_json (single race + list + error rejection)
	rsJSON := `{"race":{"race_id":68640,"name":"Bacon & Bubbles 5K or 1 Mile","url":"https://runsignup.com/Race/MI/PortHuron/BaconandBubbles5k1Mile","last_date":"06/13/2026","next_date":"06/12/2027","is_registration_open":"F","address":{"city":"Port Huron","state":"MI","zipcode":"48060"},"description":"<p>Family-friendly fun run along the St. Clair River.</p>","events":[{"event_id":1,"name":"5K Run","distance":"5K","start_time":"06/12/2027 09:00"}]}}`
	rsDoc, ok := FormatWave3CommunityJSONDoc("runsignup_json", []byte(rsJSON), nil, "https://runsignup.com/Rest/race/68640?format=json")
	if !ok || rsDoc == nil || !strings.Contains(rsDoc.Markdown, "2027-06-12") || !strings.Contains(rsDoc.Markdown, "5K Run") {
		t.Fatalf("runsignup_json single failed: ok=%v doc=%+v", ok, rsDoc)
	}
	if _, okErr := FormatWave3CommunityJSONDoc("runsignup_json", []byte(`{"error":{"error_code":404,"error_msg":"Invalid race ID"}}`), nil, "https://runsignup.com/Rest/race/0?format=json"); okErr {
		t.Fatalf("runsignup_json must reject error response")
	}

	// 2. bikereg_json (ASP.NET /Date(1795755600000-0500)/ timestamp parsing)
	brJSON := `{"CompletionTime":0,"MatchingEvents":[{"EventId":77778,"EventName":"Hush Money Gravel Classic","EventUrl":"https://www.bikereg.com/hush-money","EventAddress":"414 N Mary St","EventCity":"Lancaster","EventState":"PA","EventDate":"/Date(1795755600000-0500)/","Categories":[{"CategoryID":980084,"CategoryName":"Both Distances - Open","Distance":"55 miles","EntryFee":25.0,"StartTime":"10:00:00","CategoryDates":["/Date(1795755600000-0500)/"]}]}]}`
	brDoc, ok := FormatWave3CommunityJSONDoc("bikereg_json", []byte(brJSON), nil, "https://www.bikereg.com/api/search?name=Hush%20Money")
	if !ok || brDoc == nil || !strings.Contains(brDoc.Markdown, "Hush Money Gravel Classic") || !strings.Contains(brDoc.Markdown, "2026-11-27") || !strings.Contains(brDoc.Markdown, "$25.00") {
		t.Fatalf("bikereg_json failed: ok=%v doc=%+v", ok, brDoc)
	}
	if _, okEmpty := FormatWave3CommunityJSONDoc("bikereg_json", []byte(`{"CompletionTime":0,"MatchingEvents":[]}`), nil, "https://www.bikereg.com/api/search?name=none"); okEmpty {
		t.Fatalf("bikereg_json must reject empty MatchingEvents")
	}

	// 3. lemmy_json (post_view + community_view + comments + error)
	lemPostJSON := `{"post_view":{"post":{"id":54926010,"name":"Lost Art","url":"https://example.org/art.webp","body":"Source link inside body.","published":"2026-11-27T19:02:23.319418Z"},"creator":{"name":"Gormadt","display_name":"Gormadt"},"community":{"name":"comics"},"counts":{"score":142,"comments":19}}}`
	lemDoc, ok := FormatWave3CommunityJSONDoc("lemmy_json", []byte(lemPostJSON), nil, "https://lemmy.world/api/v3/post?id=54926010")
	if !ok || lemDoc == nil || !strings.Contains(lemDoc.Markdown, "Lost Art") || !strings.Contains(lemDoc.Markdown, "!comics") {
		t.Fatalf("lemmy_json post_view failed: ok=%v doc=%+v", ok, lemDoc)
	}
	lemCommJSON := `{"community_view":{"community":{"id":1381,"name":"memes","title":"Memes Community","description":"Community rules and weekly threads."},"counts":{"subscribers":42000,"posts":9100}}}`
	if commDoc, okC := FormatWave3CommunityJSONDoc("lemmy_json", []byte(lemCommJSON), nil, "https://lemmy.world/api/v3/community?name=memes"); !okC || !strings.Contains(commDoc.Markdown, "42000") {
		t.Fatalf("lemmy_json community_view failed: ok=%v doc=%+v", okC, commDoc)
	}
	if _, okErr := FormatWave3CommunityJSONDoc("lemmy_json", []byte(`{"error":"couldnt_find_post"}`), nil, "https://lemmy.world/api/v3/post?id=0"); okErr {
		t.Fatalf("lemmy_json must reject error")
	}

	// 4. peertube dsl:2 (video + captions)
	ptRaw, errPT := os.ReadFile(resolveManifestPath("peertube"))
	if errPT != nil {
		t.Fatalf("read peertube.yaml: %v", errPT)
	}
	ptManifest, errPTM := ParseDeclarativeYAMLManifest(ptRaw)
	if errPTM != nil {
		t.Fatalf("parse peertube.yaml: %v", errPTM)
	}
	ptJSON := `{"id":59309,"uuid":"eb2c8482-d8aa-4e21-893f-868d1df60869","shortUUID":"v3kudnbEWnLVG5Fzormny6","url":"https://video.blender.org/videos/watch/eb2c8482-d8aa-4e21-893f-868d1df60869","name":"PAINT features + Bye 2026 - Blender Today LIVE #294","description":"Weekly Blender development show.","duration":2712,"views":4210,"likes":315,"publishedAt":"2026-11-25T16:00:00.000Z","channel":{"displayName":"Blender Today"},"category":{"label":"Science & Technology"},"licence":{"label":"CC-BY"}}`
	ptURL := "https://video.blender.org/api/v1/videos/v3kudnbEWnLVG5Fzormny6"
	ptDoc, ok := FormatTwinOnManifest(ptManifest, ptURL, ptJSON, ptURL)
	if !ok || ptDoc == nil || !strings.Contains(ptDoc.Markdown, "Blender Today") || !strings.Contains(ptDoc.Markdown, "CC-BY") {
		t.Fatalf("peertube dsl:2 failed: ok=%v doc=%+v", ok, ptDoc)
	}
	ptCapJSON := `{"total":1,"data":[{"language":{"id":"en","label":"English"},"captionPath":"/lazy-static/video-captions/abc.vtt"}]}`
	ptCapURL := "https://video.blender.org/api/v1/videos/v3kudnbEWnLVG5Fzormny6/captions"
	if capDoc, okCap := FormatTwinOnManifest(ptManifest, ptCapURL, ptCapJSON, ptCapURL); !okCap || !strings.Contains(capDoc.Markdown, "English") {
		t.Fatalf("peertube dsl:2 captions failed: ok=%v doc=%+v", okCap, capDoc)
	}
	if _, okEmptyCap := FormatTwinOnManifest(ptManifest, ptCapURL, `{"total":0,"data":[]}`, ptCapURL); okEmptyCap {
		t.Fatalf("peertube dsl:2 empty captions must return false")
	}

	// 5. fediverse_pack_json (Misskey note + ActivityPub Page)
	mkJSON := `{"id":"au4n1wud00cl0t3s","createdAt":"2026-11-29T00:01:36.133Z","user":{"name":"Test User","username":"testuser","host":null},"text":"Hello from Misskey fediverse note!","visibility":"public","reactionCount":15}`
	mkDoc, ok := FormatWave3CommunityJSONDoc("fediverse_pack_json", []byte(mkJSON), map[string]string{"host": "misskey.io"}, "https://misskey.io/notes/au4n1wud00cl0t3s")
	if !ok || mkDoc == nil || !strings.Contains(mkDoc.Markdown, "@testuser@misskey.io") || !strings.Contains(mkDoc.Markdown, "Hello from Misskey fediverse note!") {
		t.Fatalf("fediverse_pack_json Misskey failed: ok=%v doc=%+v", ok, mkDoc)
	}
	apJSON := `{"@context":"https://www.w3.org/ns/activitystreams","type":"Page","id":"https://kbin.earth/m/tech/t/123","attributedTo":"https://kbin.earth/u/alice","audience":"https://kbin.earth/m/tech","name":"Federated Thread Title","content":"<p>Discussion on open standards.</p>","published":"2026-11-28T23:18:30Z"}`
	if apDoc, okAP := FormatWave3CommunityJSONDoc("fediverse_pack_json", []byte(apJSON), nil, "https://kbin.earth/m/tech/t/123"); !okAP || !strings.Contains(apDoc.Markdown, "Federated Thread Title") {
		t.Fatalf("fediverse_pack_json ActivityPub failed: ok=%v doc=%+v", okAP, apDoc)
	}
	if encoded, okEnc := FormatWave3CommunityJSONMode("fediverse_pack_json", []byte(mkJSON), nil, "https://misskey.io/notes/au4n1wud00cl0t3s"); !okEnc || !json.Valid([]byte(encoded)) {
		t.Fatalf("FormatWave3CommunityJSONMode failed")
	}
}

func TestWave3CommunityNegativeShellsAndPerfBudget(t *testing.T) {
	modes := []string{
		"wild_apricot_html",
		"association_ams_html",
		"bikereg_usacycling_html",
		"lemmy_html",
		"fediverse_pack_html",
	}
	negShells := []struct {
		name string
		url  string
		html string
	}{
		{"404", "https://example.org/item", `<html><head><title>404 - Page Not Found</title></head><body><h1>Not Found</h1></body></html>`},
		{"error-redirect", "https://example.org/error", `<html><head><title>Portal</title></head><body><div class="mn-content">Error</div></body></html>`},
		{"maintenance", "https://example.org/events", `<html><head><title>503 Service Unavailable</title></head><body><p>Site is down for maintenance. Please check back soon.</p></body></html>`},
		{"empty-spa", "https://example.org/app", `<html><head><title>Loading...</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`},
		{"anubis-pow", "https://example.org/thread", `<html><head><title>Making sure you&#39;re not a bot!</title><script id="anubis_version" type="application/json">"v1.27"</script></head><body><p>Making sure you&#39;re not a bot!</p></body></html>`},
	}
	for _, m := range modes {
		for _, ns := range negShells {
			if res := Wave3CommunityRunHTML(m, ns.html, ns.url, ""); res != nil {
				t.Fatalf("mode %s negative %s returned non-nil: %+v", m, ns.name, res)
			}
		}
	}

	// Prefilter hot-path latency check (< 75ms across all 9 modes on 250KB unrelated HTML)
	bigUnrelated := "<!doctype html><html><head><title>News</title></head><body>" + strings.Repeat("<p>Community garden notes and local updates.</p>", 4500) + "</body></html>"
	start := time.Now()
	for _, m := range modes {
		if res := Wave3CommunityRunHTML(m, bigUnrelated, "https://unrelated.example.org/news", ""); res != nil {
			t.Fatalf("mode %s unexpectedly matched unrelated HTML", m)
		}
	}
	if elapsed := time.Since(start); elapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("all 9 modes prefilter scan exceeded 75ms budget: %v", elapsed)
	}
}

func TestWave3CommunityNonHijackAndASPNetDateBounds(t *testing.T) {
	// Finding 4: association-ams-pack MUST NOT hijack prose containing "personify"
	personifyHTML := `<!doctype html><html><head><title>Literary Devices</title></head><body><article><h1>Personification</h1><p>Poets often personify nature to convey human emotion in verse.</p><ul><li>Metaphor</li><li>Simile</li></ul></article></body></html>`
	if got := Wave3CommunityRunHTML("association_ams_html", personifyHTML, "https://lit.example.org/devices", ""); got != nil {
		t.Fatalf("association-ams-pack hijacked unrelated page containing 'personify': %+v", got)
	}

	// Finding 5: chambermaster-growthzone MUST NOT hijack "tar-gz-" / "gz-" in generic class/url
	gzHTML := `<!doctype html><html><head><title>Archive Tools</title></head><body><div class="tar-gz-box"><p>Download compressed archive packages safely.</p><ul><li>tar.gz format</li></ul></div></body></html>`
	if got := ApplyAdapterDSLV2HTML("chambermaster-growthzone", gzHTML, "https://tools.example.org/tar-gz-info"); got != nil {
		t.Fatalf("chambermaster-growthzone hijacked unrelated page containing 'gz-': %+v", got)
	}
	// Positive GrowthZone gz-card MUST still match
	gzCardHTML := `<!doctype html><html><head><title>Members</title></head><body><div class="gz-card"><a href="/list/member/acme">Acme Co</a><p>Local manufacturing partner.</p></div></body></html>`
	if got := ApplyAdapterDSLV2HTML("chambermaster-growthzone", gzCardHTML, "https://chamber.example.org/list"); got == nil || got.ExtractorID != "chambermaster-growthzone" {
		t.Fatalf("chambermaster-growthzone gz-card positive failed: %+v", got)
	}

	// Finding 5: wild-apricot MUST NOT hijack "validevent", "avoidevent", "gridevent"
	gridHTML := `<!doctype html><html><head><title>UI Grid Events</title></head><body><div class="gridevent-panel"><p>Handle validevent and avoidevent callbacks cleanly in JS.</p><ul><li>onClick</li></ul></div></body></html>`
	if got := Wave3CommunityRunHTML("wild_apricot_html", gridHTML, "https://ui.example.org/events", ""); got != nil {
		t.Fatalf("wild-apricot hijacked unrelated page containing 'gridevent'/'validevent': %+v", got)
	}

	// Finding 10: #246 bikereg ASP.NET /Date(ms-tz)/ invalid timezone offsets & out-of-range years MUST be rejected
	for _, badDate := range []string{
		"/Date(1751328000000+9999)/",
		"/Date(1751328000000-0499)/",
		"/Date(999999999999999)/",
		"/Date(-62135596800000)/",
		"/Date(-86400000)/",
		"/Date(2524608000000)/",
	} {
		if parsed := wave3CommParseASPNetDate(badDate); parsed != "" {
			t.Fatalf("wave3CommParseASPNetDate(%q) = %q, want empty string", badDate, parsed)
		}
		if norm := wave3CommNormalizeDate(badDate); norm != "" {
			t.Fatalf("wave3CommNormalizeDate(%q) = %q, want empty string", badDate, norm)
		}
	}
	if okDate := wave3CommParseASPNetDate("/Date(1751328000000-0400)/"); okDate != "2025-06-30T20:00:00-04:00" {
		t.Fatalf("valid ASP.NET date failed: got %q", okDate)
	}
}

// Production traces: a blog review came back as "Platform: Mbin / Kbin" because its WordPress theme uses the class
// entry--single. The other names are just as common in blog themes.
func TestFediversePackLeavesBlogPostsAlone(t *testing.T) {
	for _, class := range []string{"entry entry--single entry--review post", "entry__meta", "comments-tree", "entry-comment"} {
		html := `<!doctype html><html><head><title>Electric scooter review - Example Blog</title><meta property="og:site_name" content="Example Blog"><meta name="description" content="We rode this electric scooter for a month."></head><body><article class="` + class + `"><h1>Electric scooter review</h1><p>We rode this electric scooter for a month and it has plenty of power for city hills.</p></article></body></html>`
		if got := Wave3CommunityRunHTML("fediverse_pack_html", html, "https://blog.example.com/2023/07/25/scooter-review/", ""); got != nil {
			t.Errorf("class %q: claimed as fediverse: %.200q", class, got.Markdown)
		}
	}
	// Markup of a live Mbin thread.
	mbin := `<!doctype html><html><head><title>Budget gap - Magazine - Example</title><meta property="og:site_name" content="Example"></head><body><div id="middle" class="page page-entry-single"><h1>Budget gap</h1><article class="entry section subject isSingle entry--single section--top"><a class="magazine-inline">fragen</a><p>The instance has a budget gap this month and asks its members for help.</p></article></div></body></html>`
	if got := Wave3CommunityRunHTML("fediverse_pack_html", mbin, "https://mbin.example/m/fragen/t/1/budget-gap", ""); got == nil || !strings.Contains(got.Markdown, "budget gap this month") {
		t.Errorf("a real Mbin thread is no longer read: %+v", got)
	}
}
