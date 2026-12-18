package extract

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2dDevTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, opts)
}

func TestWave2dDevModePredicates(t *testing.T) {
	jsonModes := []string{
		"deps_dev_json",
		"libraries_io_json",
		"anaconda_json",
		"snapcraft_json",
		"aur_json",
		"winget_json",
		"repology_json",
		"mcp_registry_json",
		"smithery_registry_json",
		"openapi_postman_json",
		"kaggle_json",
	}
	for _, m := range jsonModes {
		if !IsWave2dDevJSONMode(m) {
			t.Fatalf("IsWave2dDevJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dDevJSONMode("unknown_json") {
		t.Fatalf("IsWave2dDevJSONMode(unknown_json) = true, want false")
	}

	textModes := []string{
		"javadoc_element_list_text",
		"chocolatey_xml",
		"edge_cloud_changelog_xml",
	}
	for _, m := range textModes {
		if !IsWave2dDevTextMode(m) {
			t.Fatalf("IsWave2dDevTextMode(%q) = false, want true", m)
		}
	}
	if IsWave2dDevTextMode("unknown_text") {
		t.Fatalf("IsWave2dDevTextMode(unknown_text) = true, want false")
	}

	htmlModes := []string{
		"deps_dev_html",
		"cran_html",
		"cocoapods_html",
		"chocolatey_html",
		"repology_html",
		"mcp_directory_html",
		"api_docs_portal_html",
		"kaggle_html",
		"replicate_html",
		"civitai_html",
		"edge_cloud_changelog_html",
	}
	for _, m := range htmlModes {
		if !IsWave2dDevHTMLMode(m) {
			t.Fatalf("IsWave2dDevHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dDevHTMLMode("unknown_html") {
		t.Fatalf("IsWave2dDevHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2dDevManifestsAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"deps-dev",
		"libraries-io",
		"docs-rs",
		"readthedocs-sphinx",
		"javadoc-dokka",
		"lang-registry-pack",
		"os-package-pack",
		"repology",
		"mcp-registry",
		"mcp-directories",
		"api-docs-portals",
		"kaggle",
		"model-hub-pack",
		"edge-cloud-changelogs",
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

	// #169 deps-dev: unscoped + scoped npm (both raw @scope and %40scope) + direct API
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["deps-dev"], "https://deps.dev/npm/express", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://api.deps.dev/v3/systems/npm/packages/express" {
		t.Fatalf("deps-dev unscoped failed: ok=%v tw=%+v", ok, tw)
	}
	for _, scopedURL := range []string{"https://deps.dev/npm/@babel/core", "https://deps.dev/npm/%40babel/core"} {
		if tw, ok := wave2dDevTestResolveManifest(t, manifests["deps-dev"], scopedURL, DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://api.deps.dev/v3/systems/npm/packages/%40babel%2Fcore" {
			t.Fatalf("deps-dev scoped npm (%s) failed: ok=%v tw=%+v", scopedURL, ok, tw)
		}
	}

	// #170 libraries-io: auth_mode=key, no HTML fallback, scoped npm (@scope and %40scope) -> %40babel%2Fcore
	if manifests["libraries-io"].AuthMode != "key" || len(manifests["libraries-io"].HTMLRoutes) != 0 {
		t.Fatalf("libraries-io must have auth_mode=key and no htmlRoutes")
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["libraries-io"], "https://libraries.io/api/npm/express", DeclarativeResolveOptions{}); !ok || tw == nil || tw.AuthMode != "key" {
		t.Fatalf("libraries-io API route failed: ok=%v tw=%+v", ok, tw)
	}
	for _, scopedURL := range []string{"https://libraries.io/npm/@babel/core", "https://libraries.io/npm/%40babel/core"} {
		if tw, ok := wave2dDevTestResolveManifest(t, manifests["libraries-io"], scopedURL, DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://libraries.io/api/npm/%40babel%2Fcore" {
			t.Fatalf("libraries-io scoped npm (%s) failed: ok=%v tw=%+v", scopedURL, ok, tw)
		}
	}

	// jsr-io: htmlRoutes npm_scope matches both raw /@std/path and percent-encoded /%40std/path
	jsrMD := "Skip to main content\n[Packages](/packages)\n# @std/path\nPublished 1.0.8\n[Overview](/@std/path) [Docs](/@std/path/doc)\nCross-platform path utilities for Deno and the web."
	for _, jsrURL := range []string{"https://jsr.io/@std/path", "https://jsr.io/%40std/path"} {
		if res, ok := ApplyDeclarativeHTMLExtractor("", jsrURL, jsrMD, nil); !ok || res == nil || res.ExtractorID != "jsr-io" || !strings.Contains(res.Markdown, "Cross-platform path utilities") {
			t.Fatalf("jsr-io npm_scope extraction failed for %s: ok=%v res=%+v", jsrURL, ok, res)
		}
	}

	// #171 docs-rs: never resolve /json (application/zstd)
	if len(manifests["docs-rs"].Routes) != 0 {
		t.Fatalf("docs-rs must not define JSON twin routes")
	}

	// #172 readthedocs-sphinx & #173 javadoc-dokka & #179 api-docs-portals: universalEngine + zero wildcard domains
	for _, uSlug := range []string{"readthedocs-sphinx", "javadoc-dokka", "api-docs-portals"} {
		if !manifests[uSlug].UniversalEngine {
			t.Fatalf("%s must enable universalEngine", uSlug)
		}
		for _, d := range manifests[uSlug].Domains {
			if strings.Contains(d, "*") {
				t.Fatalf("%s must not contain wildcard domain %q", uSlug, d)
			}
		}
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["javadoc-dokka"], "https://docs.oracle.com/en/java/javase/21/docs/api/element-list", DeclarativeResolveOptions{}); !ok || tw == nil {
		t.Fatalf("javadoc-dokka must match /element-list")
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["javadoc-dokka"], "https://kotlinlang.org/api/core/package-list", DeclarativeResolveOptions{}); !ok || tw == nil {
		t.Fatalf("javadoc-dokka must match /package-list")
	}
	for _, ex := range manifests["api-docs-portals"].ExampleURLs {
		if strings.Contains(ex, "stoplight.io") {
			t.Fatalf("api-docs-portals exampleUrls must avoid disallowed stoplight.io root: %q", ex)
		}
	}

	// #174 lang-registry-pack: pub.dev + anaconda twins; cran/cocoapods HTML only; never trunk.cocoapods.org
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["lang-registry-pack"], "https://pub.dev/packages/http", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://pub.dev/api/packages/http" {
		t.Fatalf("pub.dev twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["lang-registry-pack"], "https://anaconda.org/conda-forge/numpy", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://api.anaconda.org/package/conda-forge/numpy" {
		t.Fatalf("anaconda twin failed: ok=%v tw=%+v", ok, tw)
	}
	if _, ok := wave2dDevTestResolveManifest(t, manifests["lang-registry-pack"], "https://cocoapods.org/pods/Alamofire", DeclarativeResolveOptions{}); ok {
		t.Fatalf("cocoapods.org must use htmlRoutes, not trunk.cocoapods.org twin")
	}
	if _, ok := wave2dDevTestResolveManifest(t, manifests["lang-registry-pack"], "https://cran.r-project.org/web/packages/ggplot2/index.html", DeclarativeResolveOptions{}); ok {
		t.Fatalf("cran.r-project.org must use htmlRoutes only")
	}

	// #175 os-package-pack: snapcraft header + AUR min_interval_ms + flathub + winget + chocolatey
	if manifests["os-package-pack"].MinIntervalMs < 2000 {
		t.Fatalf("os-package-pack min_interval_ms = %d, want >= 2000 for AUR Crawl-delay", manifests["os-package-pack"].MinIntervalMs)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["os-package-pack"], "https://snapcraft.io/firefox", DeclarativeResolveOptions{}); !ok || tw == nil || tw.Headers["Snap-Device-Series"] != "16" {
		t.Fatalf("snapcraft twin must set Snap-Device-Series: 16 header: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["os-package-pack"], "https://flathub.org/apps/org.mozilla.firefox", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://flathub.org/api/v2/appstream/org.mozilla.firefox" {
		t.Fatalf("flathub twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["os-package-pack"], "https://aur.archlinux.org/packages/yay", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://aur.archlinux.org/rpc/v5/info?arg[]=yay" {
		t.Fatalf("aur twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["os-package-pack"], "https://winget.run/pkg/Microsoft/PowerToys", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://api.winget.run/v2/packages/Microsoft/PowerToys" {
		t.Fatalf("winget twin failed: ok=%v tw=%+v", ok, tw)
	}

	// #176 repology, #177 mcp-registry, #178 mcp-directories, #180 kaggle, #182 edge-cloud-changelogs
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["repology"], "https://repology.org/project/python/versions", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://repology.org/api/v1/project/python" {
		t.Fatalf("repology twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["mcp-registry"], "https://registry.modelcontextprotocol.io/v0/servers?limit=5", DeclarativeResolveOptions{}); !ok || tw == nil {
		t.Fatalf("mcp-registry twin failed")
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["mcp-directories"], "https://registry.smithery.ai/servers?pageSize=5", DeclarativeResolveOptions{}); !ok || tw == nil {
		t.Fatalf("mcp-directories smithery twin failed")
	}
	if _, ok := wave2dDevTestResolveManifest(t, manifests["mcp-directories"], "https://glama.ai/api/mcp/v1/servers", DeclarativeResolveOptions{}); ok {
		t.Fatalf("mcp-directories must never match disallowed glama.ai/api/")
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["kaggle"], "https://www.kaggle.com/datasets/heptapod/titanic", DeclarativeResolveOptions{}); !ok || tw == nil || tw.AuthMode != "key" || tw.FetchURL != "https://www.kaggle.com/api/v1/datasets/view/heptapod/titanic" {
		t.Fatalf("kaggle twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["edge-cloud-changelogs"], "https://developers.cloudflare.com/changelog", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://developers.cloudflare.com/changelog/rss/index.xml" {
		t.Fatalf("cloudflare changelog twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["edge-cloud-changelogs"], "https://vercel.com/changelog", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://vercel.com/atom" {
		t.Fatalf("vercel changelog twin failed: ok=%v tw=%+v", ok, tw)
	}
	if tw, ok := wave2dDevTestResolveManifest(t, manifests["edge-cloud-changelogs"], "https://www.netlify.com/changelog/", DeclarativeResolveOptions{}); !ok || tw == nil || tw.FetchURL != "https://www.netlify.com/changelog/feed.xml" {
		t.Fatalf("netlify changelog twin failed: ok=%v tw=%+v", ok, tw)
	}
}

func TestWave2dDevJSONFormattersAndRule4(t *testing.T) {
	// #169 deps_dev_json: prefers isDefault==true over newer alpha and older 0.14.0, handles %2F scoped names
	depsPayload := `{"packageKey":{"system":"NPM","name":"@babel%2Fcore"},"versions":[{"versionKey":{"system":"NPM","name":"@babel%2Fcore","version":"7.0.0"},"publishedAt":"2018-08-27T00:00:00Z","isDefault":false},{"versionKey":{"system":"NPM","name":"@babel%2Fcore","version":"7.26.0"},"publishedAt":"2026-10-10T00:00:00Z","isDefault":true},{"versionKey":{"system":"NPM","name":"@babel%2Fcore","version":"8.0.0-alpha.1"},"publishedAt":"2026-11-01T00:00:00Z","isDefault":false}]}`
	dDoc, ok := FormatWave2dDevJSONDoc("deps_dev_json", []byte(depsPayload), nil, "https://api.deps.dev/v3/systems/npm/packages/%40babel%2Fcore")
	if !ok || dDoc == nil || !strings.Contains(dDoc.Title, "@babel/core 7.26.0") || dDoc.Records[0]["version"] != "7.26.0" {
		t.Fatalf("deps_dev_json failed: ok=%v doc=%+v", ok, dDoc)
	}
	if _, errOK := FormatWave2dDevJSONDoc("deps_dev_json", []byte(`{"code":5,"message":"Not found"}`), nil, "https://api.deps.dev/v3/systems/npm/packages/none"); errOK {
		t.Fatalf("deps_dev_json must reject gRPC error envelope")
	}

	// #170 libraries_io_json: prefers latest_stable_release_number over prerelease latest_release_number
	libPayload := `{"name":"express","platform":"NPM","description":"Web framework","homepage":"https://expressjs.com/","normalized_licenses":["MIT"],"latest_stable_release_number":"5.1.0","latest_stable_release_published_at":"2026-09-10T14:20:00Z","latest_release_number":"5.2.0-beta.1"}`
	lDoc, ok := FormatWave2dDevJSONDoc("libraries_io_json", []byte(libPayload), nil, "https://libraries.io/api/npm/express")
	if !ok || lDoc == nil || lDoc.Records[0]["version"] != "5.1.0" {
		t.Fatalf("libraries_io_json failed: ok=%v doc=%+v", ok, lDoc)
	}
	if _, errOK := FormatWave2dDevJSONDoc("libraries_io_json", []byte(`{"error":"Invalid API key"}`), nil, "https://libraries.io/api/npm/express"); errOK {
		t.Fatalf("libraries_io_json must reject 401 error envelope")
	}

	// #174 pub.dev (dslV2) & anaconda_json: newest stable version
	pubPayload := `{"name":"http","latest":{"version":"1.6.0","published":"2026-10-12T08:00:00Z","pubspec":{"description":"HTTP client"}},"versions":[{"version":"0.2.7+0"},{"version":"1.6.0"},{"version":"2.0.0-dev.1"}]}`
	pubMatch, okPubM := ResolveDeclarativeTwin("https://pub.dev/packages/http")
	if !okPubM || pubMatch == nil {
		t.Fatalf("expected pub.dev twin match")
	}
	pDoc, ok := pubMatch.Format(pubPayload)
	if !ok || pDoc == nil || pDoc.Records[0]["version"] != "1.6.0" {
		t.Fatalf("pubdev dslV2 failed: ok=%v doc=%+v", ok, pDoc)
	}
	anaPayload := `{"name":"numpy","latest_version":"2.2.0rc1","versions":["1.26.4","2.1.3","2.2.0rc1"],"owner":{"login":"conda-forge"},"summary":"Array computing","license":"BSD-3-Clause"}`
	aDoc, ok := FormatWave2dDevJSONDoc("anaconda_json", []byte(anaPayload), nil, "https://anaconda.org/conda-forge/numpy")
	if !ok || aDoc == nil || aDoc.Records[0]["version"] != "2.1.3" {
		t.Fatalf("anaconda_json must prefer newest stable 2.1.3 over 2.2.0rc1: ok=%v doc=%+v", ok, aDoc)
	}

	// #175 flathub (dslV2), snapcraft (channel.risk==stable), aur, winget (non-preview semver)
	fhPayload := `{"id":"org.mozilla.firefox","name":"Firefox","summary":"Web Browser","releases":[{"version":"134.0b1","type":"beta","timestamp":1764000000},{"version":"133.0","type":"stable","timestamp":1763000000}]}`
	fhMatch, okFhM := ResolveDeclarativeTwin("https://flathub.org/apps/org.mozilla.firefox")
	if !okFhM || fhMatch == nil {
		t.Fatalf("expected flathub twin match")
	}
	if fDoc, ok := fhMatch.Format(fhPayload); !ok || fDoc.Records[0]["version"] != "133.0" {
		t.Fatalf("flathub dslV2 must prefer stable 133.0: ok=%v doc=%+v", ok, fDoc)
	}
	snapPayload := `{"name":"firefox","snap":{"title":"Firefox","summary":"Browser"},"channel-map":[{"channel":{"name":"latest/edge","risk":"edge"},"version":"135.0a1"},{"channel":{"name":"latest/stable","risk":"stable"},"version":"133.0.1"}]}`
	if sDoc, ok := FormatWave2dDevJSONDoc("snapcraft_json", []byte(snapPayload), nil, "https://snapcraft.io/firefox"); !ok || sDoc.Records[0]["version"] != "133.0.1" {
		t.Fatalf("snapcraft_json must prefer risk=stable: ok=%v doc=%+v", ok, sDoc)
	}
	aurPayload := `{"resultcount":1,"type":"multiinfo","results":[{"Name":"yay","Version":"12.4.2-1","Description":"Yet another yogurt","Maintainer":"jguer","License":["GPL3"],"NumVotes":2400,"LastModified":1730000000}]}`
	if aurDoc, ok := FormatWave2dDevJSONDoc("aur_json", []byte(aurPayload), nil, "https://aur.archlinux.org/packages/yay"); !ok || aurDoc.Records[0]["version"] != "12.4.2-1" {
		t.Fatalf("aur_json failed: ok=%v doc=%+v", ok, aurDoc)
	}
	wgPayload := `{"Package":{"Id":"Microsoft.PowerToys","Publisher":"Microsoft","Latest":{"Name":"PowerToys","License":"MIT"},"Versions":["0.85.0","0.86.0-preview","0.84.1"]}}`
	if wDoc, ok := FormatWave2dDevJSONDoc("winget_json", []byte(wgPayload), nil, "https://winget.run/pkg/Microsoft/PowerToys"); !ok || wDoc.Records[0]["version"] != "0.85.0" {
		t.Fatalf("winget_json must prefer newest non-preview 0.85.0: ok=%v doc=%+v", ok, wDoc)
	}

	// #176 repology_json: newest first + <= 25 record cap
	var repRows []string
	for i := 1; i <= 30; i++ {
		st := "outdated"
		ver := "3.11.0"
		if i == 28 {
			st = "newest"
			ver = "3.13.7"
		}
		repRows = append(repRows, `{"repo":"distro`+string(rune('a'+(i%26)))+`","visiblename":"python","version":"`+ver+`","status":"`+st+`"}`)
	}
	rDoc, ok := FormatWave2dDevJSONDoc("repology_json", []byte("["+strings.Join(repRows, ",")+"]"), nil, "https://repology.org/api/v1/project/python")
	if !ok || len(rDoc.Records) != 25 || rDoc.Records[0]["status"] != "newest" || rDoc.Records[0]["version"] != "3.13.7" || !*rDoc.Truncated {
		t.Fatalf("repology_json failed newest-first + 25 cap: ok=%v doc=%+v", ok, rDoc)
	}

	// #177 mcp_registry_json (official) vs #178 smithery_registry_json (community + untrusted)
	mcpRegPayload := `{"servers":[{"server":{"name":"io.github.modelcontextprotocol/filesystem","title":"Filesystem MCP","description":"Official FS server","version":"1.0.2","remotes":[{"type":"streamable-http","url":"https://mcp.example.com/fs"}]}}],"metadata":{"count":1}}`
	mDoc, ok := FormatWave2dDevJSONDoc("mcp_registry_json", []byte(mcpRegPayload), nil, "https://registry.modelcontextprotocol.io/v0/servers")
	if !ok || mDoc.Records[0]["trustTier"] != "official" || mDoc.Records[0]["untrusted"] != false {
		t.Fatalf("mcp_registry_json must set trustTier=official, untrusted=false: ok=%v rec=%+v", ok, mDoc)
	}

	smPayload := `{"servers":[{"qualifiedName":"smithery-ai/github","displayName":"GitHub MCP","description":"Community server","homepage":"https://smithery.ai/server/smithery-ai/github"}],"pagination":{"totalCount":1}}`
	smDoc, ok := FormatWave2dDevJSONDoc("smithery_registry_json", []byte(smPayload), nil, "https://registry.smithery.ai/servers")
	if !ok || smDoc.Records[0]["trustTier"] != "community" || smDoc.Records[0]["untrusted"] != true {
		t.Fatalf("smithery_registry_json must set trustTier=community, untrusted=true: ok=%v rec=%+v", ok, smDoc)
	}

	// #179 openapi_postman_json (OpenAPI + Postman + non-OpenAPI rejection)
	oaPayload := `{"openapi":"3.0.4","info":{"title":"Swagger Petstore","version":"1.0.27"},"paths":{"/pet":{"post":{"summary":"Add pet"}}}}`
	if oaDoc, ok := FormatWave2dDevJSONDoc("openapi_postman_json", []byte(oaPayload), nil, "https://petstore3.swagger.io/api/v3/openapi.json"); !ok || !strings.Contains(oaDoc.Markdown, "/pet") {
		t.Fatalf("openapi_postman_json OpenAPI failed: ok=%v doc=%+v", ok, oaDoc)
	}
	pmPayload := `{"info":{"_postman_id":"abc-123","name":"Public Workspace","schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[{"name":"List Users","request":{"method":"GET","url":"https://api.example.com/users"}}]}`
	if pmDoc, ok := FormatWave2dDevJSONDoc("openapi_postman_json", []byte(pmPayload), nil, "https://www.postman.com/collection.json"); !ok || !strings.Contains(pmDoc.Markdown, "List Users") {
		t.Fatalf("openapi_postman_json Postman failed: ok=%v doc=%+v", ok, pmDoc)
	}
	if _, badOA := FormatWave2dDevJSONDoc("openapi_postman_json", []byte(`{"hello":"world"}`), nil, "https://example.com/openapi.json"); badOA {
		t.Fatalf("openapi_postman_json must reject non-OpenAPI/Postman JSON")
	}

	// #180 kaggle_json
	kagPayload := `{"ref":"heptapod/titanic","titleNullable":"Titanic Dataset","creatorNameNullable":"Heptapod","licenseNameNullable":"CC0: Public Domain","usabilityRating":0.88,"currentVersionNumber":1}`
	if kDoc, ok := FormatWave2dDevJSONDoc("kaggle_json", []byte(kagPayload), nil, "https://www.kaggle.com/api/v1/datasets/view/heptapod/titanic"); !ok || !strings.Contains(kDoc.Markdown, "Titanic Dataset") {
		t.Fatalf("kaggle_json failed: ok=%v doc=%+v", ok, kDoc)
	}
}

func TestWave2dDevTextAndHTMLModes(t *testing.T) {
	// #173 javadoc_element_list_text (Javadoc & Dokka)
	elText := "module:java.base\njava.lang\njava.util\n"
	if d, ok := FormatWave2dDevTextDoc("javadoc_element_list_text", elText, nil, "https://docs.oracle.com/en/java/javase/21/docs/api/element-list"); !ok || !strings.Contains(d.Markdown, "java.lang") {
		t.Fatalf("javadoc_element_list_text failed: ok=%v d=%+v", ok, d)
	}
	dokkaText := "$dokka.format:html-v1\nkotlin\nkotlin.collections\n"
	if d, ok := FormatWave2dDevTextDoc("javadoc_element_list_text", dokkaText, nil, "https://kotlinlang.org/api/core/package-list"); !ok || !strings.Contains(d.Markdown, "Dokka") {
		t.Fatalf("javadoc_element_list_text Dokka failed: ok=%v d=%+v", ok, d)
	}

	// #175 chocolatey_xml OData Atom
	chocoXML := `<?xml version="1.0" encoding="utf-8"?><feed xmlns="http://www.w3.org/2005/Atom" xmlns:m="http://schemas.microsoft.com/ado/2007/08/dataservices/metadata" xmlns:d="http://schemas.microsoft.com/ado/2007/08/dataservices"><entry><m:properties><d:Id>git</d:Id><d:Version>2.56.1</d:Version><d:Title>Git</d:Title><d:IsLatestVersion>true</d:IsLatestVersion><d:Description>Distributed version control</d:Description></m:properties></entry></feed>`
	if d, ok := FormatWave2dDevTextDoc("chocolatey_xml", chocoXML, nil, "https://community.chocolatey.org/api/v2/Packages()"); !ok || !strings.Contains(d.Markdown, "2.56.1") {
		t.Fatalf("chocolatey_xml failed: ok=%v d=%+v", ok, d)
	}

	// #182 edge_cloud_changelog_xml (RSS 2.0 + Atom 1.0 + HTML reject)
	atomXML := `<?xml version="1.0" encoding="utf-8"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Vercel Changelog</title><entry><title>Fluid Compute GA</title><link href="https://vercel.com/changelog/fluid-compute"/><updated>2026-11-18T12:00:00Z</updated><summary>Faster serverless scaling.</summary></entry></feed>`
	if d, ok := FormatWave2dDevTextDoc("edge_cloud_changelog_xml", atomXML, nil, "https://vercel.com/atom"); !ok || !strings.Contains(d.Markdown, "Fluid Compute GA") {
		t.Fatalf("edge_cloud_changelog_xml Atom failed: ok=%v d=%+v", ok, d)
	}
	if _, htmlErr := FormatWave2dDevTextDoc("edge_cloud_changelog_xml", "<html><body>404</body></html>", nil, "https://vercel.com/atom"); htmlErr {
		t.Fatalf("edge_cloud_changelog_xml must reject HTML")
	}

	// #169 deps_dev_html rejects 1.6KB SPA shell
	if res := Wave2dDevRunHTML("deps_dev_html", `<!doctype html><html><head><title>deps.dev</title></head><body><div id="app"></div><noscript>Enable JS</noscript></body></html>`, "https://deps.dev/npm/express", "deps-dev"); res != nil {
		t.Fatalf("deps_dev_html must reject empty SPA shell")
	}

	// #171 docs-rs dslV2 rejects disallowed /releases & extracts crate SSR HTML
	if res, ok := ApplyDeclarativeHTMLExtractor(`<html><head><title>Releases</title></head><body><main><p>Recent crate releases list.</p></main></body></html>`, "https://docs.rs/releases", "", nil); ok || res != nil {
		t.Fatalf("docs-rs must reject /releases disallowed path")
	}
	if res, ok := ApplyDeclarativeHTMLExtractor(`<!doctype html><html><head><title>serde 1.0.229 - Docs.rs</title><meta name="description" content="Serialization framework"></head><body><main><h1>serde 1.0.229</h1><p class="crate-description">Serialization framework</p></main></body></html>`, "https://docs.rs/crate/serde/latest", "", nil); !ok || res == nil || !strings.Contains(res.Markdown, "serde 1.0.229") {
		t.Fatalf("docs-rs dslV2 failed: %+v", res)
	}

	// #172 readthedocs-sphinx, #173 javadoc-dokka, #179 api_docs_portal_html universal negative checks
	unrelatedHTML := `<!doctype html><html><head><title>Generic Storefront</title></head><body><main><h1>Coffee Mug</h1><p>Ceramic coffee mug for daily use.</p></main></body></html>`
	if res, ok := ApplyDeclarativeHTMLExtractor(unrelatedHTML, "https://shop.example.com/mug", "", nil); ok && res != nil && (res.ExtractorID == "readthedocs-sphinx" || res.ExtractorID == "javadoc-dokka" || res.ExtractorID == "api-docs-portals") {
		t.Fatalf("universal doc extractor must return nil on unrelated storefront HTML, got %+v", res)
	}
	if res := Wave2dDevRunHTML("api_docs_portal_html", unrelatedHTML, "https://shop.example.com/mug", ""); res != nil {
		t.Fatalf("api_docs_portal_html must return nil on unrelated storefront HTML")
	}

	// #174 cran_html & cocoapods_html
	cranHTML := `<!doctype html><html><head><meta name="citation_title" content="ggplot2: Create Elegant Data Visualisations"></head><body><h2>ggplot2</h2><p>Grammar of Graphics.</p><table><tr><td>Version:</td><td>4.0.4</td></tr><tr><td>Published:</td><td>2026-10-01</td></tr></table></body></html>`
	if res := Wave2dDevRunHTML("cran_html", cranHTML, "https://cran.r-project.org/web/packages/ggplot2/index.html", "lang-registry-pack"); res == nil || !strings.Contains(res.Markdown, "4.0.4") {
		t.Fatalf("cran_html failed: %+v", res)
	}
	podHTML := `<!doctype html><html><head><meta name="description" content="Elegant HTTP Networking in Swift"></head><body><h1>Alamofire <span>5.12.2</span></h1></body></html>`
	if res := Wave2dDevRunHTML("cocoapods_html", podHTML, "https://cocoapods.org/pods/Alamofire", "lang-registry-pack"); res == nil || !strings.Contains(res.Markdown, "5.12.2") {
		t.Fatalf("cocoapods_html failed: %+v", res)
	}

	// #178 mcp_directory_html tags trustTier=community & untrusted=true
	pulseHTML := `<!doctype html><html><head><title>PulseMCP Servers</title></head><body><h1>MCP Servers</h1><a href="/servers/github-mcp">GitHub MCP</a></body></html>`
	if res := Wave2dDevRunHTML("mcp_directory_html", pulseHTML, "https://www.pulsemcp.com/servers?q=github", "mcp-directories"); res == nil || len(res.Records) == 0 || res.Records[0]["trustTier"] != "community" || res.Records[0]["untrusted"] != true {
		t.Fatalf("mcp_directory_html must tag trustTier=community, untrusted=true: %+v", res)
	}

	// #181 replicate_html & civitai_html
	repHTML := `<!doctype html><html><head><title>Llama 3</title><script type="application/json">{"model":{"owner":"meta","name":"meta-llama-3-8b-instruct","description":"Llama 3 8B instruct model.","latest_version":{"id":"5a6809ca"}}}</script></head><body><h1>Llama 3</h1></body></html>`
	if res := Wave2dDevRunHTML("replicate_html", repHTML, "https://replicate.com/meta/meta-llama-3-8b-instruct", "model-hub-pack"); res == nil || !strings.Contains(res.Markdown, "5a6809ca") {
		t.Fatalf("replicate_html failed: %+v", res)
	}
	civHTML := `<!doctype html><html><head><title>Realistic Vision</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"trpcState":{"model":{"name":"Realistic Vision V6.0","type":"Checkpoint","creator":{"username":"SG_161222"},"modelVersions":[{"name":"V6.0 B1","baseModel":"SD 1.5","status":"Published","publishedAt":"2025-01-01T00:00:00Z"}]}}}}}</script></head><body><h1>Realistic Vision</h1></body></html>`
	if res := Wave2dDevRunHTML("civitai_html", civHTML, "https://civitai.com/models/4201/realistic-vision-v60-b1", "model-hub-pack"); res == nil || !strings.Contains(res.Markdown, "Realistic Vision V6.0") {
		t.Fatalf("civitai_html failed: %+v", res)
	}
	civGate := `<!doctype html><html><head><title>Civitai</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{}}}</script></head><body><p>You must be logged in to view this content.</p></body></html>`
	if res := Wave2dDevRunHTML("civitai_html", civGate, "https://civitai.com/models/4201", "model-hub-pack"); res != nil {
		t.Fatalf("civitai_html must reject login/NSFW gate shell")
	}
}

func TestWave2dDevModelHubSemverAndSnapcraftTurnstile(t *testing.T) {
	// 1. Rule 4: Replicate SHA-256 latest_version.id goes to versionId only, NEVER rec["version"]
	shaHash := "a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0"
	repHashHTML := `<!doctype html><html><head><title>Flux</title><script type="application/json">{"model":{"owner":"black-forest-labs","name":"flux-schnell","description":"Fast image model.","latest_version":{"id":"` + shaHash + `"}}}</script></head><body><h1>Flux</h1></body></html>`
	resRepHash := Wave2dDevRunHTML("replicate_html", repHashHTML, "https://replicate.com/black-forest-labs/flux-schnell", "model-hub-pack")
	if resRepHash == nil || len(resRepHash.Records) == 0 {
		t.Fatalf("expected replicate_html result for SHA-256 version")
	}
	if gotID := resRepHash.Records[0]["versionId"]; gotID != shaHash {
		t.Fatalf("expected versionId=%q, got %v", shaHash, gotID)
	}
	if v, hasVer := resRepHash.Records[0]["version"]; hasVer && v != "" {
		t.Fatalf("Rule 4 violated: SHA-256 hash must NOT populate version, got %v", v)
	}

	// Replicate with genuine semver populates both versionId and version
	repSemverHTML := `<!doctype html><html><head><title>Model</title><script type="application/json">{"model":{"owner":"acme","name":"demo","description":"Demo model.","latest_version":{"id":"v1.2.3"}}}</script></head><body><h1>Model</h1></body></html>`
	resRepSemver := Wave2dDevRunHTML("replicate_html", repSemverHTML, "https://replicate.com/acme/demo", "model-hub-pack")
	if resRepSemver == nil || len(resRepSemver.Records) == 0 || resRepSemver.Records[0]["version"] != "v1.2.3" {
		t.Fatalf("expected valid semver version=\"v1.2.3\", got %+v", resRepSemver)
	}

	// 2. Rule 4: Civitai omits non-semver version ("V6.0 B1") from rec["version"] and keeps it in versionName, while valid semver populates version
	civNonSemver := `<!doctype html><html><head><title>Realistic Vision</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"trpcState":{"model":{"name":"Realistic Vision V6.0","type":"Checkpoint","creator":{"username":"SG_161222"},"modelVersions":[{"name":"V6.0 B1","baseModel":"SD 1.5","status":"Published","publishedAt":"2025-01-01T00:00:00Z"}]}}}}}</script></head><body><h1>Realistic Vision</h1></body></html>`
	resCivNS := Wave2dDevRunHTML("civitai_html", civNonSemver, "https://civitai.com/models/4201", "model-hub-pack")
	if resCivNS == nil || len(resCivNS.Records) == 0 {
		t.Fatalf("expected civitai_html result")
	}
	if _, hasVer := resCivNS.Records[0]["version"]; hasVer {
		t.Fatalf("expected non-semver V6.0 B1 not to populate version, got %v", resCivNS.Records[0]["version"])
	}
	if resCivNS.Records[0]["versionName"] != "V6.0 B1" {
		t.Fatalf("expected versionName=\"V6.0 B1\", got %v", resCivNS.Records[0]["versionName"])
	}

	civSemver := `<!doctype html><html><head><title>Demo</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"trpcState":{"model":{"name":"Demo Model","type":"Checkpoint","creator":{"username":"alice"},"modelVersions":[{"name":"2.1.0","baseModel":"SDXL","status":"Published","publishedAt":"2026-01-01T00:00:00Z"}]}}}}}</script></head><body><h1>Demo</h1></body></html>`
	resCivSem := Wave2dDevRunHTML("civitai_html", civSemver, "https://civitai.com/models/999", "model-hub-pack")
	if resCivSem == nil || len(resCivSem.Records) == 0 || resCivSem.Records[0]["version"] != "2.1.0" {
		t.Fatalf("expected valid semver version=\"2.1.0\", got %+v", resCivSem)
	}

	// 3. Snapcraft >32KB page with footer/report cf-turnstile widget extracts while small Turnstile challenge shell rejects
	snapBodyPad := strings.Repeat("<p>Firefox snap package details and confinement info.</p>", 800)
	snapFullHTML := `<!doctype html><html><head><title>Install Firefox on Linux | Snap Store</title><script type="application/ld+json">{"@type":"SoftwareApplication","name":"firefox","softwareVersion":"146.0","description":"Mozilla Firefox web browser."}</script></head><body><main><h1>firefox</h1>` + snapBodyPad + `<div class="cf-turnstile" data-sitekey="abc"></div></main></body></html>`
	resSnap := Wave2dDevRunHTML("snapcraft_html", snapFullHTML, "https://snapcraft.io/firefox", "os-package-pack")
	if resSnap == nil || !strings.Contains(resSnap.Title, "firefox") {
		t.Fatalf("expected full >32KB Snapcraft page with modal cf-turnstile to extract, got %+v", resSnap)
	}
	snapChallenge := `<!doctype html><html><head><title>Verify you are human</title></head><body><div class="cf-turnstile" data-sitekey="abc"></div><p>Checking browser</p></body></html>`
	if resChal := Wave2dDevRunHTML("snapcraft_html", snapChallenge, "https://snapcraft.io/firefox", "os-package-pack"); resChal != nil {
		t.Fatalf("expected small Turnstile challenge shell to be rejected, got %+v", resChal)
	}
}
