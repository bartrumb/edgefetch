package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// DSL v2 Batch 43 HTML parity suite: 26,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// verifying 100% byte-for-byte fixture parity and mutation resilience across all 26 Wave 3 HTML modes in
// wave3_scholarly (13), wave3_trade (8), and wave3_community (5).

type batch43HTMLSeed struct {
	html string
	url  string
}

type batch43ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	legacyRun  func(rawHTML, targetURL string) *DeclarativePostFetchResult
	dslRun     func(rawHTML, targetURL string) *DeclarativePostFetchResult
}

func batch43NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil, false
	}
	clean := sanitizePostFetchResultDeclHTML(res)
	if clean == nil || strings.TrimSpace(clean.Markdown) == "" {
		return nil, false
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func loadBatch43Seeds(t *testing.T, adapterDir string) []batch43HTMLSeed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	var seeds []batch43HTMLSeed
	for _, f := range files {
		if isLegacyDefectFixture(f) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read fixture %s: %v", f, err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
			Negatives   []struct {
				FinalURL string `json:"finalUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal %s: %v", f, err)
		}
		if fx.Mode == "html" {
			seeds = append(seeds, batch43HTMLSeed{html: fx.MockPayload, url: fx.InputURL})
			for _, neg := range fx.Negatives {
				u := neg.FinalURL
				if u == "" {
					u = fx.InputURL
				}
				seeds = append(seeds, batch43HTMLSeed{html: neg.Payload, url: u})
			}
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("no HTML seeds found for %s", adapterDir)
	}
	return seeds
}

var batch43MutationTitles = []string{
	"<title>404 Page Not Found</title>",
	"<title>Scheduled Maintenance</title>",
	"<title>Just a moment...</title>",
	"<title>Search</title>",
	"<title>Valid Overview | Portal</title>",
}

func mutateBatch43Seed(rng *rand.Rand, base batch43HTMLSeed) (string, string) {
	html := base.html
	u := base.url
	ops := 1 + rng.Intn(3)
	for i := 0; i < ops; i++ {
		switch rng.Intn(8) {
		case 0:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<script"); a >= 0 {
				if b := strings.Index(low[a:], "</script>"); b >= 0 {
					html = html[:a] + html[a+b+9:]
				}
			}
		case 1:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<h1"); a >= 0 {
				if b := strings.Index(low[a:], "</h1>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 2:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<meta"); a >= 0 {
				if b := strings.Index(low[a:], ">"); b >= 0 {
					html = html[:a] + html[a+b+1:]
				}
			}
		case 3:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<table"); a >= 0 {
				if b := strings.Index(low[a:], "</table>"); b >= 0 {
					html = html[:a] + html[a+b+8:]
				}
			}
		case 4:
			snip := batch43MutationTitles[rng.Intn(len(batch43MutationTitles))]
			low := strings.ToLower(html)
			if a := strings.Index(low, "<title>"); a >= 0 {
				if b := strings.Index(low[a:], "</title>"); b >= 0 {
					html = html[:a] + snip + html[a+b+8:]
				}
			}
		case 5:
			suffixes := []string{"", "/404", "/error", "/page-not-found", "/login"}
			if parsedU, err := url.Parse(u); err == nil && parsedU.Host != "" {
				suf := suffixes[rng.Intn(len(suffixes))]
				if suf != "" {
					parsedU.Path = suf
				}
				u = parsedU.String()
			}
		case 6:
			shells := []string{
				"",
				"plain text without angle brackets",
				`<html><head><title>Just a moment...</title></head><body><div id="root"></div></body></html>`,
				`<!doctype html><html><head><title>Loading</title></head><body><div id="app"></div></body></html>`,
				`<!doctype html><html><head><title>403 Forbidden</title></head><body><h1>Access Denied</h1></body></html>`,
			}
			html = shells[rng.Intn(len(shells))]
		case 7:
			low := strings.ToLower(html)
			if idx := strings.Index(low, "</body>"); idx >= 0 && len(html) < 32768 {
				html = html[:idx] + "\n<!-- comment -->\n" + html[idx:]
			}
		}
	}
	return html, u
}

func batch43AllModes() []batch43ModeSpec {
	runSch := func(mode, dir string) batch43ModeSpec {
		id := wave3ScholarlyDefaultExtractorID(mode)
		return batch43ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB43ScholarlyRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3ScholarlyRunHTML(mode, h, u, id) },
		}
	}
	runTrd := func(mode, dir string) batch43ModeSpec {
		id := wave3TradeDefaultExtractorID(mode)
		return batch43ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB43TradeRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3TradeRunHTML(mode, h, u, id) },
		}
	}
	runCom := func(mode, dir string) batch43ModeSpec {
		id := wave3CommDefaultExtractorID(mode)
		return batch43ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB43CommunityRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3CommunityRunHTML(mode, h, u, id) },
		}
	}
	return []batch43ModeSpec{
		runSch("nih_reporter_html", "research-health/nih-reporter"),
		runSch("nsf_awards_html", "research-health/nsf-awards"),
		runSch("biorxiv_medrxiv_html", "research-health/biorxiv-medrxiv"),
		runSch("core_ac_html", "research-health/core-ac"),
		runSch("doe_osti_html", "research-health/doe-osti"),
		runSch("nasa_ads_html", "research-health/nasa-ads"),
		runSch("semantic_scholar_html", "research-health/semantic-scholar"),
		runSch("datacite_html", "research-health/datacite"),
		runSch("unpaywall_html", "research-health/unpaywall"),
		runSch("orcid_html", "research-health/orcid"),
		runSch("ror_html", "research-health/ror"),
		runSch("dblp_html", "research-health/dblp"),
		runSch("research_repo_pack_html", "research-health/research-repo-pack"),
		runTrd("ofac_html", "public-records/ofac-sdn"),
		runTrd("trade_gov_csl_html", "public-records/trade-gov-csl"),
		runTrd("usitc_hts_html", "public-records/usitc-hts"),
		runTrd("cbp_cross_html", "public-records/cbp-cross-rulings"),
		runTrd("census_foreign_trade_html", "public-records/census-foreign-trade"),
		runTrd("ustr_301_html", "public-records/ustr-301"),
		runTrd("bis_entity_list_html", "public-records/bis-entity-list"),
		runTrd("import_alerts_fda_aphis_html", "public-records/import-alerts-aphis-fda"),
		runCom("wild_apricot_html", "commerce-social/wild-apricot"),
		runCom("association_ams_html", "commerce-social/association-ams-pack"),
		runCom("bikereg_usacycling_html", "commerce-social/bikereg-usacycling"),
		runCom("lemmy_html", "commerce-social/lemmy"),
		runCom("fediverse_pack_html", "commerce-social/fediverse-pack"),
	}
}

func TestBatch43HTMLParityAndDiffFuzz26000(t *testing.T) {
	specs := batch43AllModes()
	if len(specs) != 26 {
		t.Fatalf("expected 26 Batch 43 HTML modes, got %d", len(specs))
	}
	for idx, sp := range specs {
		sp := sp
		seedVal := int64(43000 + idx)
		t.Run(sp.mode, func(t *testing.T) {
			seeds := batch43LegacyComparableSeeds(sp.mode, loadBatch43Seeds(t, sp.adapterDir))
			// 1. Exact byte-for-byte parity on every recorded HTML fixture & negativeCase
			for sIdx, sd := range seeds {
				wantBytes, wantOK := batch43NormalizeResult(sp.legacyRun(sd.html, sd.url))
				gotBytes, gotOK := batch43NormalizeResult(sp.dslRun(sd.html, sd.url))
				if wantOK != gotOK || !bytes.Equal(wantBytes, gotBytes) {
					t.Fatalf("[%s seed#%d url=%s] byte parity mismatch:\nlegacy (ok=%v): %s\ndslV2  (ok=%v): %s",
						sp.mode, sIdx, sd.url, wantOK, string(wantBytes), gotOK, string(gotBytes))
				}
			}
			// 2. 1,000 deterministic differential HTML mutation trials (panic-freedom + security rejection parity)
			rng := rand.New(rand.NewSource(seedVal))
			trials := 1000
			if extractRaceSlowdown > 1 {
				trials = max(250, trials/extractRaceSlowdown)
			}
			for trial := 0; trial < trials; trial++ {
				base := seeds[trial%len(seeds)]
				mutHTML, mutURL := mutateBatch43Seed(rng, base)
				_, legOK := batch43NormalizeResult(sp.legacyRun(mutHTML, mutURL))
				gotBytes, dslOK := batch43NormalizeResult(sp.dslRun(mutHTML, mutURL))
				if !legOK && dslOK {
					// Ensure DSL never accepts an obvious error/challenge shell that legacy rejected
					lowU := strings.ToLower(mutURL)
					lowH := strings.ToLower(mutHTML)
					if strings.Contains(lowU, "/404") || strings.Contains(lowU, "/error") || strings.Contains(lowU, "/login") ||
						strings.Contains(lowH, "403 forbidden") || strings.Contains(lowH, "just a moment...") ||
						strings.Contains(lowH, "<title>404 ") || strings.Contains(lowH, "<title>scheduled maintenance</title>") {
						t.Fatalf("[%s trial#%d] DSL accepted negative shell rejected by legacy (url=%s): %s",
							sp.mode, trial, mutURL, string(gotBytes))
					}
				}
			}
		})
	}
}

const wave3ScholarlyMaxRecords = 25

func wave3ScholarlyTruncateDesc(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 260 {
		return s
	}
	cut := sliceRunesMax(s, 260)
	if len(cut) < len(s) {
		return strings.TrimSpace(cut) + "..."
	}
	return s
}

var (
	wave3ScholarlyRxDOI   = newLazyRegexp(`^10\.\d{4,9}/\S+$`)
	wave3ScholarlyRxORCID = newLazyRegexp(`^0000-\d{4}-\d{4}-\d{3}[\dX]$`)
	wave3ScholarlyRxROR   = newLazyRegexp(`^0[a-z0-9]{6}\d{2}$`)
)

var wave3ScholarlyTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "401", "403", "429", "forbidden", "under heavy load",
	},
	ExtraGenericTitles: []string{
		"search", "orcid", "report > reporter", "report \u203a reporter",
		"award details - nsf award search", "nsf award search",
		"semantic scholar", "datacite commons", "core", "ror", "ssrn",
	},
}

var wave3ScholarlyNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title:                 wave3ScholarlyTitleOpts,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	CheckAppRootPrefix:    true,
	FullScanRichBodyMaxB:  -1,
	ExtraRichBodyMarkers:  []string{`name="citation_title"`, `name='citation_title'`},
	HardBodyMarkers: []string{
		"just a moment...", "anubis_version", "anubis_challenge",
		"making sure you're not a bot!", "vercel security checkpoint",
		"we're verifying your browser", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "var dd=", "var dd =", "dd={'rt'",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"please enable js and disable any ad blocker",
		"this website is under heavy load (queue full)",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
	},
	CustomCheck: func(_, rawHTML, probeLower, _, _ string, hasRealBody bool) bool {
		if len(rawHTML) < 16384 && !hasRealBody &&
			(strings.Contains(probeLower, "x-amzn-waf") || strings.Contains(probeLower, "awswaf")) {
			return true
		}
		return false
	},
}

var wave3ScholarlyJSONErrOpts = waveJSONErrorOpts{
	CheckStatusFailWords: true,
	CheckMessageMaxKeys:  4,
	CustomCheck: func(obj map[string]any) bool {
		for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error-code", "error_description", "developer-message", "fault"} {
			if v, ok := obj[k]; ok && v != nil {
				if f, okF := jsonValueToFloat(v); okF && f != 0 {
					return true
				}
			}
		}
		return false
	},
}

var wave3ScholarlyFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3ScholarlyMaxRecords}

func wave3ScholarlyExtractGrantAwardHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	titleSel := "h1.project-title, h1"
	descSel := ".abstract-text, #abstract, main p"
	source := "nih-reporter"
	if mode == "nsf_awards_html" {
		titleSel = "h1.award-title, h1"
		descSel = ".award-abstract, #abstract, main p"
		source = "nsf-awards"
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(titleSel)), 260)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := ""
	if doc != nil {
		desc = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(descSel)), 2000)
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": source, "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func frozenB43ScholarlyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3ScholarlyHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ScholarlyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ScholarlyMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}

	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3ScholarlyMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3ScholarlyNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3ScholarlyDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "semantic_scholar_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "semantic-scholar")
	case "unpaywall_html":
		res = wave3ScholarlyExtractInfoPageHTML(rawHTML, baseURL, extractorID, "unpaywall")
	case "core_ac_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "core-ac")
	case "orcid_html":
		res = wave3ScholarlyExtractORCIDHTML(rawHTML, probeLower, baseURL, extractorID)
	case "ror_html":
		res = wave3ScholarlyExtractRORHTML(rawHTML, baseURL, extractorID)
	case "dblp_html":
		res = wave3ScholarlyExtractDBLPHTML(rawHTML, probeLower, baseURL, extractorID)
	case "biorxiv_medrxiv_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "biorxiv-medrxiv")
	case "nasa_ads_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "nasa-ads")
	case "nih_reporter_html", "nsf_awards_html":
		res = wave3ScholarlyExtractGrantAwardHTML(mode, rawHTML, baseURL, extractorID)
	case "doe_osti_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "doe-osti")
	case "research_repo_pack_html":
		res = wave3ScholarlyExtractRepoPackHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "datacite_html":
		res = wave3ScholarlyExtractDataCiteHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3ScholarlyFinalizePostFetch(res)
}

func wave3ScholarlyMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "semantic_scholar_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "paper-detail-title") ||
			strings.Contains(probeLower, "scholarlyarticle") ||
			(strings.Contains(urlLower, "semanticscholar.org") && strings.Contains(probeLower, "<h1"))
	case "unpaywall_html":
		return strings.Contains(urlLower, "unpaywall.org") || strings.Contains(probeLower, "unpaywall")
	case "core_ac_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "scholarlyarticle") ||
			(strings.Contains(urlLower, "core.ac.uk") && strings.Contains(probeLower, "<h1"))
	case "orcid_html":
		return strings.Contains(urlLower, "orcid.org") ||
			strings.Contains(probeLower, "orcid.org") ||
			strings.Contains(probeLower, "given-names")
	case "ror_html":
		return strings.Contains(urlLower, "ror.org") ||
			strings.Contains(probeLower, "ror.org") ||
			strings.Contains(probeLower, "research organization registry")
	case "dblp_html":
		return strings.Contains(probeLower, "publ-list") ||
			strings.Contains(probeLower, `class="data"`) ||
			strings.Contains(probeLower, `id="headline"`) ||
			strings.Contains(probeLower, "dblp.org")
	case "biorxiv_medrxiv_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "highwire-cite-title") ||
			strings.Contains(probeLower, "biorxiv") ||
			strings.Contains(probeLower, "medrxiv")
	case "nasa_ads_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "s-abstract-content") ||
			strings.Contains(probeLower, "adsabs")
	case "nih_reporter_html":
		return strings.Contains(urlLower, "reporter.nih.gov") ||
			strings.Contains(probeLower, "reporter.nih.gov") ||
			strings.Contains(probeLower, "project_title")
	case "nsf_awards_html":
		return strings.Contains(urlLower, "nsf.gov") ||
			strings.Contains(probeLower, "awardsearch") ||
			strings.Contains(probeLower, "nsf award")
	case "doe_osti_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "biblio-title") ||
			strings.Contains(urlLower, "osti.gov")
	case "research_repo_pack_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "application/ld+json") ||
			strings.Contains(urlLower, "zenodo.org") ||
			strings.Contains(urlLower, "datadryad.org") ||
			strings.Contains(urlLower, "osf.io") ||
			strings.Contains(urlLower, "figshare.com")
	case "datacite_html":
		return strings.Contains(urlLower, "commons.datacite.org") ||
			strings.Contains(probeLower, "datacite commons") ||
			strings.Contains(probeLower, "application/ld+json")
	default:
		return false
	}
}

func wave3ScholarlyIntPtr(n int) *int    { return &n }
func wave3ScholarlyBoolPtr(b bool) *bool { return &b }

func wave3ScholarlyFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3ScholarlyMaxRecords {
		if res.Total == nil {
			res.Total = wave3ScholarlyIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3ScholarlyMaxRecords]
		res.Returned = wave3ScholarlyIntPtr(len(res.Records))
		res.Truncated = wave3ScholarlyBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3ScholarlyStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3ScholarlyFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(tv, ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3ScholarlyPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3ScholarlyStringVal(v), maxLen)
}

func wave3ScholarlyFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3ScholarlyAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3ScholarlyNormalizeDOI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, pref := range []string{
		"https://doi.org/",
		"http://doi.org/",
		"https://dx.doi.org/",
		"http://dx.doi.org/",
		"doi:",
	} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	if !wave3ScholarlyRxDOI.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeORCID(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	for _, pref := range []string{"https://orcid.org/", "http://orcid.org/"} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	s = strings.ToUpper(strings.Trim(s, "/"))
	if !wave3ScholarlyRxORCID.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeRORID(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	for _, pref := range []string{"https://ror.org/", "http://ror.org/"} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	s = strings.ToLower(strings.Trim(s, "/"))
	if !wave3ScholarlyRxROR.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 0, false); ok {
		mo, _ := strconv.Atoi(mm)
		da, _ := strconv.Atoi(dd)
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", yyyy, mo, da)
		}
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		da, _ := strconv.Atoi(dd)
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", yyyy, mo, da)
		}
	}
	isDig := func(b byte) bool { return b >= '0' && b <= '9' }
	if len(s) >= 4 && isDig(s[0]) && isDig(s[1]) && isDig(s[2]) && isDig(s[3]) {
		if len(s) >= 10 && s[4] == '-' && isDig(s[5]) && isDig(s[6]) && s[7] == '-' && isDig(s[8]) && isDig(s[9]) {
			return s[:10]
		}
		if len(s) >= 7 && s[4] == '-' && isDig(s[5]) && isDig(s[6]) {
			return s[:7]
		}
		return s[:4]
	}
	return s
}

func wave3ScholarlyMapAt(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		nxt, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = nxt
	}
	return cur
}

func wave3ScholarlyValAt(m map[string]any, keys ...string) any {
	if len(keys) == 0 || m == nil {
		return nil
	}
	cur := m
	for i := 0; i < len(keys)-1; i++ {
		nxt, ok := cur[keys[i]].(map[string]any)
		if !ok {
			return nil
		}
		cur = nxt
	}
	return cur[keys[len(keys)-1]]
}

func wave3ScholarlyJoinStrings(arr any, limit int) []string {
	list, ok := arr.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if limit > 0 && len(out) >= limit {
			break
		}
		if s := wave3ScholarlyPlain(item, 180); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func wave3ScholarlyFormatAmount(v any) string {
	f, ok := wave3ScholarlyFloatVal(v)
	if !ok {
		return ""
	}
	n := int64(math.Round(f))
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out strings.Builder
	if neg {
		out.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		out.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

// ── HTML Extractors (#301-#313) ─────────────────────────────────────────────────────────────────

func wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, sourceName string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 280)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}

	var authors []string
	for _, a := range extractAllMetaContentsDeclHTML(rawHTML, "citation_author") {
		if len(authors) >= 20 {
			break
		}
		if clean := SanitizeSchemaPlainField(a, 100); clean != "" {
			authors = append(authors, clean)
		}
	}
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_publication_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_online_date"),
	))
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_doi"),
		extractMetaContentDeclHTML(rawHTML, "dc.identifier"),
	))
	journal := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_journal_title"),
		extractMetaContentDeclHTML(rawHTML, "citation_conference_title"),
		extractMetaContentDeclHTML(rawHTML, "citation_preprint_server"),
	), 140)
	pdfURL := SanitizeSchemaHTTPSURL(extractMetaContentDeclHTML(rawHTML, "citation_pdf_url"), baseURL)
	abstract := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_abstract"),
		extractMetaContentDeclHTML(rawHTML, "description"),
		extractMetaContentDeclHTML(rawHTML, "og:description"),
	), 3500)

	// Try JSON-LD ScholarlyArticle / Dataset enrichment if meta tags were sparse
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 8) {
		if pubDate == "" {
			pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(ld["datePublished"]))
		}
		if abstract == "" {
			abstract = wave3ScholarlyPlain(ld["description"], 3500)
		}
		if doi == "" {
			doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(ld["sameAs"]))
		}
	}

	if abstract == "" && doc != nil {
		for _, sel := range []string{"#abstract", ".abstract", ".pane-biorxiv-abstract", ".abstract-content", ".s-abstract-content", "article p", "main p"} {
			if txt := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(sel)), 3500); len(txt) >= 30 {
				abstract = strings.TrimPrefix(txt, "Abstract")
				abstract = strings.TrimSpace(strings.TrimPrefix(abstract, ":"))
				break
			}
		}
	}

	if len(authors) == 0 && doi == "" && abstract == "" && pdfURL == "" {
		return nil
	}

	var bullets []string
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if journal != "" {
		bullets = append(bullets, "- **Venue / Journal**: "+journal)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if pdfURL != "" {
		bullets = append(bullets, "- **PDF**: "+pdfURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
	wave3ScholarlyAddLink(&links, seen, pdfURL, baseURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
	}

	rec := map[string]any{
		"source": sourceName,
		"title":  title,
		"url":    baseURL,
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if journal != "" {
		rec["venue"] = journal
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pdfURL != "" {
		rec["pdfUrl"] = pdfURL
	}

	shortDesc := abstract
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	authShort := strings.Join(authors, ", ")
	if len(authors) > 4 {
		authShort = strings.Join(authors[:4], ", ")
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   shortDesc,
		Author:        authShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractInfoPageHTML(rawHTML, baseURL, extractorID, sourceName string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240),
		SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "og:description"),
		extractMetaContentDeclHTML(rawHTML, "description"),
	), 600)
	var paras []string
	for _, p := range doc.Select("main p, article p, p", 8) {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(p.Text()), 600)
		if len(txt) >= 25 {
			paras = append(paras, txt)
		}
	}
	if desc == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": sourceName, "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractORCIDHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Strict Angular CSR SPA rejection: <title>ORCID</title> + [ROBOTS_PARAMETERS] / no researcher name
	if strings.Contains(probeLower, "[robots_parameters]") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 180)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 180)
	}
	if title == "" || strings.EqualFold(title, "ORCID") || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	orcidID := ""
	if u, err := url.Parse(baseURL); err == nil {
		orcidID = wave3ScholarlyNormalizeORCID(strings.Trim(u.Path, "/"))
	}
	var bullets []string
	if orcidID != "" {
		bullets = append(bullets, "- **ORCID**: `"+orcidID+"`")
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if doc != nil {
		if bio := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".biography, #biography")), 1500); bio != "" {
			blocks = append(blocks, "## Biography\n\n"+bio)
		}
	}
	if len(blocks) < 2 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "orcid", "orcid": orcidID, "name": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractRORHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 220)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 220)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600)
	if desc == "" && doc != nil {
		desc = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("main p, p")), 600)
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "ror", "name": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractDBLPHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	if strings.Contains(probeLower, "anubis_version") || strings.Contains(probeLower, "anubis_challenge") || strings.Contains(probeLower, "making sure you're not a bot") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("#headline h1, h1")), 260),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 260),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}

	var recs []map[string]any
	var itemBullets []string
	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)

	for _, el := range doc.Select("li.entry cite.data, cite.data", 25) {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(el.Text()), 400)
		if txt == "" {
			continue
		}
		itemBullets = append(itemBullets, "- "+txt)
		recs = append(recs, map[string]any{
			"source":   "dblp",
			"citation": txt,
		})
	}
	if len(recs) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(itemBullets, "\n")}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave3ScholarlyIntPtr(len(recs)),
		Returned:    wave3ScholarlyIntPtr(len(recs)),
	}
}

func wave3ScholarlyExtractRepoPackHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	repoName := "Research Repository"
	switch {
	case strings.Contains(urlLower, "zenodo.org"):
		repoName = "Zenodo"
	case strings.Contains(urlLower, "datadryad.org"):
		repoName = "Dryad"
	case strings.Contains(urlLower, "osf.io"):
		repoName = "OSF"
	case strings.Contains(urlLower, "figshare.com"):
		repoName = "Figshare"
	}

	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}

	var authors []string
	for _, a := range extractAllMetaContentsDeclHTML(rawHTML, "citation_author") {
		if len(authors) >= 16 {
			break
		}
		if clean := SanitizeSchemaPlainField(a, 100); clean != "" {
			authors = append(authors, clean)
		}
	}
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_publication_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_date"),
	))
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_doi"),
		extractMetaContentDeclHTML(rawHTML, "dc.identifier"),
	))
	desc := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "og:description"),
		extractMetaContentDeclHTML(rawHTML, "description"),
	), 3500)

	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 8) {
		if pubDate == "" {
			pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(ld["datePublished"]))
		}
		if desc == "" {
			rawDesc := wave3ScholarlyStringVal(ld["description"])
			if rawDesc == "" {
				if dArr, okArr := ld["description"].([]any); okArr {
					var parts []string
					for _, item := range dArr {
						if s := waveCommonCleanText(wave3ScholarlyStringVal(item)); s != "" {
							parts = append(parts, s)
						}
					}
					rawDesc = strings.Join(parts, "\n\n")
				}
			}
			if rawDesc != "" {
				desc = wave3ScholarlyPlain(waveCommonCleanText(rawDesc), 3500)
			}
		}
		if doi == "" {
			doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(ld["identifier"]))
			if doi == "" {
				if idObj, okID := ld["identifier"].(map[string]any); okID {
					doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
						wave3ScholarlyStringVal(idObj["value"]),
						wave3ScholarlyStringVal(idObj["url"]),
					))
				}
			}
			if doi == "" {
				doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
					wave3ScholarlyStringVal(ld["@id"]),
					wave3ScholarlyStringVal(ld["url"]),
				))
			}
		}
		if len(authors) == 0 {
			addAuthor := func(rawName string) {
				if len(authors) >= 16 {
					return
				}
				if clean := SanitizeSchemaPlainField(rawName, 100); clean != "" {
					for _, existing := range authors {
						if strings.EqualFold(existing, clean) {
							return
						}
					}
					authors = append(authors, clean)
				}
			}
			extractCreatorVal := func(val any) {
				switch cv := val.(type) {
				case string:
					addAuthor(cv)
				case map[string]any:
					name := wave3ScholarlyStringVal(cv["name"])
					if name == "" {
						given := wave3ScholarlyStringVal(cv["givenName"])
						family := wave3ScholarlyStringVal(cv["familyName"])
						name = strings.TrimSpace(given + " " + family)
					}
					addAuthor(name)
				case []any:
					for _, item := range cv {
						switch iv := item.(type) {
						case string:
							addAuthor(iv)
						case map[string]any:
							name := wave3ScholarlyStringVal(iv["name"])
							if name == "" {
								given := wave3ScholarlyStringVal(iv["givenName"])
								family := wave3ScholarlyStringVal(iv["familyName"])
								name = strings.TrimSpace(given + " " + family)
							}
							addAuthor(name)
						}
					}
				}
			}
			if ld["creator"] != nil {
				extractCreatorVal(ld["creator"])
			} else if ld["author"] != nil {
				extractCreatorVal(ld["author"])
			}
		}
	}

	if desc == "" && doc != nil {
		for _, sel := range []string{"#description", ".abstract", "section p", "main p"} {
			if txt := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(sel)), 3500); len(txt) >= 25 {
				desc = txt
				break
			}
		}
	}
	if len(authors) == 0 && doi == "" && desc == "" {
		return nil
	}

	var bullets []string
	bullets = append(bullets, "- **Repository**: "+repoName)
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
	}

	rec := map[string]any{
		"source":     "research-repo-pack",
		"repository": repoName,
		"title":      title,
		"url":        baseURL,
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	shortDesc := desc
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   shortDesc,
		Author:        strings.Join(authors, ", "),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractDataCiteHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if pm := waveCommonExtractNextDataObj(rawHTML); pm != nil {
		{
			{
				if work := wave3ScholarlyMapAt(pm, "props", "pageProps", "work"); work != nil {
					if title := wave3ScholarlyPlain(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(work["title"]), wave3ScholarlyStringVal(wave3ScholarlyValAt(work, "titles", "0", "title"))), 280); title != "" {
						doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(work["doi"]))
						desc := wave3ScholarlyPlain(work["description"], 3000)
						var links []string
						seen := make(map[string]bool)
						wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
						if doi != "" {
							wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
						}
						blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
						if doi != "" {
							blocks = append(blocks, "- **DOI**: `"+doi+"`")
						}
						if desc != "" {
							blocks = append(blocks, desc)
						}
						return &DeclarativePostFetchResult{
							ExtractorID: extractorID,
							Title:       title,
							Description: desc,
							Markdown:    strings.Join(blocks, "\n\n"),
							Links:       links,
							Records:     []map[string]any{{"source": "datacite", "doi": doi, "title": title, "url": baseURL}},
							Total:       wave3ScholarlyIntPtr(1),
							Returned:    wave3ScholarlyIntPtr(1),
						}
					}
				}
			}
		}
	}
	return wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "datacite")
}

var (
	wave3TradeRxFDAField = newLazyRegexp(`(?i)(Import\s+Alert\s*#\s*:?|(?:Published\s+Date|Type|Import\s+Alert\s+Name|Reason\s+for\s+Alert)\s*:)\s*`)
)

var wave3TradeTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "forbidden", "ruling not found",
	},
	ExtraErrorPrefixes: []string{"invalid key"},
	ExtraGenericTitles: []string{
		"search", "menu", "navigation", "harmonized tariff schedule",
		"customs rulings online search system (cross)", "usa trade online",
	},
}

var wave3TradeNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
		ExtraURLSubstrings: []string{"missing_key.html"},
	},
	Title:                 wave3TradeTitleOpts,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	ExtraSPAShellMarkers:  []string{"<hts-root></hts-root>"},
	FullScanRichBodyMaxB:  -1,
	HardBodyMarkers: []string{
		"just a moment...", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "var dd=", "var dd =", "dd={'rt'",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"please enable js and disable any ad blocker", "missing_key.html",
		"security parameters are missing", "missing subscription key",
		"invalid subscription key", "scheduled maintenance",
		"down for maintenance", "temporarily unavailable",
	},
}

func wave3TradeExtractScreeningPortalHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	isOFAC := mode == "ofac_html"
	maxScanLinks := 24
	maxBullets := 8
	sectionHeading := "## Screening Resources"
	source := "trade-gov-csl"
	if isOFAC {
		maxScanLinks = 25
		maxBullets = 12
		sectionHeading = "## Sanctions Actions & Programs"
		source = "ofac-sdn"
	}

	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)
	paras := wave3TradeExtractParagraphs(doc, 10)

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	var bullets []string
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, maxScanLinks) {
		lu := strings.ToLower(lk.URL)
		match := false
		if isOFAC {
			match = strings.Contains(lu, "/recent-actions/") || strings.Contains(lu, "/sanctions-programs")
		} else {
			match = strings.Contains(lu, "consolidated") || strings.Contains(lu, "csl") ||
				strings.HasSuffix(lu, ".csv") || strings.HasSuffix(lu, ".tsv") || strings.HasSuffix(lu, ".json")
		}
		if match {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
			if len(bullets) < maxBullets {
				bullets = append(bullets, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(lk.Text), lk.URL))
			}
		}
	}

	if desc == "" && tableMD == "" && len(paras) == 0 && len(bullets) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, sectionHeading+"\n\n"+strings.Join(bullets, "\n"))
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": source,
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

func frozenB43TradeRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3TradeHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3TradeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3TradeMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM parsing.
	if !wave3TradeMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, baseURL, &wave3TradeNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3TradeDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "usitc_hts_html":
		res = wave3TradeExtractUSITCHTSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cbp_cross_html":
		res = wave3TradeExtractCBPCrossHTML(rawHTML, probeLower, baseURL, extractorID)
	case "census_foreign_trade_html":
		res = wave3TradeExtractCensusForeignTradeHTML(rawHTML, baseURL, extractorID)
	case "ustr_301_html":
		res = wave3TradeExtractUSTR301HTML(rawHTML, baseURL, extractorID)
	case "trade_gov_csl_html", "ofac_html":
		res = wave3TradeExtractScreeningPortalHTML(mode, rawHTML, baseURL, extractorID)
	case "bis_entity_list_html":
		res = wave3TradeExtractBISEntityListHTML(rawHTML, probeLower, baseURL, extractorID)
	case "import_alerts_fda_aphis_html":
		res = wave3TradeExtractImportAlertsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3TradeFinalizePostFetch(res)
}

func wave3TradeMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "usitc_hts_html":
		return strings.Contains(urlLower, "hts.usitc.gov") ||
			strings.Contains(probeLower, "hts.usitc.gov") ||
			strings.Contains(probeLower, "harmonized tariff schedule") ||
			strings.Contains(probeLower, "hts-root")
	case "cbp_cross_html":
		return strings.Contains(urlLower, "rulings.cbp.gov") ||
			strings.Contains(probeLower, "rulings.cbp.gov") ||
			strings.Contains(probeLower, "customs rulings online search system") ||
			strings.Contains(probeLower, "rulingnumber")
	case "census_foreign_trade_html":
		return strings.Contains(urlLower, "usatradeonline.census.gov") ||
			strings.Contains(urlLower, "usatrade.census.gov") ||
			strings.Contains(probeLower, "usa trade online") ||
			strings.Contains(probeLower, "usatradeonline")
	case "ustr_301_html":
		return strings.Contains(urlLower, "ustr.gov") ||
			strings.Contains(probeLower, "ustr.gov") ||
			strings.Contains(probeLower, "united states trade representative") ||
			strings.Contains(probeLower, "section 301")
	case "trade_gov_csl_html":
		return strings.Contains(urlLower, "trade.gov") ||
			strings.Contains(probeLower, "trade.gov") ||
			strings.Contains(probeLower, "consolidated screening list") ||
			strings.Contains(probeLower, "international trade administration")
	case "ofac_html":
		return strings.Contains(urlLower, "ofac.treasury.gov") ||
			strings.Contains(probeLower, "ofac.treasury.gov") ||
			strings.Contains(probeLower, "office of foreign assets control") ||
			strings.Contains(probeLower, "sanctions-programs")
	case "bis_entity_list_html":
		return strings.Contains(urlLower, "bis.gov") ||
			strings.Contains(probeLower, "bis.gov") ||
			strings.Contains(probeLower, "bureau of industry and security") ||
			strings.Contains(probeLower, "export administration regulations")
	case "import_alerts_fda_aphis_html":
		return strings.Contains(urlLower, "accessdata.fda.gov") ||
			strings.Contains(urlLower, "aphis.usda.gov") ||
			strings.Contains(probeLower, "import alert") ||
			strings.Contains(probeLower, "cms_ia") ||
			strings.Contains(probeLower, "aphis.usda.gov") ||
			strings.Contains(probeLower, "animal and plant health inspection service")
	default:
		return false
	}
}

func wave3TradeFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3TradeMaxRecords {
		if res.Total == nil {
			res.Total = wave3TradeIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3TradeMaxRecords]
		res.Returned = wave3TradeIntPtr(len(res.Records))
		res.Truncated = wave3TradeBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3TradeStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3TradePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3TradeStringVal(v), maxLen)
}

func wave3TradeAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3TradeExtractMetaDesc(rawHTML string) string {
	return wave3TradeFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "dc.description"), 600),
	)
}

func wave3TradeFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3TradeExtractParagraphs(doc *HTMLDoc, maxParas int) []string {
	if doc == nil {
		return nil
	}
	var paras []string
	seen := make(map[string]bool)
	for _, sel := range []string{"main p, article p, .field--name-body p", "p"} {
		for _, p := range doc.Select(sel, maxParas*2) {
			txt := SanitizeSchemaPlainField(waveCommonCleanText(p.Text()), 800)
			if len(txt) < 20 || seen[txt] {
				continue
			}
			seen[txt] = true
			paras = append(paras, txt)
			if len(paras) >= maxParas {
				return paras
			}
		}
		if len(paras) > 0 {
			break
		}
	}
	return paras
}

func wave3TradeExtractLinksFromHTML(rawHTML, baseURL string, maxLinks int) []struct{ Text, URL string } {
	anchors := waveCommonExtractAnchors(rawHTML, maxLinks*4)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, a := range anchors {
		if len(out) >= maxLinks {
			break
		}
		href := stdhtml.UnescapeString(strings.TrimSpace(a[0]))
		if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			continue
		}
		u := SanitizeSchemaHTTPSURL(href, baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := SanitizeSchemaPlainField(waveCommonCleanText(a[1]), 140)
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

// ── #271 USITC HTS HTML (JSON: usitc-hts dslV2) ───────────────────────────────────────────────────────────

func wave3TradeExtractUSITCHTSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	tableMD, tableRows := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if tableMD == "" && len(paras) == 0 {
		return nil
	}
	title := wave3TradeFirstNonEmpty(waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false), "USITC Harmonized Tariff Schedule")
	if waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if tableMD != "" {
		blocks = append(blocks, "## Tariff Schedule\n\n"+tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "usitc-hts",
		"title":  title,
		"url":    baseURL,
	}
	if len(tableRows) > 0 {
		rec["rowCount"] = len(tableRows)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3TradeExtractMetaDesc(rawHTML),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave3TradeIntPtr(1),
		Returned:    wave3TradeIntPtr(1),
		Truncated:   wave3TradeBoolPtr(false),
	}
}

// ── #272 CBP CROSS Rulings HTML (JSON: cbp-cross-rulings dslV2) ─────────────────────────────────

func wave3TradeExtractCBPCrossHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if tableMD == "" && len(paras) == 0 {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3TradeExtractMetaDesc(rawHTML),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "cbp-cross-rulings",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #273 Census Foreign Trade (USA Trade Online) HTML ────────────────────────────────────────────

func wave3TradeExtractCensusForeignTradeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if desc == "" && tableMD == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "census-foreign-trade",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #274 USTR Section 301 HTML & RSS ─────────────────────────────────────────────────────────────

func wave3TradeExtractUSTR301HTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" {
		// USTR Drupal sometimes puts the page title in <span id="pageTitle">
		if spanInner, ok := findElementInnerLinearDeclHTML(rawHTML, "span", func(attrStr string) bool {
			idVal, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(idVal), "pageTitle")
		}, 0); ok {
			title = SanitizeSchemaPlainField(waveCommonCleanText(spanInner), 240)
		}
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)

	bodyFrag := ""
	if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		cls, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(cls), "field--name-body")
	}, 0); ok {
		bodyFrag = inner
	} else if mainInner, okM := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); okM {
		bodyFrag = mainInner
	}
	bodyMD := wave3TradeFragToMD(bodyFrag, baseURL)
	paras := wave3TradeExtractParagraphs(doc, 10)
	if desc == "" && tableMD == "" && bodyMD == "" && len(paras) == 0 {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3TradeAddLink(&links, seenLinks, baseURL, baseURL)
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 20) {
		if strings.Contains(strings.ToLower(lk.URL), "section-301") ||
			strings.Contains(strings.ToLower(lk.URL), "tariff") ||
			strings.Contains(strings.ToLower(lk.URL), ".pdf") {
			wave3TradeAddLink(&links, seenLinks, lk.URL, baseURL)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, "## Section 301 Actions\n\n"+tableMD)
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "ustr-301",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

func wave3TradeExtractBISEntityListHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)

	mainFrag := ""
	if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		mainFrag = inner
	} else if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
		mainFrag = inner
	}
	mainMD := wave3TradeFragToMD(mainFrag, baseURL)
	paras := wave3TradeExtractParagraphs(doc, 10)

	// Next.js __NEXT_DATA__ supplemental metadata if DOM paragraphs are light
	nextSummary := ""
	if parsed := waveCommonExtractNextDataObj(rawHTML); parsed != nil {
		{
			if root := mapFieldMap(parsed, "props", "pageProps"); root != nil {
				for _, k := range []string{"summary", "description", "body", "subtitle"} {
					if v := wave3TradePlain(root[k], 600); v != "" {
						nextSummary = v
						break
					}
				}
			}
		}
	}

	if desc == "" && tableMD == "" && mainMD == "" && len(paras) == 0 && nextSummary == "" {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 24) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "/regulations/") || strings.Contains(lu, "744") || strings.Contains(lu, "csl-search") {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if nextSummary != "" && nextSummary != desc {
		blocks = append(blocks, nextSummary)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if mainMD != "" {
		blocks = append(blocks, mainMD)
	} else if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "bis-entity-list",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

func mapFieldMap(v any, keys ...string) map[string]any {
	cur := v
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	m, _ := cur.(map[string]any)
	return m
}

// ── #278 FDA Import Alerts & USDA APHIS HTML ─────────────────────────────────────────────────────

func wave3TradeExtractImportAlertsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3TradeTitleOpts, false, false)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3TradeTitleOpts) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, tableRows := waveCommonExtractTableBlock(doc, "table", wave3TradeMaxRecords, false)
	paras := wave3TradeExtractParagraphs(doc, 10)

	isFDA := strings.Contains(urlLower, "accessdata.fda.gov") || strings.Contains(probeLower, "cms_ia") || strings.Contains(probeLower, "import alert #")
	var bullets []string
	var pubDate string
	var alertNum, alertType, alertName string

	if isFDA {
		// Parse FDA structured labels ("Import Alert #", "Published Date:", "Type:", "Import Alert Name:", "Reason for Alert:")
		fullText := waveCommonCleanText(doc.Text("body"))
		if fullText == "" {
			fullText = waveCommonCleanText(rawHTML)
		}
		locs := wave3TradeRxFDAField.FindAllStringSubmatchIndex(fullText, 10)
		for i, loc := range locs {
			if len(loc) < 4 {
				continue
			}
			label := strings.TrimSpace(fullText[loc[2]:loc[3]])
			valStart := loc[1]
			valEnd := len(fullText)
			if i+1 < len(locs) {
				valEnd = locs[i+1][0]
			}
			if valEnd-valStart > 500 {
				valEnd = valStart + 500
			}
			val := SanitizeSchemaPlainField(fullText[valStart:valEnd], 400)
			if val == "" {
				continue
			}
			lowLabel := strings.ToLower(label)
			switch {
			case strings.Contains(lowLabel, "import alert #"):
				alertNum = val
				bullets = append(bullets, "- **Import Alert #**: `"+val+"`")
			case strings.Contains(lowLabel, "published date"):
				pubDate = wave3TradeNormalizeDate(val)
				bullets = append(bullets, "- **Published Date**: "+pubDate)
			case lowLabel == "type":
				alertType = val
				bullets = append(bullets, "- **Type**: "+val)
			case strings.Contains(lowLabel, "import alert name"):
				alertName = val
				bullets = append(bullets, "- **Import Alert Name**: "+val)
			case strings.Contains(lowLabel, "reason for alert"):
				bullets = append(bullets, "- **Reason for Alert**: "+val)
			}
		}
	} else {
		// APHIS Article JSON-LD metadata
		for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 12) {
			if pubDate == "" {
				pubDate = wave3TradeNormalizeDate(wave3TradePlain(ld["datePublished"], 48))
			}
			if desc == "" {
				desc = wave3TradePlain(ld["description"], 600)
			}
		}
		if pubDate != "" {
			bullets = append(bullets, "- **Published Date**: "+pubDate)
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	var itemBullets []string
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 25) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "importalert_") || strings.Contains(lu, "import") || strings.Contains(lu, "manual") {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
			if len(itemBullets) < 12 && tableMD == "" {
				itemBullets = append(itemBullets, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(lk.Text), lk.URL))
			}
		}
	}

	if desc == "" && tableMD == "" && len(paras) == 0 && len(bullets) == 0 && len(itemBullets) == 0 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	} else if len(itemBullets) > 0 {
		blocks = append(blocks, "## Import Resources\n\n"+strings.Join(itemBullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	rec := map[string]any{
		"source": "import-alerts-aphis-fda",
		"title":  title,
		"url":    baseURL,
	}
	if alertNum != "" {
		rec["alertNumber"] = alertNum
	}
	if alertType != "" {
		rec["alertType"] = alertType
	}
	if alertName != "" {
		rec["alertName"] = alertName
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if len(tableRows) > 0 {
		rec["rowCount"] = len(tableRows)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3TradeIntPtr(1),
		Returned:      wave3TradeIntPtr(1),
		Truncated:     wave3TradeBoolPtr(false),
	}
}

const wave3CommMaxRecords = 30

var (
	wave3CommRxASPNetDate = newLazyRegexp(`^/Date\((-?\d+)([+-]\d{4})?\)/$`)
	wave3CommRxTitleSep   = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)

	wave3CommTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"forbidden"},
		ExtraGenericTitles: []string{
			"search", "calendar", "news", "events", "menu", "navigation",
			"wrong document context", "wrong document context!", "athlinks", "misskey",
		},
	}
	wave3CommNegShellOpts = waveNegativeShellOpts{
		AllowEmptyRawHTML:       true,
		ConditionalMaintMaxB:    48 * 1024,
		CheckLoginTitleMaxBytes: 48 * 1024,
		CheckPasswordWall:       true,
		PasswordRequireSmall:    true,
		PasswordExemptMarkers:   []string{"wagadgetevents", "wagadgetupcomingevents", "wagadgetmemberdirectory", "mn-content", "novi-content-wrapper"},
		SPAShellMaxBytes:        -1,
		URL: waveNegativeURLOpts{
			RejectError1:       true,
			Reject404Dot:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
			RejectSigninSignup: true,
			ExtraURLSubstrings: []string{"/sys/login"},
		},
		Title: wave3CommTitleOpts,
		HardBodyMarkers: []string{
			"window.kpsdk", "kp_uidz", "_incapsula_resource", "incapsula incident",
			`id="anubis_version"`, `id="anubis_challenge"`, "/.within.website/x/xess/",
			"making sure you're not a bot!", "making sure you&#39;re not a bot!",
		},
		CustomCheck: func(_ string, rawHTML, probeLower, _ string, _ string, _ bool) bool {
			if len(rawHTML) >= 24*1024 {
				return false
			}
			probe := rawHTML
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			if hasJSONLDScriptToken(probe) || strings.Contains(probeLower, "data-page=") {
				return false
			}
			if strings.Contains(probeLower, "<table") || strings.Contains(probeLower, "<article") {
				return false
			}
			return wave3CommContainsAny(probeLower,
				`<div id="root"></div>`, `<div id='root'></div>`,
				`<div id="app"></div>`, `<div id='app'></div>`,
				`<div id="__next"></div>`, `<div id="__nuxt"></div>`,
				`<div id="misskey_app"></div>`, `<app-root></app-root>`, `<ui-view></ui-view>`,
				`<meta name="fragment" content="!"`, "isnotprerender=!1",
			)
		},
	}
	wave3CommFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3CommMaxRecords}
)

func wave3CommMatchesModePrefilter(mode, rawHTML string) bool {
	probe180K := rawHTML
	if len(probe180K) > 180_000 {
		probe180K = probe180K[:180_000]
	}
	switch mode {
	case "wild_apricot_html":
		return containsAnyFoldASCIIExtract(probe180K, "wagadget", "wildapricot", `id="idevent`, `id='idevent`, "idevent=", "var idevent")
	case "association_ams_html":
		return containsAnyFoldASCIIExtract(probe180K,
			"noviams", "novi-file-uploads", "novi-core-assets", "novi-content-wrapper", "novicon-",
			"personifycorp", "personify.com", "personifycloud", "personify_orig", "memberclicks", "/external/wcpages/", "wc-eventcalendar",
			"site-ym", "yourmembership", "ym-event", "ym-directory",
		)
	case "bikereg_usacycling_html":
		return hasJSONLDScriptToken(rawHTML) || containsAnyFoldASCIIExtract(rawHTML, "data-page", "bikereg", "usacycling", "sport80")
	case "lemmy_html":
		return containsAnyFoldASCIIExtract(probe180K, "isodata", "lemmy")
	case "fediverse_pack_html":
		return containsAnyFoldASCIIExtract(probe180K, "page-entry-single", "entry--single", "entry__meta", "magazine-inline", "comments-tree", "entry-comment")
	default:
		return true
	}
}

func frozenB43CommunityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CommunityHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3CommMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3CommMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CommDefaultExtractorID(mode)
	}
	if !wave3CommMatchesModePrefilter(mode, rawHTML) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave3CommNegShellOpts) {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "wild_apricot_html":
		res = wave3CommExtractWildApricotHTML(rawHTML, baseURL, extractorID)
	case "association_ams_html":
		res = wave3CommExtractAssociationAMSHTML(rawHTML, baseURL, extractorID)
	case "bikereg_usacycling_html":
		res = wave3CommExtractBikeRegUSACyclingHTML(rawHTML, baseURL, extractorID)
	case "lemmy_html":
		res = wave3CommExtractLemmyHTML(rawHTML, baseURL, extractorID)
	case "fediverse_pack_html":
		res = wave3CommExtractFediversePackHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

func wave3CommLowerProbe(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3CommContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3CommFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3CommFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CommPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3CommParseASPNetDate(raw string) string {
	s := strings.TrimSpace(raw)
	m := wave3CommRxASPNetDate.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	ms, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return ""
	}
	loc := time.UTC
	if len(m) >= 3 && m[2] != "" {
		if len(m[2]) != 5 {
			return ""
		}
		sign := 1
		if m[2][0] == '-' {
			sign = -1
		}
		hh, errH := strconv.Atoi(m[2][1:3])
		mm, errM := strconv.Atoi(m[2][3:5])
		if errH != nil || errM != nil || hh > 14 || mm > 59 {
			return ""
		}
		loc = time.FixedZone("TZ", sign*(hh*3600+mm*60))
	}
	t := time.UnixMilli(ms).In(loc)
	if t.Year() < 1970 || t.Year() > 2035 {
		return ""
	}
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format(time.RFC3339)
}

func wave3CommNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "/Date(") {
		return wave3CommParseASPNetDate(s)
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	if mm, dd, yyyy, hhmm, ok := waveCommonParseUSSlashDate(s, true); ok {
		mo, errMo := strconv.Atoi(mm)
		dy, errDy := strconv.Atoi(dd)
		yr, errYr := strconv.Atoi(yyyy)
		if errMo == nil && errDy == nil && errYr == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			iso := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if hhmm != "" {
				return iso + " " + hhmm
			}
			return iso
		}
	}
	return ""
}

func wave3CommFormatPrice(raw any) string {
	switch v := raw.(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil && f >= 0 {
			return fmt.Sprintf("$%.2f", f)
		}
	case float64:
		if v >= 0 {
			return fmt.Sprintf("$%.2f", v)
		}
	case int:
		if v >= 0 {
			return fmt.Sprintf("$%d.00", v)
		}
	case string:
		s := strings.TrimSpace(strings.TrimPrefix(v, "$"))
		s = strings.ReplaceAll(s, ",", "")
		if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
			return fmt.Sprintf("$%.2f", f)
		}
	}
	return ""
}

func wave3CommExtractAttr(tag, attrName string) string {
	lowTag := asciiLowerExtractString(tag)
	needle := strings.ToLower(attrName) + "="
	idx := strings.Index(lowTag, needle)
	for idx > 0 {
		prev := lowTag[idx-1]
		if prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' {
			break
		}
		nextIdx := strings.Index(lowTag[idx+len(needle):], needle)
		if nextIdx < 0 {
			idx = -1
			break
		}
		idx = idx + len(needle) + nextIdx
	}
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(tag[idx+len(needle):], " \t\r\n")
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote == '"' || quote == '\'' {
		rest = rest[1:]
		if end := strings.IndexByte(rest, quote); end >= 0 {
			return rest[:end]
		}
		return ""
	}
	end := strings.IndexAny(rest, " \t\r\n>")
	if end >= 0 {
		return rest[:end]
	}
	return rest
}

type wave3CommTagMatch struct {
	Tag     string
	OpenTag string
	Inner   string
}

func wave3CommScanTags(htmlStr string, limit int) []wave3CommTagMatch {
	var out []wave3CommTagMatch
	pos := 0
	for pos < len(htmlStr) && len(out) < limit {
		lt := strings.IndexByte(htmlStr[pos:], '<')
		if lt < 0 {
			break
		}
		start := pos + lt
		if start+2 >= len(htmlStr) {
			break
		}
		if htmlStr[start+1] == '/' || htmlStr[start+1] == '!' || htmlStr[start+1] == '?' {
			gt := strings.IndexByte(htmlStr[start:], '>')
			if gt < 0 {
				break
			}
			pos = start + gt + 1
			continue
		}
		gt := strings.IndexByte(htmlStr[start:], '>')
		if gt < 0 {
			break
		}
		openTag := htmlStr[start : start+gt+1]
		nameEnd := 1
		for nameEnd < len(openTag)-1 {
			c := openTag[nameEnd]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '>' {
				break
			}
			nameEnd++
		}
		tag := asciiLowerExtractString(openTag[1:nameEnd])
		pos = start + gt + 1
		if tag == "script" || tag == "style" || tag == "noscript" || tag == "svg" {
			if closeIdx := indexFoldASCIIExtract(htmlStr[pos:], "</"+tag); closeIdx >= 0 {
				if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
					pos = pos + closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tag {
		case "h1", "h2", "h3", "p", "li", "tr", "td", "th", "article", "time", "span":
			closeTok := "</" + tag
			closeIdx := indexFoldASCIIExtract(htmlStr[pos:], closeTok)
			if closeIdx >= 0 && closeIdx <= 16384 {
				out = append(out, wave3CommTagMatch{
					Tag:     tag,
					OpenTag: openTag,
					Inner:   htmlStr[pos : pos+closeIdx],
				})
				if tag != "article" && tag != "tr" {
					if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
						pos = pos + closeIdx + cgt + 1
					}
				}
			}
		}
	}
	return out
}

func wave3CommExtractBestHeadingAndSite(rawHTML string) (string, string) {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	pageTitle := waveCommonCleanText(extractTitleLinearQuick(probe))
	ogTitle := waveCommonExtractMetaBounded(probe, "og:title")
	siteName := waveCommonExtractMetaBounded(probe, "og:site_name")

	h1 := ""
	for _, m := range wave3CommScanTags(probe, 80) {
		if m.Tag == "h1" {
			cand := waveCommonCleanText(m.Inner)
			if cand != "" && !waveCommonIsGenericTitle(cand, &wave3CommTitleOpts) && len(cand) <= 220 {
				h1 = cand
				break
			}
		}
	}

	cleanedPage := pageTitle
	if cleanedPage != "" {
		parts := wave3CommRxTitleSep.Split(cleanedPage, 4)
		for _, p := range parts {
			cand := strings.TrimSpace(p)
			if cand != "" && !waveCommonIsGenericTitle(cand, &wave3CommTitleOpts) {
				cleanedPage = cand
				break
			}
		}
	}
	best := wave3CommFirstNonEmpty(h1, ogTitle, cleanedPage, pageTitle)
	return best, siteName
}

func wave3CommExtractBalancedDivsByClass(rawHTML, classNeedle string, limit int) []string {
	var out []string
	needleLower := strings.ToLower(classNeedle)
	pos := 0
	for pos < len(rawHTML) && len(out) < limit {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needleLower)
		if idx < 0 {
			break
		}
		hit := pos + idx
		openStart := strings.LastIndex(rawHTML[:hit], "<div")
		if openStart < 0 || hit-openStart > 400 {
			pos = hit + len(needleLower)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needleLower)
			continue
		}
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], "<div")
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], "</div")
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				depth++
				cur += nextOpen + 4
			} else {
				depth--
				cur += nextClose + 6
				if depth == 0 {
					endPos = cur
					break
				}
			}
		}
		if endPos > openStart {
			out = append(out, rawHTML[openStart:endPos])
			pos = endPos
		} else {
			pos = hit + len(needleLower)
		}
	}
	return out
}

func wave3CommExtractAnchorLinks(rawHTML, baseURL string, pathNeedles []string, limit int) []struct{ Text, URL string } {
	var out []struct{ Text, URL string }
	seen := make(map[string]bool)
	scan := rawHTML
	if len(scan) > 512*1024 {
		scan = scan[:512*1024]
	}
	pos := 0
	for pos < len(scan) && len(out) < limit {
		idx := indexFoldASCIIExtract(scan[pos:], "<a ")
		if idx < 0 {
			break
		}
		start := pos + idx
		gt := strings.IndexByte(scan[start:], '>')
		if gt < 0 {
			break
		}
		openTag := scan[start : start+gt+1]
		closeIdx := indexFoldASCIIExtract(scan[start+gt+1:], "</a>")
		pos = start + gt + 1
		if closeIdx < 0 || closeIdx > 2048 {
			continue
		}
		inner := waveCommonCleanText(scan[pos : pos+closeIdx])
		pos += closeIdx + 4
		href := wave3CommExtractAttr(openTag, "href")
		resolved := waveCommonResolveHTTPURL(href, baseURL, false)
		if resolved == "" || seen[resolved] {
			continue
		}
		if len(pathNeedles) > 0 {
			lowURL := strings.ToLower(resolved)
			matched := false
			for _, pn := range pathNeedles {
				if strings.Contains(lowURL, pn) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		seen[resolved] = true
		if inner == "" {
			inner = resolved
		}
		out = append(out, struct{ Text, URL string }{Text: inner, URL: resolved})
	}
	return out
}

func wave3CommExtractDOMSnippets(rawHTML string, maxSnippets int) (headings []string, paragraphs []string, listItems []string) {
	scan := rawHTML
	if len(scan) > 256*1024 {
		scan = scan[:256*1024]
	}
	lower := asciiLowerExtractString(scan)
	if idx := strings.Index(lower, "<main"); idx >= 0 {
		if end := strings.Index(lower[idx:], "</main>"); end > 0 {
			scan = scan[idx : idx+end+7]
		}
	}
	seen := make(map[string]bool)
	for _, m := range wave3CommScanTags(scan, 260) {
		txt := waveCommonCleanText(m.Inner)
		if len(txt) < 4 || len(txt) > 800 || seen[txt] {
			continue
		}
		seen[txt] = true
		switch m.Tag {
		case "h1", "h2", "h3":
			if !waveCommonIsGenericTitle(txt, &wave3CommTitleOpts) && len(headings) < maxSnippets {
				headings = append(headings, txt)
			}
		case "p", "article":
			if len(txt) >= 24 && len(paragraphs) < maxSnippets {
				paragraphs = append(paragraphs, txt)
			}
		case "li":
			if len(txt) >= 10 && len(listItems) < maxSnippets {
				listItems = append(listItems, txt)
			}
		}
	}
	return headings, paragraphs, listItems
}

func wave3CommRenderBulletsAndSections(title string, bullets []string, sections []string) string {
	var sb strings.Builder
	if title != "" {
		sb.WriteString("# ")
		sb.WriteString(escapeDeclMarkdownBrackets(title))
		sb.WriteString("\n\n")
	}
	for _, b := range bullets {
		if strings.TrimSpace(b) != "" {
			sb.WriteString(b)
			sb.WriteByte('\n')
		}
	}
	if len(bullets) > 0 && len(sections) > 0 {
		sb.WriteByte('\n')
	}
	for _, sec := range sections {
		if strings.TrimSpace(sec) != "" {
			sb.WriteString(sec)
			sb.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// ── #243 Wild Apricot HTML Extractor ──────────────────────────────────────────────────────────────

func wave3CommExtractWildApricotHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	if !wave3CommContainsAny(lowerProbe, "wagadget", "wildapricot", `id="idevent`, `id='idevent`, "idevent=", "var idevent") {
		return nil
	}
	// Reject WaGadgetLoginButton-only gated shells without public event/directory content
	hasPublicGadget := wave3CommContainsAny(lowerProbe,
		"wagadgetevents", "wagadgetupcomingevents", "wagadgetmemberdirectory", "wagadgetcontent",
	)
	if strings.Contains(lowerProbe, "wagadgetloginbutton") && !hasPublicGadget {
		return nil
	}
	if wave3CommContainsAny(lowerProbe, "login to view", "members only", "log in to continue") &&
		!wave3CommContainsAny(lowerProbe, "wagadgeteventsstatedetails", "wagadgetmemberdirectorystatelist", "wagadgetupcomingevents") {
		return nil
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Wild Apricot Portal"
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	var records []map[string]any
	var links []string
	var eventLines []string
	var memberLines []string

	// Event details or upcoming events
	for _, cls := range []string{"WaGadgetEventsStateDetails", "WaGadgetUpcomingEvents", "WaGadgetEvents"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 10) {
			for _, ln := range wave3CommExtractAnchorLinks(blk, baseURL, []string{"/event-", "event"}, 15) {
				if len(records) >= wave3CommMaxRecords {
					break
				}
				records = append(records, map[string]any{"kind": "event", "title": ln.Text, "url": ln.URL})
				links = append(links, ln.URL)
				eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
			}
			for _, m := range wave3CommScanTags(blk, 40) {
				if m.Tag == "p" || m.Tag == "li" {
					txt := waveCommonCleanText(m.Inner)
					if len(txt) >= 18 && len(eventLines) < 20 {
						eventLines = append(eventLines, "- "+escapeDeclMarkdownBrackets(txt))
					}
				}
			}
		}
	}

	// Member directory
	for _, cls := range []string{"WaGadgetMemberDirectory", "memberDirectoryContainer"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 5) {
			for _, m := range wave3CommScanTags(blk, 60) {
				if m.Tag == "tr" || m.Tag == "li" || m.Tag == "p" {
					txt := waveCommonCleanText(m.Inner)
					if len(txt) >= 8 && len(txt) <= 240 && len(records) < wave3CommMaxRecords {
						records = append(records, map[string]any{"kind": "member", "entry": txt})
						memberLines = append(memberLines, "- "+escapeDeclMarkdownBrackets(txt))
					}
				}
			}
		}
	}

	headings, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	// Filter out Wild Apricot's hidden "Wrong document context!" heading if present
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if len(eventLines) == 0 && len(memberLines) == 0 && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: Wild Apricot")
	if siteName != "" {
		bullets = append(bullets, "- **Association**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Events\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(memberLines) > 0 {
		sections = append(sections, "## Member Directory\n\n"+strings.Join(memberLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Details\n\n"+strings.Join(paras, "\n\n"))
	}

	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #244 Association AMS Pack HTML Extractor (Novi AMS, MemberClicks, YourMembership) ─────────────

func wave3CommExtractAssociationAMSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	isNovi := wave3CommContainsAny(lowerProbe, "noviams", "novi-file-uploads", "novi-core-assets", "novi-content-wrapper", "novicon-")
	isMemberClicks := wave3CommContainsAny(lowerProbe, "personifycorp", "personify.com", "personifycloud", "personify_orig", "memberclicks", "/external/wcpages/", "wc-eventcalendar")
	isYM := wave3CommContainsAny(lowerProbe, "site-ym", "yourmembership", "ym-event", "ym-directory")
	if !isNovi && !isMemberClicks && !isYM {
		return nil
	}

	platform := "Novi AMS"
	if isMemberClicks && !isNovi {
		platform = "MemberClicks / Personify"
	} else if isYM && !isNovi {
		platform = "YourMembership"
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = platform + " Association Portal"
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	var records []map[string]any
	var links []string
	var eventLines []string

	for _, cls := range []string{"event-list-container", "novi-content-wrapper", "wc-EventCalendarSmallBox", "g-events__content"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 12) {
			for _, ln := range wave3CommExtractAnchorLinks(blk, baseURL, []string{"event", "directory", "member", "calendar"}, 20) {
				if len(records) >= wave3CommMaxRecords {
					break
				}
				records = append(records, map[string]any{"title": ln.Text, "url": ln.URL})
				links = append(links, ln.URL)
				eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
			}
		}
	}

	headings, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	if len(eventLines) == 0 {
		for _, ln := range wave3CommExtractAnchorLinks(rawHTML, baseURL, []string{"/events/", "/event/", "/directory/", "/external/wcpages/"}, 20) {
			if len(records) >= wave3CommMaxRecords {
				break
			}
			records = append(records, map[string]any{"title": ln.Text, "url": ln.URL})
			links = append(links, ln.URL)
			eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
		}
	}
	if len(eventLines) == 0 && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: "+platform)
	if siteName != "" {
		bullets = append(bullets, "- **Association**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Events & Directory\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(eventLines) == 0 && len(listItems) > 0 {
		var lines []string
		for _, li := range listItems {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(li))
		}
		sections = append(sections, "## Items\n\n"+strings.Join(lines, "\n"))
	}

	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #246 BikeReg & USA Cycling HTML Extractors ────────────────────────────────────────────────────

func wave3CommExtractBikeRegUSACyclingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// 1. Sport80 / USA Cycling Inertia data-page JSON
	if jb, ok := extractInertiaDataPageBytesGo(rawHTML); ok {
		if parsed, okDec := decodeJSONWithNumbers(jb); okDec {
			if root, okMap := parsed.(map[string]any); okMap {
				component := wave3CommPlain(root["component"], 120)
				props, _ := root["props"].(map[string]any)
				if props != nil {
					if res := wave3CommExtractSport80Inertia(component, props, baseURL, extractorID); res != nil {
						return res
					}
				}
			}
		}
	}

	// 2. Unchallenged BikeReg / USA Cycling SportsEvent JSON-LD or HTML
	if hasJSONLDScriptToken(rawHTML) {
		if res := wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, "BikeReg / USA Cycling"); res != nil {
			return res
		}
	}
	lowerProbe := wave3CommLowerProbe(rawHTML, 128*1024)
	if !wave3CommContainsAny(lowerProbe, "bikereg", "usacycling", "sport80") {
		return nil
	}
	title, _ := wave3CommExtractBestHeadingAndSite(rawHTML)
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	_, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 12)
	if title == "" || (desc == "" && len(paras) == 0 && len(listItems) == 0) {
		return nil
	}
	bullets := []string{"- **Platform**: BikeReg / USA Cycling"}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Event Details\n\n"+strings.Join(paras, "\n\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

func wave3CommExtractSport80Inertia(component string, props map[string]any, baseURL, extractorID string) *DeclarativePostFetchResult {
	orgName := "USA Cycling"
	if shared, ok := props["_shared"].(map[string]any); ok {
		if sd, ok := shared["subdomain_data"].(map[string]any); ok {
			if n := wave3CommPlain(sd["name"], 120); n != "" {
				orgName = n
			}
		}
	}

	var records []map[string]any
	var links []string
	var sections []string

	// FindEventsPage: props.events[]
	if evArr, ok := props["events"].([]any); ok && len(evArr) > 0 {
		var rows []string
		for _, el := range evArr {
			em, ok := el.(map[string]any)
			if !ok {
				continue
			}
			evName := wave3CommFirstNonEmpty(wave3CommPlain(em["name"], 180), wave3CommPlain(em["title"], 180))
			if evName == "" {
				continue
			}
			loc := wave3CommPlain(em["location"], 160)
			evURL := SanitizeSchemaHTTPSURL(wave3CommFirstNonEmpty(wave3CommPlain(em["full_details_url"], 300), wave3CommPlain(em["main_action_url"], 300)), baseURL)
			dateStr := ""
			if dm, ok := em["date"].(map[string]any); ok {
				dateStr = strings.TrimSpace(wave3CommPlain(dm["month"], 16) + " " + wave3CommPlain(dm["day"], 8) + " " + wave3CommPlain(dm["year"], 8))
			}
			if dateStr == "" {
				dateStr = wave3CommPlain(em["entry_open_date"], 40)
			}
			rec := map[string]any{"name": evName}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if loc != "" {
				rec["location"] = loc
			}
			if evURL != "" {
				rec["url"] = evURL
				links = append(links, evURL)
			}
			if len(records) < wave3CommMaxRecords {
				records = append(records, rec)
			}
			rows = append(rows, fmt.Sprintf("| %s | %s | %s |",
				escapeDeclMarkdownBrackets(evName),
				wave3CommFirstNonEmpty(dateStr, "-"),
				escapeDeclMarkdownBrackets(wave3CommFirstNonEmpty(loc, "-")),
			))
			if len(rows) >= wave3CommMaxRecords {
				break
			}
		}
		if len(rows) > 0 {
			sections = append(sections, "## Events\n\n| Event | Date | Location |\n|---|---|---|\n"+strings.Join(rows, "\n"))
		}
	}

	// ResultsPage: props.results_page
	if rp, ok := props["results_page"].(map[string]any); ok {
		rHead := wave3CommPlain(rp["results_heading"], 180)
		rOverview := wave3CommFragToMD(stdhtml.UnescapeString(jsonScalarToString(rp["results_and_rankings_overview_text"])), baseURL)
		if rHead != "" || rOverview != "" {
			var sb strings.Builder
			if rHead != "" {
				sb.WriteString("## " + escapeDeclMarkdownBrackets(rHead) + "\n\n")
			}
			if rOverview != "" {
				sb.WriteString(rOverview)
			}
			sections = append(sections, strings.TrimSpace(sb.String()))
		}
		if resList, ok := rp["results"].([]any); ok && len(resList) > 0 {
			var rRows []string
			for _, re := range resList {
				rm, ok := re.(map[string]any)
				if !ok {
					continue
				}
				rName := wave3CommFirstNonEmpty(wave3CommPlain(rm["name"], 160), wave3CommPlain(rm["event_name"], 160), wave3CommPlain(rm["title"], 160))
				rDate := wave3CommNormalizeDate(wave3CommPlain(rm["date"], 64))
				if rName != "" {
					records = append(records, map[string]any{"name": rName, "date": rDate})
					rRows = append(rRows, fmt.Sprintf("- %s (%s)", escapeDeclMarkdownBrackets(rName), wave3CommFirstNonEmpty(rDate, "-")))
				}
			}
			if len(rRows) > 0 {
				sections = append(sections, "## Results\n\n"+strings.Join(rRows, "\n"))
			}
		}
	}

	if len(sections) == 0 {
		return nil
	}
	title := wave3CommFirstNonEmpty(wave3CommPlain(props["title"], 160), orgName+" ("+component+")")
	if title == "Events" || title == "Results" {
		title = orgName + " " + title
	}
	bullets := []string{
		"- **Organization**: " + escapeDeclMarkdownBrackets(orgName),
		"- **Platform**: Sport80 Inertia",
	}
	if component != "" {
		bullets = append(bullets, "- **View**: `"+component+"`")
	}
	if rc := wave3CommPlain(props["result_count"], 24); rc != "" {
		bullets = append(bullets, "- **Result Count**: "+rc)
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, platform string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
		t := strings.ToLower(wave3CommPlain(ent["@type"], 80))
		if !strings.Contains(t, "event") {
			continue
		}
		name := wave3CommPlain(ent["name"], 220)
		if name == "" {
			continue
		}
		start := wave3CommNormalizeDate(wave3CommPlain(ent["startDate"], 64))
		end := wave3CommNormalizeDate(wave3CommPlain(ent["endDate"], 64))
		desc := wave3CommPlain(ent["description"], 1200)
		evURL := SanitizeSchemaHTTPSURL(ent["url"], baseURL)

		locName := ""
		if loc, ok := ent["location"].(map[string]any); ok {
			ln := wave3CommPlain(loc["name"], 120)
			addrParts := []string{}
			if addr, ok := loc["address"].(map[string]any); ok {
				for _, k := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode"} {
					if v := wave3CommPlain(addr[k], 80); v != "" {
						addrParts = append(addrParts, v)
					}
				}
			}
			if ln != "" && len(addrParts) > 0 {
				locName = ln + " (" + strings.Join(addrParts, ", ") + ")"
			} else {
				locName = wave3CommFirstNonEmpty(ln, strings.Join(addrParts, ", "))
			}
		}

		bullets := []string{"- **Platform**: " + platform}
		if start != "" {
			bullets = append(bullets, "- **Start Date**: "+start)
		}
		if end != "" {
			bullets = append(bullets, "- **End Date**: "+end)
		}
		if locName != "" {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(locName))
		}
		if baseURL != "" {
			bullets = append(bullets, "- **Source**: "+baseURL)
		}

		rec := map[string]any{"name": name}
		if start != "" {
			rec["startDate"] = start
		}
		if locName != "" {
			rec["location"] = locName
		}
		var links []string
		if evURL != "" {
			rec["url"] = evURL
			links = append(links, evURL)
		}

		var sections []string
		if desc != "" {
			sections = append(sections, desc)
		}
		md := wave3CommRenderBulletsAndSections(name, bullets, sections)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: desc,
			Markdown:    md,
			Links:       links,
			Records:     []map[string]any{rec},
		}
	}
	return nil
}

// ── #248 Lemmy HTML Extractor (`lemmy_json` migrated to pure-data dslV2 in batch 35) ──────────────

func wave3CommExtractLemmyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	hasLemmyApp := strings.Contains(lowerProbe, "isodata") ||
		(strings.Contains(lowerProbe, "lemmy") && wave3CommContainsAny(lowerProbe, "/pictrs/", "lemmy-ui", "/api/v3/", "join-lemmy", "community_view", "post_view"))
	if !hasLemmyApp {
		return nil
	}
	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Lemmy Discussion"
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	_, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	if desc == "" && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}
	bullets := []string{"- **Platform**: Lemmy"}
	if siteName != "" {
		bullets = append(bullets, "- **Instance**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(listItems) > 0 {
		var lines []string
		for _, li := range listItems {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(li))
		}
		sections = append(sections, "## Discussion\n\n"+strings.Join(lines, "\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #249 PeerTube JSON & HTML Extractors ──────────────────────────────────────────────────────────

// ── #250 Fediverse Pack HTML Extractor (Mbin / Kbin) ─────────────────────────────────────────────

func wave3CommExtractFediversePackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	// Reject Misskey empty CSR shell
	if strings.Contains(lowerProbe, `content="misskey"`) && !strings.Contains(lowerProbe, "entry--single") {
		return nil
	}
	if !wave3CommContainsAny(lowerProbe,
		"page-entry-single", "entry--single", "entry__meta", "magazine-inline", "comments-tree", "entry-comment",
	) {
		return nil
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Mbin / Kbin Thread"
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	var records []map[string]any
	var comments []string
	for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, "entry-comment", 20) {
		txt := waveCommonCleanText(blk)
		if len(txt) >= 8 && len(txt) <= 600 && len(records) < wave3CommMaxRecords {
			records = append(records, map[string]any{"kind": "comment", "text": txt})
			comments = append(comments, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}
	_, paras, _ := wave3CommExtractDOMSnippets(rawHTML, 12)
	if len(paras) == 0 && len(comments) == 0 && desc == "" {
		return nil
	}

	bullets := []string{"- **Platform**: Mbin / Kbin"}
	if siteName != "" {
		bullets = append(bullets, "- **Instance**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Entry\n\n"+strings.Join(paras, "\n\n"))
	}
	if len(comments) > 0 {
		sections = append(sections, "## Comments\n\n"+strings.Join(comments, "\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Records:     records,
	}
}

// batch43LegacyComparableSeeds drops seeds owned by htmlRoutes added after the batch 43 migration, which have no frozen
// legacy equivalent: fediverse-pack's misskey.io /notes/{id} meta route (misskey.io disallows /api in robots.txt, so
// the POST /api/notes/show twin never runs live and legacy fediverse_pack_html rejected Misskey pages outright).
func batch43LegacyComparableSeeds(mode string, seeds []batch43HTMLSeed) []batch43HTMLSeed {
	if mode != "fediverse_pack_html" {
		return seeds
	}
	out := seeds[:0:0]
	for _, sd := range seeds {
		if u, err := url.Parse(sd.url); err == nil && strings.EqualFold(u.Hostname(), "misskey.io") && strings.HasPrefix(u.Path, "/notes/") {
			continue
		}
		out = append(out, sd)
	}
	return out
}
