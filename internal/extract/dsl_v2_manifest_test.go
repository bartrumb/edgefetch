package extract

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCompiledManifestMatchOrderUnchanged(t *testing.T) {
	rawCompiled, err := EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("ReadFile(manifests/compiled.json): %v", err)
	}
	var bundle compiledManifestBundle
	dec := json.NewDecoder(bytes.NewReader(rawCompiled))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		t.Fatalf("Decode compiled.json: %v", err)
	}

	if len(bundle.Manifests) != 442 {
		t.Fatalf("expected 442 manifests in compiled.json, got %d", len(bundle.Manifests))
	}

	twinRoutes := 0
	htmlRoutes := 0
	for i := range bundle.Manifests {
		m := &bundle.Manifests[i]
		if i > 0 {
			prevKey := bundle.Manifests[i-1].ID + ".yaml"
			curKey := m.ID + ".yaml"
			if prevKey >= curKey {
				t.Fatalf("manifest order violation at index %d: %q must sort before %q", i, bundle.Manifests[i-1].ID, m.ID)
			}
		}
		if len(m.Routes) > 0 {
			twinRoutes += len(m.Routes)
		} else if m.Match != nil && m.Twin != nil && (m.Extract != nil || m.DSLV2 != nil || m.Uses != "") {
			twinRoutes++
		}
		htmlRoutes += len(m.HTMLRoutes)
	}

	// 670 = 663 + 5 pinned-version package-registry twin routes + 2 parameterized NIH RePORTER search twin routes.
	if twinRoutes != 670 {
		t.Fatalf("expected 670 twin routes in compiled.json, got %d", twinRoutes)
	}
	// 385 = 400 after removing the 16 broken/blocked/robots adapters recorded in docs/adapters/removed-adapters.json (net -15 html routes).
	if htmlRoutes != 385 {
		t.Fatalf("expected 385 htmlRoutes in compiled.json, got %d", htmlRoutes)
	}

	// Compare every exampleUrls entry across all 491 adapters against the v2.8.42 compiled.json match order.
	gzBytes, err := os.ReadFile(filepath.Join("testdata", "v2_8_42_compiled.json.gz"))
	if err != nil {
		t.Fatalf("ReadFile(testdata/v2_8_42_compiled.json.gz): %v", err)
	}
	gzReader, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader(v2_8_42_compiled.json.gz): %v", err)
	}
	defer gzReader.Close()

	var v42Bundle compiledManifestBundle
	// The snapshot still has fields that manifests no longer have; only its match rules count here.
	if err := json.NewDecoder(gzReader).Decode(&v42Bundle); err != nil {
		t.Fatalf("Decode v2.8.42 compiled.json: %v", err)
	}
	rawRemoved, err := os.ReadFile(filepath.Join("..", "..", "docs", "adapters", "removed-adapters.json"))
	if err != nil {
		t.Fatalf("ReadFile(removed-adapters.json): %v", err)
	}
	var removedReg struct {
		Removed []struct {
			ID string `json:"id"`
		} `json:"removed"`
	}
	if err := json.Unmarshal(rawRemoved, &removedReg); err != nil {
		t.Fatalf("Decode removed-adapters.json: %v", err)
	}
	removedSinceV42 := make(map[string]bool, len(removedReg.Removed))
	for _, r := range removedReg.Removed {
		removedSinceV42[r.ID] = true
	}

	addedSinceV42 := map[string]bool{"github-repo": true}
	var v42Kept []DeclarativeAdapterManifest
	removedExampleURLs := make(map[string]bool)
	for i := range v42Bundle.Manifests {
		if removedSinceV42[v42Bundle.Manifests[i].ID] {
			for _, u := range v42Bundle.Manifests[i].ExampleURLs {
				removedExampleURLs[u] = true
			}
			continue
		}
		v42Kept = append(v42Kept, v42Bundle.Manifests[i])
	}
	var currentV42IDs []string
	for i := range bundle.Manifests {
		if !addedSinceV42[bundle.Manifests[i].ID] {
			currentV42IDs = append(currentV42IDs, bundle.Manifests[i].ID)
		}
	}
	if len(v42Kept) != len(currentV42IDs) {
		t.Fatalf("v2.8.42 kept manifest count %d != current non-added %d", len(v42Kept), len(currentV42IDs))
	}

	regV42 := &declarativeRegistry{
		byHost: make(map[string][]*DeclarativeAdapterManifest),
	}
	seenV42 := make(map[string]bool)
	twinsV42 := make(map[string]string)
	for i := range v42Kept {
		if v42Kept[i].ID != currentV42IDs[i] {
			t.Fatalf("manifest order changed vs v2.8.42 at index %d: v2.8.42=%q vs current=%q", i, v42Kept[i].ID, currentV42IDs[i])
		}
		if err := registerManifestInRegistry(regV42, &v42Kept[i], seenV42, twinsV42); err != nil {
			t.Fatalf("registerManifestInRegistry(v2.8.42[%d] %s): %v", i, v42Kept[i].ID, err)
		}
	}

	regCur := loadRegistry()
	opts := AdapterWhereOptions{}
	symbols := goFormatterSymbols("")

	seenExampleURLs := make(map[string]bool)
	var exampleURLs []string
	for i := range v42Kept {
		for _, u := range v42Kept[i].ExampleURLs {
			if !seenExampleURLs[u] && !removedExampleURLs[u] {
				seenExampleURLs[u] = true
				exampleURLs = append(exampleURLs, u)
			}
		}
	}
	for i := range bundle.Manifests {
		for _, u := range bundle.Manifests[i].ExampleURLs {
			if !seenExampleURLs[u] {
				seenExampleURLs[u] = true
				exampleURLs = append(exampleURLs, u)
			}
		}
	}

	// Reviewed, intentional match changes since v2.8.42: example URL -> the winning twin adapter it must now resolve to.
	// Every other example URL must still match exactly as it did in v2.8.42.
	intendedTwinChanges := map[string]string{
		"https://reverb.com/marketplace?query=fender+stratocaster":            "reverb", // new marketplace search twin
		"https://www.governmentjobs.com/SearchEngine/JobsFeed?agency=seattle": "neogov", // /careers/{agency}/rss was retired upstream
		"https://www.governmentjobs.com/careers/lacounty":                     "neogov", // the careers page loads its jobs by script
		"https://www.schooljobs.com/careers/lausd":                            "neogov",
		// a Federal Register search came back as raw JSON; the new search route lists it.
		"https://www.federalregister.gov/api/v1/documents.json?conditions%5Bterm%5D=electric+bicycle&per_page=3": "federal-register",
		// new github-repo adapter resolves GitHub repository and issue pages to api.github.com.
		"https://github.com/bartrumb/edgefetch": "github-repo",
		"https://github.com/golang/go/issues/1": "github-repo",
		// pinned-version Hex.pm route resolves /packages/{pkg}/{ver} to hex.pm/api/packages/{pkg}/releases/{ver}.
		"https://hex.pm/packages/phoenix/1.7.10": "hex-pm",
	}
	// Reviewed twin removals since v2.8.42: these example URLs must now resolve to no twin; the rest of the match is
	// unchanged.
	intendedNoTwin := map[string]bool{
		// The board's guid is not the feed's key (HTTP 500), and the page lists every job.
		"https://recruiting.paylocity.com/Recruiting/Jobs/All/cfe0e892-760a-4f34-b732-e6d0be968d4f": true,
		// FedEx tracking POST route requires an explicit ?trackingNumber= query parameter instead of a hardcoded sample.
		"https://apis.fedex.com/track/v1/trackingnumbers": true,
	}
	// Reviewed, intentional HTML-chain changes since v2.8.42: example URL -> the adapter IDs its current matched HTML
	// chain must start with. Twin resolution and host candidates must still match v2.8.42 exactly.
	intendedHTMLChainPrefix := map[string][]string{
		// misskey.io disallows /api in robots.txt, so the note twin never runs and the new
		// fediverse-pack-misskey-note meta route matches ahead of the generic fediverse-pack HTML route.
		"https://misskey.io/notes/au4n1wud00cl0t3s": {"fediverse-pack", "fediverse-pack"},
		// A College Scorecard school profile is a script shell, so the new /school/ route
		// (school name and keyed API pointer) matches ahead of the generic college-scorecard HTML route.
		"https://collegescorecard.ed.gov/school/?166027-Harvard-University": {"college-scorecard", "college-scorecard"},
	}

	// Reviewed changes of an adapter's own example hosts since v2.8.42: example URL -> its host candidates now. The listed
	// adapters move to or from the front of the HTML chain; nothing else about the match may change.
	intendedHostCandidates := map[string][]string{
		"https://learn.openapis.org/":                          nil,                                        // a guide, not an API reference: api-docs-portals no longer reads it
		"https://petstore.swagger.io/":                         {"api-docs-portals"},                       // the new Swagger UI example
		"https://gist.github.com/octocat/6cad326836d38bd3a7ae": {"github-gist", "github-repo", "osv-ghsa"}, // github-repo shares github.com (disjoint paths)
		"https://github.com/advisories/GHSA-jfh8-c2jp-5v3q":    {"github-repo", "osv-ghsa", "github-gist"}, // github-repo reserves /advisories so osv-ghsa still wins
		"https://github.com/.well-known/security.txt":          {"github-repo", "osv-ghsa", "github-gist"}, // security-txt twin still wins
	}

	var changed []string
	for _, exURL := range exampleURLs {
		if wantTwin, ok := intendedTwinChanges[exURL]; ok {
			repCur, errCur := whereAdapterByURL(exURL, regCur, symbols, opts)
			if errCur != nil || repCur.WinningTwin == nil || repCur.WinningTwin.AdapterID != wantTwin {
				changed = append(changed, exURL+": intended winningTwin "+wantTwin+" not resolved")
			}
			continue
		}
		repV42, errV42 := whereAdapterByURL(exURL, regV42, symbols, opts)
		repCur, errCur := whereAdapterByURL(exURL, regCur, symbols, opts)
		if (errV42 != nil) != (errCur != nil) {
			changed = append(changed, exURL+": error mismatch")
			continue
		}
		if errV42 != nil {
			continue
		}

		var hostsV42, hostsCur []string
		for _, hc := range repV42.HostCandidates {
			hostsV42 = append(hostsV42, hc.AdapterID)
		}
		for _, hc := range repCur.HostCandidates {
			hostsCur = append(hostsCur, hc.AdapterID)
		}

		twinV42, twinCur := "", ""
		if repV42.WinningTwin != nil {
			twinV42 = repV42.WinningTwin.AdapterID
		}
		if repCur.WinningTwin != nil {
			twinCur = repCur.WinningTwin.AdapterID
		}

		var htmlV42, htmlCur []string
		for _, hr := range repV42.HTMLCandidateChain {
			if hr.Matched {
				htmlV42 = append(htmlV42, hr.AdapterID)
			}
		}
		for _, hr := range repCur.HTMLCandidateChain {
			if hr.Matched {
				htmlCur = append(htmlCur, hr.AdapterID)
			}
		}

		if intendedNoTwin[exURL] {
			if twinCur != "" {
				changed = append(changed, exURL+": intended no winningTwin, got "+twinCur)
			}
			twinV42 = twinCur
		}
		if want, ok := intendedHostCandidates[exURL]; ok {
			if !slices.Equal(hostsCur, want) || twinV42 != twinCur {
				changed = append(changed, exURL+": intended hostCandidates "+strings.Join(want, "->")+" not resolved: "+strings.Join(hostsCur, "->"))
			}
			moved := func(id string) bool { return slices.Contains(hostsV42, id) || slices.Contains(hostsCur, id) }
			htmlV42, htmlCur = slices.DeleteFunc(htmlV42, moved), slices.DeleteFunc(htmlCur, moved)
			hostsV42 = hostsCur
		}
		if prefix, ok := intendedHTMLChainPrefix[exURL]; ok {
			// The where-report chain is capped, so compare the shared overlap after the new leading route.
			okChain := len(htmlV42) > 0 && len(htmlCur) >= len(prefix) && reflect.DeepEqual(htmlCur[:len(prefix)], prefix)
			if okChain {
				tail, want := htmlCur[len(prefix):], htmlV42[1:]
				n := min(len(tail), len(want))
				okChain = reflect.DeepEqual(tail[:n], want[:n])
			}
			if !okChain {
				changed = append(changed, exURL+": intended htmlChain prefix "+strings.Join(prefix, "->")+" not resolved: "+strings.Join(htmlCur, "->"))
			}
			htmlCur = htmlV42
		}
		if !reflect.DeepEqual(hostsV42, hostsCur) || twinV42 != twinCur || !reflect.DeepEqual(htmlV42, htmlCur) {
			changed = append(changed,
				exURL+": hostCandidates "+strings.Join(hostsV42, "->")+" vs "+strings.Join(hostsCur, "->")+
					" | winningTwin "+twinV42+" vs "+twinCur+
					" | htmlChain "+strings.Join(htmlV42, "->")+" vs "+strings.Join(htmlCur, "->"),
			)
		}
	}

	t.Logf("Verified %d unique exampleUrls across 442 manifests against v2.8.42 match order: changed=%d", len(exampleURLs), len(changed))
	if len(changed) > 0 {
		t.Fatalf("matching adapter order changed vs v2.8.42 on %d URL(s):\n%s", len(changed), strings.Join(changed, "\n"))
	}
}

func TestDSLV2ManifestTwinAndHTMLRoutesEndToEnd(t *testing.T) {
	singleYAML := `
id: demo-v2-single
name: Demo V2 Single Twin
category: developer
dsl: 2
description: Verifies top-level single-route dsl:2 + dslV2 execution and sanitization.
domains:
  - demo-v2.example.com
exampleUrls:
  - https://demo-v2.example.com/pkg/alpha
match:
  exactSegments: true
  pathSegments:
    - pkg
    - param: pkg
      charset: slug
      minLen: 1
      maxLen: 64
twin:
  fetchUrl: https://demo-v2.example.com/api/pkg/{pkg}.json
  kind: json
  accept: application/json
dslV2:
  guard:
    requireFields: [name]
  source:
    kind: json
  vars:
    name:
      paths: [name]
      trim: true
    version:
      paths: [version]
      trim: true
    price:
      paths: [priceCents]
      steps:
        - op: formatCurrency
          currency:
            currency: USD
            scale: 0.01
    homepage:
      paths: [homepage]
      requireHttps: true
  emit:
    titleTemplate: "{name} {version}"
    bullets:
      - label: Price
        template: "{price}"
        whenVar: price
    linksVars: [homepage]
`
	singleManifest, err := ParseDeclarativeYAMLManifest([]byte(singleYAML))
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(singleYAML): %v", err)
	}
	singleDoc, ok := FormatTwinOnManifest(
		singleManifest,
		"https://demo-v2.example.com/pkg/alpha",
		`{"name":"Alpha <script>bad()</script>","version":"2.1.0","priceCents":1299,"homepage":"https://demo-v2.example.com/docs"}`,
		"https://demo-v2.example.com/pkg/alpha",
	)
	if !ok || singleDoc == nil {
		t.Fatal("expected FormatTwinOnManifest(singleManifest) to succeed")
	}
	if !strings.Contains(singleDoc.Markdown, "$12.99") || strings.Contains(singleDoc.Markdown, "<script>") {
		t.Fatalf("unexpected singleDoc markdown:\n%s", singleDoc.Markdown)
	}
	if len(singleDoc.Links) != 1 || singleDoc.Links[0] != "https://demo-v2.example.com/docs" {
		t.Fatalf("unexpected singleDoc links: %#v", singleDoc.Links)
	}

	multiYAML := `
id: demo-v2-multi
name: Demo V2 Multi Route
category: developer
dsl: 2
description: Verifies routes[].dslV2 and htmlRoutes[] mode=dsl_v2 end-to-end.
domains:
  - multi-v2.example.com
exampleUrls:
  - https://multi-v2.example.com/releases
  - https://multi-v2.example.com/spec/item-1
routes:
  - match:
      exactSegments: true
      pathSegments: [releases]
    twin:
      id: demo-v2-releases
      fetchUrl: https://multi-v2.example.com/api/releases.json
      kind: json
      accept: application/json
    dslV2:
      source:
        kind: json
      vars:
        repo:
          paths: [repo]
      emit:
        titleTemplate: "{repo} Releases"
        sections:
          - heading: Releases
            arrayPath: items
            sort:
              - field: version
                dir: desc
            itemVars:
              ver:
                paths: [version]
              date:
                paths: [publishedAt]
                steps:
                  - op: formatDate
                    date:
                      output: isoDate
              url:
                paths: [url]
            columns:
              - header: Version
                template: "` + "`{ver}`" + `"
              - header: Date
                template: "{date}"
            collectLinkVars: [url]
            recordFields:
              version: "{ver}"
              date: "{date}"
        pagination:
          totalPath: total
htmlRoutes:
  - id: demo-v2-html
    match:
      exactSegments: true
      pathSegments:
        - spec
        - param: slug
          charset: slug
          minLen: 1
          maxLen: 64
    mode: dsl_v2
    dslV2:
      guard:
        rejectNegativeShell: true
        requireVars: [title]
      source:
        kind: html
        html:
          tables:
            specs:
              css: "table.specs"
              mode: kv
      vars:
        title:
          cssText: ["h1"]
          trim: true
        body:
          cssHtmlToMd: ["article.desc"]
      emit:
        titleTemplate: "{title}"
        kvTables:
          - heading: Specifications
            path: specs
        bodyVar: body
        linkTemplates:
          - "https://multi-v2.example.com/spec/{slug}"
          - "javascript:alert(1)"
`
	multiManifest, err := ParseDeclarativeYAMLManifest([]byte(multiYAML))
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(multiYAML): %v", err)
	}
	if err := ValidateDeclarativeManifests([]DeclarativeAdapterManifest{*singleManifest, *multiManifest}); err != nil {
		t.Fatalf("ValidateDeclarativeManifests: %v", err)
	}

	twinDoc, ok := FormatTwinOnManifest(
		multiManifest,
		"https://multi-v2.example.com/releases",
		`{"repo":"edgefetch","total":5,"items":[{"version":"1.0.0","publishedAt":"2026-01-02T00:00:00Z","url":"https://multi-v2.example.com/r/1"},{"version":"2.0.0","publishedAt":"2026-03-10T00:00:00Z","url":"http://127.0.0.1/private"}]}`,
		"https://multi-v2.example.com/releases",
	)
	if !ok || twinDoc == nil {
		t.Fatal("expected FormatTwinOnManifest(multiManifest) to succeed")
	}
	if !strings.Contains(twinDoc.Markdown, "| `2.0.0` | 2026-03-10 |") {
		t.Fatalf("expected sorted + formatted table in twinDoc:\n%s", twinDoc.Markdown)
	}
	if len(twinDoc.Records) != 2 || twinDoc.Records[0]["version"] != "2.0.0" {
		t.Fatalf("unexpected twinDoc records: %#v", twinDoc.Records)
	}
	if twinDoc.Total == nil || *twinDoc.Total != 5 || twinDoc.Truncated == nil || !*twinDoc.Truncated {
		t.Fatalf("expected pagination total=5 truncated=true, got total=%v truncated=%v", twinDoc.Total, twinDoc.Truncated)
	}
	if len(twinDoc.Links) != 1 || twinDoc.Links[0] != "https://multi-v2.example.com/r/1" {
		t.Fatalf("expected private HTTP link filtered out, got: %#v", twinDoc.Links)
	}

	htmlPayload := `<!doctype html><html><head><title>Widget Spec</title></head><body><h1>Widget Pro</h1><table class="specs"><tr><th>Weight</th><td>250 g</td></tr><tr><th>Voltage</th><td>36 V</td></tr></table><article class="desc"><p>Clean <strong>HTML</strong> spec <script>evil()</script> <a href="javascript:alert(1)">bad</a>.</p></article></body></html>`
	htmlRes, ok := ExtractHTMLOnManifest(
		multiManifest,
		htmlPayload,
		"https://multi-v2.example.com/spec/item-1",
		"",
		nil,
	)
	if !ok || htmlRes == nil {
		t.Fatal("expected ExtractHTMLOnManifest(multiManifest) to succeed")
	}
	if htmlRes.Title != "Widget Pro" {
		t.Fatalf("expected Title=\"Widget Pro\", got %q", htmlRes.Title)
	}
	if !strings.Contains(htmlRes.Markdown, "| Weight | 250 g |") || strings.Contains(htmlRes.Markdown, "<script>") || strings.Contains(htmlRes.Markdown, "javascript:") {
		t.Fatalf("unexpected htmlRes markdown:\n%s", htmlRes.Markdown)
	}
	if len(htmlRes.Links) != 1 || htmlRes.Links[0] != "https://multi-v2.example.com/spec/item-1" {
		t.Fatalf("unexpected htmlRes links: %#v", htmlRes.Links)
	}
}

func TestManifestRouteUsesValidationAndExecution(t *testing.T) {
	validUsesYAML := `
id: fmt-uses-ok
name: Route Uses Manifest
category: public-records
description: Declares a Go formatter directly via route-level uses.
domains:
  - fmt-uses.example.gov
exampleUrls:
  - https://fmt-uses.example.gov/bill/1
routes:
  - match:
      exactSegments: true
      pathSegments: [bill, "1"]
    twin:
      fetchUrl: https://fmt-uses.example.gov/api/bill/1.json
      kind: json
      accept: application/json
    uses: legacy/sec_xbrl_frames_json
htmlRoutes:
  - id: fmt-uses-html
    match:
      pathPrefix: /bill/
    uses: legacy/taleo_full_html
`
	m, err := ParseDeclarativeYAMLManifest([]byte(validUsesYAML))
	if err != nil {
		t.Fatalf("expected valid route-level uses YAML to pass, got: %v", err)
	}
	doc, ok := FormatTwinOnManifest(
		m,
		"https://fmt-uses.example.gov/bill/1",
		`{"taxonomy":"us-gaap","tag":"Revenues","ccp":"CY2025Q1","uom":"USD","label":"Revenues","pts":1,"data":[{"accn":"0000000001-25-000001","cik":1,"entityName":"Example Water Company","loc":"US-CA","start":"2025-01-01","end":"2025-03-31","val":1200}]}`,
		"https://fmt-uses.example.gov/bill/1",
	)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Example Water Company") {
		t.Fatalf("expected route-level uses twin execution to format, got ok=%v doc=%#v", ok, doc)
	}

	// Mutual exclusion: twin route cannot set both uses and extract
	bothUsesAndExtractYAML := validUsesYAML + ""
	bothUsesAndExtractYAML = strings.Replace(
		bothUsesAndExtractYAML,
		"    uses: legacy/sec_xbrl_frames_json",
		"    uses: legacy/sec_xbrl_frames_json\n    extract:\n      titleTemplate: Bill",
		1,
	)
	if _, err := ParseDeclarativeYAMLManifest([]byte(bothUsesAndExtractYAML)); err == nil || !strings.Contains(err.Error(), "mutual exclusion") {
		t.Fatalf("expected uses + extract to fail mutual exclusion, got: %v", err)
	}

	// Mutual exclusion: htmlRoutes[] item cannot set both uses and mode
	bothUsesAndModeYAML := strings.Replace(
		validUsesYAML,
		"    uses: legacy/taleo_full_html",
		"    mode: dom\n    uses: legacy/taleo_full_html",
		1,
	)
	if _, err := ParseDeclarativeYAMLManifest([]byte(bothUsesAndModeYAML)); err == nil || !strings.Contains(err.Error(), "never both") {
		t.Fatalf("expected htmlRoutes uses + mode to fail mutual exclusion, got: %v", err)
	}

	// Non-legacy uses requires justification
	missingJustificationYAML := strings.Replace(validUsesYAML, "uses: legacy/sec_xbrl_frames_json", "uses: self/custom_binary", 1)
	if _, err := ParseDeclarativeYAMLManifest([]byte(missingJustificationYAML)); err == nil || !strings.Contains(err.Error(), "justification") {
		t.Fatalf("expected self/ formatter without justification to fail, got: %v", err)
	}

	// Invalid uses prefix rejected
	badUsesYAML := strings.Replace(validUsesYAML, "uses: legacy/sec_xbrl_frames_json", "uses: invalidprefix/foo", 1)
	if _, err := ParseDeclarativeYAMLManifest([]byte(badUsesYAML)); err == nil || !strings.Contains(err.Error(), ".uses") {
		t.Fatalf("expected invalid uses prefix to fail, got: %v", err)
	}

	// A name no Go formatter has
	unknownLegacyYAML := strings.Replace(validUsesYAML, "uses: legacy/sec_xbrl_frames_json", "uses: legacy/no_such_mode_xyz", 1)
	if _, err := ParseDeclarativeYAMLManifest([]byte(unknownLegacyYAML)); err == nil || !strings.Contains(err.Error(), "names no Go formatter") {
		t.Fatalf("expected an unknown formatter name to fail, got: %v", err)
	}
}
