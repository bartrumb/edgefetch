package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wave3DevDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3DevResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3DevInfraManifestsAndRouting(t *testing.T) {
	catNIDs := []string{
		"bitbucket-cloud",
		"sourceforge-launchpad",
		"gerrit",
		"bugzilla",
		"jira-public",
		"wordpress-org-plugins",
		"vscode-open-vsx",
		"browser-addons-amo-cws",
		"artifact-hub",
		"ansible-puppet-forge",
		"apis-guru",
		"endoflife-date",
		"web-compat-data",
		"bundlephobia-packagephobia",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)
	for _, id := range catNIDs {
		raw, err := os.ReadFile(filepath.Join("manifests", id+".yaml"))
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
		if m.Category != "developer" {
			t.Fatalf("%s.yaml must use category developer, got %q", id, m.Category)
		}
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml uses retired detect-only", id)
		}
		for _, d := range m.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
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

	// Verify strict disjointness from existing baseline developer/feed manifests
	for _, existingID := range []string{"github-gist", "gitlab-forgejo", "npm", "pypi", "crates-io", "osv-ghsa", "google-shopping-feed"} {
		raw, err := os.ReadFile(filepath.Join("manifests", existingID+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", existingID, err)
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat N %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// #329 gerrit: universalEngine, min_interval_ms=2000, kind=text, textMode=gerrit_json
	gerrit := byID["gerrit"]
	if !gerrit.UniversalEngine || gerrit.MinIntervalMs != 2000 {
		t.Fatalf("gerrit must have universalEngine=true and min_interval_ms=2000: %+v", gerrit)
	}
	if tm, ok := wave3DevResolveManifest(t, gerrit, "https://gerrit.wikimedia.org/r/changes/?q=status:merged&n=2"); !ok || tm.route.Twin.Kind != "text" || tm.route.Extract.TextMode != "gerrit_json" {
		t.Fatalf("gerrit /r/changes/ route failed: ok=%v tm=%+v", ok, tm)
	}

	// #330 bugzilla: must NOT rewrite /show_bug.cgi -> /rest/bug/
	bz := byID["bugzilla"]
	if tm, ok := wave3DevResolveManifest(t, bz, "https://bugzilla.kernel.org/rest/bug/218000"); !ok || tm.route.Extract.JSONMode != "bugzilla_json" {
		t.Fatalf("bugzilla /rest/bug/ route failed: ok=%v", ok)
	}
	if tm, ok := wave3DevResolveManifest(t, bz, "https://bugzilla.mozilla.org/show_bug.cgi?id=1800000"); ok || tm != nil {
		t.Fatalf("bugzilla /show_bug.cgi must NOT rewrite to twin route: %+v", tm)
	}

	// #331 jira-public: must NOT rewrite /browse/ -> /rest/api/
	jira := byID["jira-public"]
	if tm, ok := wave3DevResolveManifest(t, jira, "https://jira.mariadb.org/rest/api/2/issue/MDEV-30000"); !ok || tm.route.Extract.JSONMode != "jira_public_json" {
		t.Fatalf("jira /rest/api/2/issue/ route failed: ok=%v", ok)
	}
	if tm, ok := wave3DevResolveManifest(t, jira, "https://jira.mariadb.org/browse/MDEV-30000"); ok || tm != nil {
		t.Fatalf("jira /browse/ must NOT rewrite to twin route: %+v", tm)
	}

	// #332 wordpress-org-plugins: must NOT upgrade wordpress.org/plugins/ -> api.wordpress.org
	wp := byID["wordpress-org-plugins"]
	if tm, ok := wave3DevResolveManifest(t, wp, "https://wordpress.org/plugins/akismet/"); ok || tm != nil {
		t.Fatalf("wordpress.org/plugins/ must fall through to htmlRoutes (api.wordpress.org robots disallow): %+v", tm)
	}

	// #334 browser-addons-amo-cws: optionalLeadingLocale on AMO
	amo := byID["browser-addons-amo-cws"]
	if tm, ok := wave3DevResolveManifest(t, amo, "https://addons.mozilla.org/en-US/firefox/addon/ublock-origin/"); !ok || tm.FetchURL != "https://addons.mozilla.org/api/v5/addons/addon/ublock-origin/" {
		t.Fatalf("AMO locale route failed: ok=%v tm=%+v", ok, tm)
	}

	// #336 ansible-puppet-forge: must NOT upgrade forge.puppet.com -> forgeapi.puppet.com
	forge := byID["ansible-puppet-forge"]
	if tm, ok := wave3DevResolveManifest(t, forge, "https://forge.puppet.com/modules/puppetlabs/stdlib"); ok || tm != nil {
		t.Fatalf("forge.puppet.com must fall through to htmlRoutes (forgeapi.puppet.com robots disallow): %+v", tm)
	}
	if tm, ok := wave3DevResolveManifest(t, forge, "https://galaxy.ansible.com/api/v3/plugin/ansible/content/published/collections/index/community/general/"); !ok || tm.route.Extract.JSONMode != "ansible_galaxy_json" {
		t.Fatalf("galaxy.ansible.com route failed: ok=%v", ok)
	}

	// #337 apis-guru: list.json Range + maxBytes=2097152 + textMode=apis_guru_list_bounded
	ag := byID["apis-guru"]
	if tm, ok := wave3DevResolveManifest(t, ag, "https://api.apis.guru/v2/list.json"); !ok || tm.EffectiveMaxBytes() != 2097152 || tm.route.Twin.Headers["Range"] != "bytes=0-2097151" || tm.route.Extract.TextMode != "apis_guru_list_bounded" {
		t.Fatalf("apis-guru list.json route failed: ok=%v tm=%+v", ok, tm)
	}

	// #339 web-compat-data: must NOT put raw.githubusercontent.com in domains; caniuse.com must fall through to htmlRoutes
	wcd := byID["web-compat-data"]
	for _, d := range wcd.Domains {
		if d == "raw.githubusercontent.com" || d == "cdn.jsdelivr.net" {
			t.Fatalf("web-compat-data must not put %q in domains:", d)
		}
	}
	for _, u := range []string{
		"https://raw.githubusercontent.com/mdn/browser-compat-data/main/api/AbortController.json",
		"https://raw.githubusercontent.com/Fyrd/caniuse/main/features-json/css-grid.json",
		"https://api.webstatus.dev/v1/features/aborting",
	} {
		if tm, ok := wave3DevResolveManifest(t, wcd, u); !ok || tm.route.Extract.JSONMode != "web_compat_json" {
			t.Fatalf("web-compat-data route failed for %s: ok=%v", u, ok)
		}
	}
	if tm, ok := wave3DevResolveManifest(t, wcd, "https://cdn.jsdelivr.net/npm/web-features/data.json"); !ok || tm.Kind != "text" || tm.EffectiveMaxBytes() != 1048576 || tm.route.Twin.Headers["Range"] != "bytes=0-524287" || tm.route.Extract.TextMode != "web_compat_json" {
		t.Fatalf("web-compat-data web-features streaming route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3DevResolveManifest(t, wcd, "https://caniuse.com/css-grid"); ok || tm != nil {
		t.Fatalf("caniuse.com/css-grid must NOT resolve to cross-domain twin (Rule 7): %+v", tm)
	}

	// #340 bundlephobia-packagephobia: scoped and unscoped npm package routing
	bp := byID["bundlephobia-packagephobia"]
	if tm, ok := wave3DevResolveManifest(t, bp, "https://bundlephobia.com/package/@babel/core@7.24.0"); !ok || tm.FetchURL != "https://bundlephobia.com/api/size?package=%40babel%2Fcore%407.24.0" {
		t.Fatalf("bundlephobia scoped package route failed: ok=%v tm=%+v", ok, tm)
	}
}

func TestWave3DevInfraJSONAndTextFormatters(t *testing.T) {
	// Verify all registration and dispatch helpers
	registerWave3DevInfraHTMLModes()
	RegisterWave3DevInfraHTMLModes()
	for _, hm := range []string{
		"bitbucket_html", "sourceforge_launchpad_html", "bugzilla_html", "jira_public_html",
		"wordpress_plugin_html", "vscode_marketplace_html", "chrome_web_store_html", "artifact_hub_html",
		"puppet_forge_html", "apis_guru_html", "endoflife_html", "caniuse_html", "bundle_packagephobia_html",
	} {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
	}

	// #329 gerrit XSSI stripping (`)]}'\r\n` array + object)
	gerritArr := ")]}'\r\n[{\"_number\":1010181,\"project\":\"openstack/nova\",\"branch\":\"master\",\"subject\":\"Fix scheduler\",\"status\":\"MERGED\",\"updated\":\"2026-11-12 08:45:19.000000000\"}]"
	rawG, ok := FormatWave3DevInfraTextMode("gerrit_json", gerritArr, nil, "https://review.opendev.org/changes/?q=status:merged")
	if !ok {
		t.Fatalf("gerrit_json CRLF XSSI array failed")
	}
	gDoc := wave3DevDecodeDoc(t, rawG)
	if len(gDoc.Records) != 1 || !strings.Contains(gDoc.Markdown, "openstack/nova") {
		t.Fatalf("unexpected gerrit_json output: %+v", gDoc)
	}
	if _, negOK := FormatWave3DevInfraTextMode("gerrit_json", "<!doctype html><html><title>Gerrit</title><gr-app></gr-app></html>", nil, "https://review.opendev.org/"); negOK {
		t.Fatalf("gerrit_json must reject HTML shell")
	}

	// #330 bugzilla_json
	bzRaw, ok := FormatWave3DevInfraJSONMode("bugzilla_json", []byte(`{"faults":[],"bugs":[{"id":218000,"summary":"shotdown","status":"RESOLVED","resolution":"FIXED","product":"ACPI","component":"BIOS","creation_time":"2023-10-10T10:00:00Z","last_change_time":"2023-10-12T12:00:00Z"}]}`), nil, "https://bugzilla.kernel.org/rest/bug/218000")
	if !ok || !strings.Contains(bzRaw, "218000") {
		t.Fatalf("bugzilla_json failed: ok=%v raw=%s", ok, bzRaw)
	}
	if _, negOK := FormatWave3DevInfraJSONMode("bugzilla_json", []byte(`{"code":101,"error":true,"message":"Bug #150000 does not exist."}`), nil, "https://bugs.documentfoundation.org/rest/bug/150000"); negOK {
		t.Fatalf("bugzilla_json must reject error=true")
	}

	// #332 wordpress_plugin_json
	wpRaw, ok := FormatWave3DevInfraJSONMode("wordpress_plugin_json", []byte(`{"name":"Akismet","slug":"akismet","version":"5.3.5","author":"Automattic","active_installs":5000000,"last_updated":"2026-11-01 12:00pm GMT","sections":{"description":"<p>Anti-spam protection.</p>"}}`), nil, "https://api.wordpress.org/plugins/info/1.2/")
	if !ok || !strings.Contains(wpRaw, "5.3.5") {
		t.Fatalf("wordpress_plugin_json failed")
	}

	// #336 ansible_galaxy_json & puppet_forge_json
	ansRaw, ok := FormatWave3DevInfraJSONMode("ansible_galaxy_json", []byte(`{"namespace":"community","name":"general","deprecated":false,"highest_version":{"version":"10.1.0"},"download_count":123456,"updated_at":"2026-11-10T00:00:00Z"}`), nil, "https://galaxy.ansible.com/api/v3/plugin/ansible/content/published/collections/index/community/general/")
	if !ok || !strings.Contains(ansRaw, "community.general") || !strings.Contains(ansRaw, "10.1.0") {
		t.Fatalf("ansible_galaxy_json failed: %s", ansRaw)
	}

	// #337 apis_guru_json (metrics + provider) & apis_guru_list_bounded (2 MiB partial JSON)
	if mRaw, okM := FormatWave3DevInfraJSONMode("apis_guru_json", []byte(`{"numSpecs":4000,"numAPIs":2500,"numEndpoints":90000,"stars":6500}`), nil, "https://api.apis.guru/v2/metrics.json"); !okM || !strings.Contains(mRaw, "4000") {
		t.Fatalf("apis_guru_json metrics failed")
	}
	if pRaw, okP := FormatWave3DevInfraJSONMode("apis_guru_json", []byte(`{"apis":{"github.com":{"added":"2016-01-01","info":{"title":"GitHub v3 REST API","version":"1.1.4","x-providerName":"github.com"},"swaggerUrl":"https://api.apis.guru/v2/specs/github.com/1.1.4/openapi.json"}}}`), nil, "https://api.apis.guru/v2/github.com.json"); !okP || !strings.Contains(pRaw, "GitHub v3 REST API") {
		t.Fatalf("apis_guru_json provider failed")
	}

	var listBuf strings.Builder
	listBuf.WriteString("{")
	for i := 0; i < 40; i++ {
		if i > 0 {
			listBuf.WriteByte(',')
		}
		listBuf.WriteString(`"api-` + strings.Repeat("x", 3) + string(rune('a'+i%26)) + `":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"Sample API"},"swaggerUrl":"https://api.apis.guru/v2/specs/sample/1.0.0/openapi.json"}}}`)
	}
	listBuf.WriteString(`,"cut.example.org":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"TRUNCATED_TAIL`)
	start := time.Now()
	agRaw, okAG := FormatWave3DevInfraTextMode("apis_guru_list_bounded", listBuf.String(), nil, "https://api.apis.guru/v2/list.json")
	if time.Since(start) > 50*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("apis_guru_list_bounded exceeded 50ms budget: %v", time.Since(start))
	}
	if !okAG {
		t.Fatalf("apis_guru_list_bounded failed")
	}
	agDoc := wave3DevDecodeDoc(t, agRaw)
	if len(agDoc.Records) != wave3DevMaxRecords || strings.Contains(agDoc.Markdown, "TRUNCATED_TAIL") || agDoc.Truncated == nil || !*agDoc.Truncated {
		t.Fatalf("apis_guru_list_bounded unexpected output: recs=%d trunc=%v", len(agDoc.Records), agDoc.Truncated)
	}
	// #337 apis_guru_list_bounded: clean end with < 25 entries -> Truncated=false, NextCursor=""
	cleanSmallList := `{"github.com":{"preferred":"1.1.4","versions":{"1.1.4":{"info":{"title":"GitHub v3 REST API"},"swaggerUrl":"https://api.apis.guru/v2/specs/github.com/1.1.4/openapi.json"}}}}`
	agSmallRaw, okAGSmall := FormatWave3DevInfraTextMode("apis_guru_list_bounded", cleanSmallList, nil, "https://api.apis.guru/v2/list.json")
	if !okAGSmall {
		t.Fatalf("apis_guru_list_bounded clean small list failed")
	}
	agSmallDoc := wave3DevDecodeDoc(t, agSmallRaw)
	if len(agSmallDoc.Records) != 1 || agSmallDoc.Truncated == nil || *agSmallDoc.Truncated || agSmallDoc.NextCursor != "" {
		t.Fatalf("apis_guru_list_bounded clean small list must report Truncated=false and empty NextCursor, got trunc=%v cursor=%q", agSmallDoc.Truncated, agSmallDoc.NextCursor)
	}
	// #337 apis_guru_list_bounded: 0-complete-entry truncated prefix -> handled=true with Returned=0 & Truncated=true (not raw fallback)
	truncZero := `{"onlypartial.com":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"TRUNCATED`
	agZeroRaw, okAGZero := FormatWave3DevInfraTextMode("apis_guru_list_bounded", truncZero, nil, "https://api.apis.guru/v2/list.json")
	if !okAGZero {
		t.Fatalf("apis_guru_list_bounded 0-entry truncated prefix must be handled cleanly")
	}
	agZeroDoc := wave3DevDecodeDoc(t, agZeroRaw)
	if len(agZeroDoc.Records) != 0 || agZeroDoc.Returned == nil || *agZeroDoc.Returned != 0 || agZeroDoc.Truncated == nil || !*agZeroDoc.Truncated || !strings.Contains(agZeroDoc.Markdown, "No complete API entries fit") {
		t.Fatalf("unexpected 0-entry truncated apis_guru_list_bounded doc: %+v", agZeroDoc)
	}
	if _, negErrOK := FormatWave3DevInfraTextMode("apis_guru_list_bounded", `{"error":"not found"}`, nil, "https://api.apis.guru/v2/list.json"); negErrOK {
		t.Fatalf("apis_guru_list_bounded must still reject complete error JSON objects")
	}

	// #338 endoflife_json (legacy array + v1)
	eolLegacy, okEOL := FormatWave3DevInfraJSONMode("endoflife_json", []byte(`[{"cycle":"3.13","releaseDate":"2024-10-07","eol":"2029-10-31","latest":"3.13.1","lts":false}]`), nil, "https://endoflife.date/api/python.json")
	if !okEOL || !strings.Contains(eolLegacy, "2029-10-31") {
		t.Fatalf("endoflife_json legacy array failed")
	}

	// #339 web_compat_json (MDN BCD, caniuse JSON, web-features)
	bcdRaw, okBCD := FormatWave3DevInfraJSONMode("web_compat_json", []byte(`{"api":{"AbortController":{"__compat":{"mdn_url":"https://developer.mozilla.org/docs/Web/API/AbortController","spec_url":"https://dom.spec.whatwg.org/#interface-abortcontroller","support":{"chrome":{"version_added":"66"},"firefox":{"version_added":"57"},"safari":{"version_added":"12.1"}}}}}}`), nil, "https://raw.githubusercontent.com/mdn/browser-compat-data/main/api/AbortController.json")
	if !okBCD || !strings.Contains(bcdRaw, "api.AbortController") || !strings.Contains(bcdRaw, "66") {
		t.Fatalf("web_compat_json BCD failed: %s", bcdRaw)
	}
	ciuRaw, okCIU := FormatWave3DevInfraJSONMode("web_compat_json", []byte(`{"title":"CSS Grid Layout","description":"Two-dimensional grid layout","spec":"https://www.w3.org/TR/css-grid-1/","status":"cr","stats":{"chrome":{"57":"y","58":"y"},"firefox":{"52":"y"}}}`), nil, "https://raw.githubusercontent.com/Fyrd/caniuse/main/features-json/css-grid.json")
	if !okCIU || !strings.Contains(ciuRaw, "CSS Grid Layout") {
		t.Fatalf("web_compat_json caniuse failed: %s", ciuRaw)
	}
	wfRaw, okWF := FormatWave3DevInfraJSONMode("web_compat_json", []byte(`{"features":{"aborting":{"name":"AbortController","description":"Abort fetch operations","status":{"baseline":"high"}}}}`), nil, "https://cdn.jsdelivr.net/npm/web-features/data.json")
	if !okWF || !strings.Contains(wfRaw, "AbortController") {
		t.Fatalf("web_compat_json web-features failed: %s", wfRaw)
	}

	// #340 packagephobia_json
	ppRaw, okPP := FormatWave3DevInfraJSONMode("packagephobia_json", []byte(`{"name":"lodash","version":"4.17.21","install":{"bytes":1412345},"publish":{"bytes":1412345}}`), nil, "https://packagephobia.com/v2/api.json?p=lodash")
	if !okPP || !strings.Contains(ppRaw, "lodash@4.17.21") {
		t.Fatalf("packagephobia_json failed")
	}
}

func TestWave3DevInfraHTMLAndCWSScan(t *testing.T) {
	// #334 Chrome Web Store: 900 KB HTML where <title>, <h1>, and AF_initDataCallback appear past byte 262144
	pad := strings.Repeat("<!-- padding -->", 22000) // ~352 KB
	cwsHTML := `<!doctype html><html><head><meta charset="utf-8">` + pad +
		`<title>Bitwarden Password Manager - Chrome Web Store</title>` +
		`<meta property="og:title" content="Bitwarden Password Manager">` +
		`<meta property="og:description" content="A secure and free password manager for all of your devices.">` +
		`</head><body><h1>Bitwarden Password Manager</h1><div>4,000,000+ users</div>` +
		`<div>Version</div><div>2026.11.1</div>` +
		`<script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`
	res := Wave3DevInfraRunHTML("chrome_web_store_html", cwsHTML, "https://chromewebstore.google.com/detail/bitwarden-password-manage/nngceckbapebfimnlniiiahkandclblb", "browser-addons-amo-cws")
	if res == nil || !strings.Contains(res.Title, "Bitwarden Password Manager") || !strings.Contains(res.Markdown, "2026.11.1") || !strings.Contains(res.Markdown, "4,000,000+") {
		t.Fatalf("CWS >262KB HTML scan failed: %+v", res)
	}

	// #334 CWS 1.63 MiB HTML latency budget (< 75ms in Go)
	pad163 := strings.Repeat("<!-- padding-0123456789abcdef -->", 48000) // ~1.58 MiB
	cws163HTML := `<!doctype html><html><head><meta charset="utf-8">` + pad163 +
		`<title>uBlock Origin - Chrome Web Store</title>` +
		`<meta property="og:title" content="uBlock Origin">` +
		`<meta property="og:description" content="An efficient wide-spectrum content blocker.">` +
		`</head><body><h1>uBlock Origin</h1><div>30,000,000+ users</div>` +
		`<div>Version</div><div>1.61.2</div>` +
		`<script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`
	if len(cws163HTML) < 1_550_000 {
		t.Fatalf("expected >= 1.55 MB CWS payload, got %d", len(cws163HTML))
	}
	tCWS := time.Now()
	res163 := Wave3DevInfraRunHTML("chrome_web_store_html", cws163HTML, "https://chromewebstore.google.com/detail/ublock-origin/cjpalhdlnbpafiamejdnhcphjbkeiagm", "browser-addons-amo-cws")
	elapsed163 := time.Since(tCWS)
	if res163 == nil || !strings.Contains(res163.Title, "uBlock Origin") || !strings.Contains(res163.Markdown, "1.61.2") || !strings.Contains(res163.Markdown, "30,000,000+") {
		t.Fatalf("CWS 1.63 MiB HTML extraction failed: %+v", res163)
	}
	if elapsed163 > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("CWS 1.63 MiB HTML extraction exceeded 75ms budget: %v", elapsed163)
	}

	// #334 CWS version extraction when preceded by 12+ "version 0.0.1" noise occurrences
	cwsNoiseVerHTML := `<!doctype html><html><head><meta charset="utf-8">` +
		strings.Repeat(`<!-- version 0.0.1 -->`, 12) +
		`<script>var a="version 0.0.1", b="version 0.0.2";</script>` +
		pad163 +
		`<title>uBlock Origin - Chrome Web Store</title>` +
		`<meta property="og:title" content="uBlock Origin">` +
		`<meta property="og:description" content="An efficient wide-spectrum content blocker.">` +
		`</head><body><h1>uBlock Origin</h1><div>30,000,000+ users</div>` +
		`<div>Version</div><div>1.61.2</div>` +
		`<script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`
	resNoiseVer := Wave3DevInfraRunHTML("chrome_web_store_html", cwsNoiseVerHTML, "https://chromewebstore.google.com/detail/ublock-origin/cjpalhdlnbpafiamejdnhcphjbkeiagm", "browser-addons-amo-cws")
	if resNoiseVer == nil || !strings.Contains(resNoiseVer.Markdown, "1.61.2") {
		t.Fatalf("CWS version extraction failed with 12+ preceding version comments: %+v", resNoiseVer)
	}
	if len(resNoiseVer.Records) == 0 || resNoiseVer.Records[0]["version"] != "1.61.2" {
		t.Fatalf("CWS version record missing 1.61.2 with 12+ preceding version comments: %+v", resNoiseVer.Records)
	}

	// #340 Vercel Security Checkpoint rejection
	vercelShell := `<!doctype html><html><head><title>Vercel Security Checkpoint</title></head><body><p>Failed to verify your browser</p></body></html>`
	if vRes := Wave3DevInfraRunHTML("bundle_packagephobia_html", vercelShell, "https://packagephobia.com/result?p=lodash", "bundlephobia-packagephobia"); vRes != nil {
		t.Fatalf("Vercel Security Checkpoint must be rejected, got: %+v", vRes)
	}

	// #339 caniuse_html
	ciuHTML := `<!doctype html><html><head><title>CSS Grid Layout | Can I use...</title></head><body><main><h1>CSS Grid Layout</h1><p class="feature-description">Method of using a grid concept to lay out content.</p><ul class="support-list"><li>Chrome 57+</li><li>Firefox 52+</li></ul></main></body></html>`
	ciuRes, okCIU := RunWave3DevInfraHTMLMode("caniuse_html", ciuHTML, "https://caniuse.com/css-grid")
	if !okCIU || !strings.Contains(ciuRes, "CSS Grid Layout") {
		t.Fatalf("caniuse_html failed: ok=%v res=%s", okCIU, ciuRes)
	}

	// Adversarial >100KB HTML latency check (<50ms across all 13 HTML modes)
	adv := `<!doctype html><html><head><title>Home</title></head><body>` + strings.Repeat("<div><span>noise</span></div>", 4500) + `</body></html>`
	for _, hm := range []string{
		"bitbucket_html", "sourceforge_launchpad_html", "bugzilla_html", "jira_public_html",
		"wordpress_plugin_html", "vscode_marketplace_html", "chrome_web_store_html", "artifact_hub_html",
		"puppet_forge_html", "apis_guru_html", "endoflife_html", "caniuse_html", "bundle_packagephobia_html",
	} {
		t0 := time.Now()
		_ = Wave3DevInfraRunHTML(hm, adv, "https://example.org/", "")
		if elapsed := time.Since(t0); elapsed > 50*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s adversarial 100KB payload took %v (>50ms)", hm, elapsed)
		}
	}
}

func TestWave3DevInfraFixturesGoldenAndNegative(t *testing.T) {
	type negCase struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		AdapterID              string    `json:"adapterId"`
		Mode                   string    `json:"mode"`
		InputURL               string    `json:"inputUrl"`
		ExpectedFetchURL       string    `json:"expectedFetchUrl"`
		MockPayload            string    `json:"mockPayload"`
		ExpectTitleIncludes    string    `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string  `json:"expectMarkdownIncludes"`
		NegativeCases          []negCase `json:"negativeCases"`
	}

	catNIDs := []string{
		"bitbucket-cloud",
		"sourceforge-launchpad",
		"gerrit",
		"bugzilla",
		"jira-public",
		"wordpress-org-plugins",
		"vscode-open-vsx",
		"browser-addons-amo-cws",
		"artifact-hub",
		"ansible-puppet-forge",
		"apis-guru",
		"endoflife-date",
		"web-compat-data",
		"bundlephobia-packagephobia",
	}

	for _, id := range catNIDs {
		fxBytes, err := os.ReadFile(filepath.Join("..", "..", "hub", "test", "fixtures", "adapters", id+".json"))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx fixture
		if err := json.Unmarshal(fxBytes, &fx); err != nil {
			t.Fatalf("unmarshal %s.json: %v", id, err)
		}
		if fx.AdapterID != id || len(fx.NegativeCases) < 4 {
			t.Fatalf("invalid fixture metadata for %s", id)
		}

		rawMan, err := os.ReadFile(filepath.Join("manifests", id+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		man, err := ParseDeclarativeYAMLManifest(rawMan)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		if fx.Mode == "twin" {
			tm, ok := wave3DevResolveManifest(t, man, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: expected twin match for %s", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: expected fetchUrl %q, got %q", id, fx.ExpectedFetchURL, tm.FetchURL)
			}
			var doc *DeclarativeFormattedDoc
			var docOK bool
			if tm.route.Extract.TextMode != "" {
				doc, docOK = FormatWave3DevInfraTextDoc(tm.route.Extract.TextMode, fx.MockPayload, tm.params, fx.InputURL)
			} else {
				doc, docOK = FormatWave3DevInfraJSONDoc(tm.route.Extract.JSONMode, []byte(fx.MockPayload), tm.params, fx.InputURL)
			}
			if !docOK || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
				t.Fatalf("%s: golden twin format failed", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q\n%s", id, needle, doc.Markdown)
				}
			}
		} else {
			if len(man.HTMLRoutes) == 0 {
				t.Fatalf("%s: missing htmlRoutes", id)
			}
			res := Wave3DevInfraRunHTML(man.HTMLRoutes[0].Mode, fx.MockPayload, fx.InputURL, id)
			if res == nil || strings.TrimSpace(res.Markdown) == "" {
				t.Fatalf("%s: golden html extraction failed", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q\n%s", id, needle, res.Markdown)
				}
			}
		}

		// Verify all negative cases return nil/false
		for _, nc := range fx.NegativeCases {
			ncURL := nc.InputURL
			if ncURL == "" {
				ncURL = fx.InputURL
			}
			if nc.FinalURL != "" {
				ncURL = nc.FinalURL
			}
			if tm, ok := wave3DevResolveManifest(t, man, ncURL); ok && tm != nil {
				var negDoc *DeclarativeFormattedDoc
				var negOK bool
				if tm.route.Extract.TextMode != "" {
					negDoc, negOK = formatWave3DevInfraText(tm.route.Extract.TextMode, nc.Payload, tm.params, ncURL)
				} else {
					negDoc, negOK = formatWave3DevInfraJSON(tm.route.Extract.JSONMode, []byte(nc.Payload), tm.params, ncURL)
				}
				if negOK && negDoc != nil && strings.TrimSpace(negDoc.Markdown) != "" {
					t.Fatalf("%s:%s twin negative case unexpectedly succeeded: %+v", id, nc.Name, negDoc)
				}
			}
			for _, hr := range man.HTMLRoutes {
				if negRes := Wave3DevInfraRunHTML(hr.Mode, nc.Payload, ncURL, id); negRes != nil {
					t.Fatalf("%s:%s html negative case unexpectedly succeeded: %+v", id, nc.Name, negRes)
				}
			}
		}
	}
}

func TestWave3DevM7StreamingAndLatencyFixes(t *testing.T) {
	// 1. #336 puppet_forge_html: 971 KB HTML with 700 KB __NEXT_DATA__ (large readme/releases) runs < 25ms
	bigReadme := strings.Repeat("Puppet module documentation line with parameters and examples.\n", 8000)
	nextJSON := fmt.Sprintf(`{"props":{"pageProps":{"releases":[%s],"module":{"name":"stdlib","slug":"puppetlabs-stdlib","owner":{"username":"puppetlabs"},"downloads":123456789,"feedback_score":98,"supported":true,"updated_at":"2026-11-01","homepage_url":"https://github.com/puppetlabs/puppetlabs-stdlib","current_release":{"version":"9.6.0","created_at":"2026-10-15","readme":%q,"metadata":{"summary":"Standard library of resources for Puppet modules.","license":"Apache-2.0","source":"https://github.com/puppetlabs/puppetlabs-stdlib"}}}}}}`,
		strings.Repeat(`{"version":"1.0.0","readme":"padding"},`, 1500)+`{"version":"1.0.1"}`,
		bigReadme,
	)
	puppetHTML := `<!doctype html><html><head><title>puppetlabs/stdlib - Puppet Forge</title></head><body><h1>puppetlabs/stdlib</h1><script id="__NEXT_DATA__" type="application/json">` + nextJSON + `</script></body></html>`
	startPF := time.Now()
	pfRes := Wave3DevInfraRunHTML("puppet_forge_html", puppetHTML, "https://forge.puppet.com/modules/puppetlabs/stdlib/readme", "ansible-puppet-forge")
	elapsedPF := time.Since(startPF)
	if pfRes == nil || !strings.Contains(pfRes.Markdown, "puppetlabs-stdlib") || !strings.Contains(pfRes.Markdown, "9.6.0") {
		t.Fatalf("puppet_forge_html streaming __NEXT_DATA__ failed: %+v", pfRes)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsedPF > budget {
		t.Fatalf("puppet_forge_html exceeded %v latency budget: %v", budget, elapsedPF)
	}

	// 2. #339 web-compat-data: Wave3DevFormatWebCompatText on 524 KiB truncated web-features/data.json prefix < 25ms
	var wfBuf strings.Builder
	wfBuf.WriteString(`{"browsers":{"chrome":{"name":"Chrome"},"firefox":{"name":"Firefox"}},"groups":{"css":{"name":"CSS"}},"features":{`)
	for i := 0; i < 400; i++ {
		if i > 0 {
			wfBuf.WriteByte(',')
		}
		wfBuf.WriteString(fmt.Sprintf(`"feat-%03d":{"name":"Feature %03d","description":"Description %s","status":{"baseline":"high"}}`, i, i, strings.Repeat("x", 1200)))
	}
	truncWF := wfBuf.String()
	if len(truncWF) > 524288 {
		truncWF = truncWF[:524288]
	}
	startWF := time.Now()
	wfDoc, okWF := Wave3DevFormatWebCompatText(truncWF, "https://cdn.jsdelivr.net/npm/web-features/data.json")
	elapsedWF := time.Since(startWF)
	if !okWF || wfDoc == nil || len(wfDoc.Records) != 25 || wfDoc.Truncated == nil || !*wfDoc.Truncated {
		t.Fatalf("Wave3DevFormatWebCompatText truncated prefix failed: ok=%v doc=%+v", okWF, wfDoc)
	}
	if !strings.Contains(wfDoc.Markdown, "chrome, firefox") || !strings.Contains(wfDoc.Markdown, "feat-000") {
		t.Fatalf("Wave3DevFormatWebCompatText missing metadata/features:\n%s", wfDoc.Markdown)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsedWF > budget {
		t.Fatalf("Wave3DevFormatWebCompatText exceeded %v latency budget: %v", budget, elapsedWF)
	}
	if rawMode, okMode := FormatWave3DevInfraTextMode("web_compat_json", truncWF, nil, "https://cdn.jsdelivr.net/npm/web-features/data.json"); !okMode || !strings.Contains(rawMode, "feat-000") {
		t.Fatalf("FormatWave3DevInfraTextMode(web_compat_json) failed")
	}
}
