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
)

// DSL v2 Batch 44 HTML parity suite: 26,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// verifying 100% byte-for-byte fixture parity and mutation resilience across all 26 Wave 3 HTML modes in
// wave3_regulators (10), wave3_gov (5 remaining), wave3_finance (3), and wave3_security_intel (8).

type batch44HTMLSeed struct {
	html string
	url  string
}

type batch44ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	legacyRun  func(rawHTML, targetURL string) *DeclarativePostFetchResult
	dslRun     func(rawHTML, targetURL string) *DeclarativePostFetchResult
}

func batch44NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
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

func loadBatch44Seeds(t *testing.T, adapterDir string) []batch44HTMLSeed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	var seeds []batch44HTMLSeed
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
			seeds = append(seeds, batch44HTMLSeed{html: fx.MockPayload, url: fx.InputURL})
			for _, neg := range fx.Negatives {
				u := neg.FinalURL
				if u == "" {
					u = fx.InputURL
				}
				seeds = append(seeds, batch44HTMLSeed{html: neg.Payload, url: u})
			}
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("no HTML seeds found for %s", adapterDir)
	}
	return seeds
}

var batch44MutationTitles = []string{
	"<title>404 Page Not Found</title>",
	"<title>Scheduled Maintenance</title>",
	"<title>Just a moment...</title>",
	"<title>Search</title>",
	"<title>Valid Overview | Portal</title>",
}

func mutateBatch44Seed(rng *rand.Rand, base batch44HTMLSeed) (string, string) {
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
			snip := batch44MutationTitles[rng.Intn(len(batch44MutationTitles))]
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

func batch44AllModes() []batch44ModeSpec {
	runReg := func(mode, dir string) batch44ModeSpec {
		id := wave3K1DefaultExtractorID(mode)
		return batch44ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB44RegulatorsRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return wave3K1RunHTMLModeCore(mode, h, u, id) },
		}
	}
	runGov := func(mode, dir string) batch44ModeSpec {
		id := wave3GovDefaultExtractorID(mode)
		return batch44ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB44GovRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return wave3GovRunHTMLModeCore(mode, h, u, id) },
		}
	}
	runFin := func(mode, dir string) batch44ModeSpec {
		id := wave3FinDefaultExtractorID(mode)
		return batch44ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB44FinanceRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3FinanceRunHTML(mode, h, u, id) },
		}
	}
	runSec := func(mode, dir string) batch44ModeSpec {
		id := wave3SecDefaultExtractorID(mode)
		return batch44ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB44SecurityIntelRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3SecurityIntelRunHTML(mode, h, u, id) },
		}
	}
	return []batch44ModeSpec{
		runReg("dol_enforcement_html", "public-records/dol-enforcement"),
		runReg("osha_establishment_html", "public-records/osha-establishment"),
		runReg("nlrb_cases_html", "public-records/nlrb-cases"),
		runReg("eeoc_litigation_html", "public-records/eeoc-litigation"),
		runReg("ftc_cases_html", "public-records/ftc-cases"),
		runReg("fcc_ecfs_html", "public-records/fcc-ecfs"),
		runReg("fcc_uls_html", "public-records/fcc-uls"),
		runReg("ferc_nrc_dockets_html", "public-records/ferc-nrc-dockets"),
		runReg("financial_regulators_html", "finance/financial-regulators-enforcement"),
		runReg("oversight_gov_html", "public-records/oversight-gov"),
		runGov("govdelivery_html", "public-records/granicus-govdelivery"),
		runGov("municipal_cms_html", "public-records/municipal-cms-pack"),
		runGov("opengov_html", "public-records/opengov-portals"),
		runGov("public_bid_html", "public-records/public-bid-portals"),
		runGov("junar_tyler_html", "public-records/junar-tyler-data"),
		runFin("fed_h15_html", "finance/fed-h15-datadownload"),
		runFin("msrb_emma_html", "finance/msrb-emma"),
		runFin("ffiec_cdr_html", "finance/ffiec-cdr"),
		runSec("cisa_kev_html", "developer/cisa-kev"),
		runSec("mitre_attack_html", "developer/mitre-attack"),
		runSec("mitre_cwe_capec_html", "developer/mitre-cwe-capec"),
		runSec("cve_org_html", "developer/cve-org"),
		runSec("cisa_advisories_html", "developer/cisa-advisories-ics"),
		runSec("exploit_db_html", "developer/exploit-db"),
		runSec("cert_transparency_html", "developer/certificate-transparency"),
		runSec("bgp_he_html", "developer/bgp-asn"),
	}
}

func TestBatch44HTMLParityAndDiffFuzz26000(t *testing.T) {
	specs := batch44AllModes()
	if len(specs) != 26 {
		t.Fatalf("expected 26 Batch 44 HTML modes, got %d", len(specs))
	}
	for idx, sp := range specs {
		sp := sp
		seedVal := int64(44000 + idx)
		t.Run(sp.mode, func(t *testing.T) {
			seeds := loadBatch44Seeds(t, sp.adapterDir)
			// 1. Exact byte-for-byte parity on every recorded HTML fixture & negativeCase
			for sIdx, sd := range seeds {
				wantBytes, wantOK := batch44NormalizeResult(sp.legacyRun(sd.html, sd.url))
				gotBytes, gotOK := batch44NormalizeResult(sp.dslRun(sd.html, sd.url))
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
				mutHTML, mutURL := mutateBatch44Seed(rng, base)
				_, legOK := batch44NormalizeResult(sp.legacyRun(mutHTML, mutURL))
				gotBytes, dslOK := batch44NormalizeResult(sp.dslRun(mutHTML, mutURL))
				if !legOK && dslOK {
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

const wave3K1MaxRecords = 25

var (
	wave3K1RxDateLike   = newLazyRegexp(`\b(?:\d{4}-\d{2}-\d{2}|\d{1,2}[-/]\d{1,2}[-/]\d{2,4}|(?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{1,2},\s+\d{4})\b`)
	wave3K1RxMoney      = newLazyRegexp(`\$[0-9]{1,3}(?:,[0-9]{3})*(?:\.[0-9]{2})?(?:\s*(?:million|billion))?`)
	wave3K1RxNLRBCaseNo = newLazyRegexp(`(?i)\b\d{2}-[A-Z]{2}-\d{5,7}\b`)
	wave3K1RxNLRBField  = newLazyRegexp(`(?is)<b[^>]*>\s*(Case Number|Date Filed|Status|Location|Region Assigned)\s*:?\s*</b>\s*([^<\r\n]+)`)
	wave3K1RxFTCMatter  = newLazyRegexp(`(?is)(?:Matter(?:/File)?\s*Number|File\s*Number|Civil\s*Action\s*Number|Docket\s*Number)\s*:?\s*</(?:dt|th|strong|b|span|div|label)>\s*(?:<[^>]+>\s*)*([A-Z0-9][A-Z0-9\-\.\s/:]{2,48})`)
	wave3K1RxCallSign   = newLazyRegexp(`\b[KW][A-Z0-9]{2,6}\b`)
	wave3K1RxAccession  = newLazyRegexp(`\bML\d{8,11}\b`)
	wave3K1RxReleaseNum = newLazyRegexp(`(?i)\b(?:Release\s+(?:Number|No\.?)\s*[:#]?\s*|OCC\s+(?:Bulletin|News\s+Release)\s+)([A-Z0-9\-]{4,24})`)
)

var wave3K1TitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "case not found", "not acceptable", "bad request", "forbidden",
	},
	ExtraGenericTitles: []string{
		"search", "cases", "legal library", "ecfs", "uls", "adams",
	},
}

var wave3K1NegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
		ExtraURLSubstrings: []string{"missing_key.html"},
	},
	Title:                 wave3K1TitleOpts,
	GateChallengePlatform: true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	ExtraRichBodyMarkers:  []string{"<main"},
	HardBodyMarkers: []string{
		"cf-turnstile", "just a moment...", "error from cloudfront",
		"generated by cloudfront", "the request could not be satisfied",
		"<title>403 error</title>", "<title>not acceptable</title>",
		"<title>406 not acceptable</title>", "bad request. reference:",
		"missing authentication token", "api key is either incorrect or missing",
		"api_key_missing", "no api_key was supplied", `rx-contentitemname" content="404"`,
		"page not found | fincen.gov", "404 page not found", "window.kpsdk",
		"kp_uidz", "_incapsula_resource", "incapsula incident",
		"x-amzn-waf-action", "the requested url was rejected",
		"your support id is", "var dd=", "var dd =", "dd={'rt'",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"please enable js and disable any ad blocker",
	},
	CustomCheck: func(_, rawHTML, probeLower, _, _ string, _ bool) bool {
		if inner, ok := findElementInnerLinearDeclHTML(probeLower, "title", nil, 0); ok {
			if strings.TrimSpace(stripTagsInlineLinear(inner)) == "" &&
				!strings.Contains(probeLower, "<article") &&
				!strings.Contains(probeLower, "<table") &&
				waveCommonExtractH1(rawHTML) == "" {
				return true
			}
		}
		return false
	},
}

var wave3K1JSONErrOpts = waveJSONErrorOpts{
	ExtraErrorKeys:       []string{"Errors"},
	CheckFCCErrorsSubErr: true,
	CheckStatusFailWords: true,
	CheckMessageMaxKeys:  3,
}

var wave3K1FinalizeOpts = waveFinalizeOpts{
	MaxRecords:        wave3K1MaxRecords,
	SanitizeScrapedMD: true,
	EscapeRawHTML:     true,
	SetReturnedTotal:  true,
}

func frozenB44RegulatorsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3K1MaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3K1MaxHTMLBytes)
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

	// Cheap byte prefilter BEFORE negative-shell checks or DOM extraction.
	if !wave3K1MatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3K1NegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3K1DefaultExtractorID(mode)
	}

	switch mode {
	case "dol_enforcement_html":
		return wave3K1ExtractDOLHTML(rawHTML, probeLower, baseURL, extractorID)
	case "osha_establishment_html":
		return wave3K1ExtractOSHAHTML(rawHTML, baseURL, extractorID)
	case "nlrb_cases_html":
		return wave3K1ExtractNLRBHTML(rawHTML, baseURL, urlLower, extractorID)
	case "eeoc_litigation_html":
		return wave3K1ExtractEEOCHTML(rawHTML, baseURL, extractorID)
	case "ftc_cases_html":
		return wave3K1ExtractFTCHTML(rawHTML, baseURL, extractorID)
	case "fcc_ecfs_html":
		return wave3K1ExtractFCCECFSHTML(rawHTML, baseURL, extractorID)
	case "fcc_uls_html":
		return wave3K1ExtractFCCULSHTML(rawHTML, baseURL, extractorID)
	case "ferc_nrc_dockets_html":
		return wave3K1ExtractFERCNRCHTML(rawHTML, baseURL, urlLower, extractorID)
	case "financial_regulators_html":
		return wave3K1ExtractFinRegHTML(rawHTML, baseURL, urlLower, extractorID)
	case "oversight_gov_html":
		return wave3K1ExtractOversightHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

func wave3K1MatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "dol_enforcement_html":
		return strings.Contains(urlLower, "dol.gov") ||
			strings.Contains(probeLower, "dol.gov") ||
			strings.Contains(probeLower, "department of labor") ||
			strings.Contains(probeLower, "wage and hour division") ||
			strings.Contains(probeLower, "whd_enforcement")
	case "osha_establishment_html":
		return strings.Contains(urlLower, "osha.gov") ||
			strings.Contains(probeLower, "osha.gov") ||
			strings.Contains(probeLower, "occupational safety and health") ||
			strings.Contains(probeLower, "/pls/imis/") ||
			strings.Contains(probeLower, "establishment")
	case "nlrb_cases_html":
		return strings.Contains(urlLower, "nlrb.gov") ||
			strings.Contains(probeLower, "nlrb.gov") ||
			strings.Contains(probeLower, "national labor relations board") ||
			strings.Contains(probeLower, "case_docket_activity")
	case "eeoc_litigation_html":
		return strings.Contains(urlLower, "eeoc.gov") ||
			strings.Contains(probeLower, "eeoc.gov") ||
			strings.Contains(probeLower, "equal employment opportunity commission")
	case "ftc_cases_html":
		return strings.Contains(urlLower, "ftc.gov") ||
			strings.Contains(probeLower, "ftc.gov") ||
			strings.Contains(probeLower, "federal trade commission")
	case "fcc_ecfs_html":
		return strings.Contains(urlLower, "fcc.gov/ecfs") ||
			strings.Contains(probeLower, "electronic comment filing") ||
			strings.Contains(probeLower, "ecfs")
	case "fcc_uls_html":
		return strings.Contains(urlLower, "wireless2.fcc.gov") ||
			strings.Contains(urlLower, "opendata.fcc.gov") ||
			strings.Contains(urlLower, "data.fcc.gov") ||
			strings.Contains(probeLower, "universal licensing system") ||
			strings.Contains(probeLower, "ulsapp")
	case "ferc_nrc_dockets_html":
		return strings.Contains(urlLower, "ferc.gov") ||
			strings.Contains(urlLower, "nrc.gov") ||
			strings.Contains(probeLower, "ferc") ||
			strings.Contains(probeLower, "nrc.gov") ||
			strings.Contains(probeLower, "elibrary") ||
			strings.Contains(probeLower, "adams")
	case "financial_regulators_html":
		return strings.Contains(urlLower, "cftc.gov") ||
			strings.Contains(urlLower, "occ.gov") ||
			strings.Contains(urlLower, "fincen.gov") ||
			strings.Contains(probeLower, "cftc.gov") ||
			strings.Contains(probeLower, "occ.gov") ||
			strings.Contains(probeLower, "fincen.gov") ||
			strings.Contains(probeLower, "commodity futures trading commission") ||
			strings.Contains(probeLower, "office of the comptroller of the currency") ||
			strings.Contains(probeLower, "financial crimes enforcement network")
	case "oversight_gov_html":
		return strings.Contains(urlLower, "oversight.gov") ||
			strings.Contains(probeLower, "oversight.gov") ||
			strings.Contains(probeLower, "inspector general")
	default:
		return false
	}
}

// ── Shared Negative-Shell, Sanitizing & DOM Helpers ──────────────────────────────────────────────

func wave3K1Plain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3K1StringVal(v), maxLen)
}

func wave3K1FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3K1StringVal(v any) string {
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

func wave3K1FloatVal(v any) (float64, bool) {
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

func wave3K1Slice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3K1IntPtr(n int) *int {
	v := n
	return &v
}

func wave3K1BoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3K1AddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3K1ExtractByID(rawHTML, tagName, id string) string {
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3K1ExtractByClassSub(rawHTML, tagName, classNeedle string) string {
	needle := strings.ToLower(classNeedle)
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			return okC && strings.Contains(strings.ToLower(v), needle)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(v), needle)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

// wave3K1MainRegion slices the primary <main> or content container so large Drupal/Gov
// headers and megamenus (e.g., nlrb.gov, ftc.gov, fincen.gov) are bypassed quickly.
func wave3K1MainRegion(rawHTML string) string {
	if open, ok := findOpenTagLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		if _, closeEnd, okC := findCloseTagLinearDeclHTML(rawHTML, "main", open.openEnd); okC && closeEnd > open.openEnd {
			return rawHTML[open.openEnd:closeEnd]
		}
		if open.openEnd < len(rawHTML) {
			return rawHTML[open.openEnd:]
		}
	}
	for _, id := range []string{"main-content", "main_content", "block-mainpagecontent", "content"} {
		if frag := wave3K1ExtractByID(rawHTML, "div", id); frag != "" {
			return frag
		}
	}
	if art, okA := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); okA && art != "" {
		return art
	}
	return rawHTML
}

func wave3K1FragToMD(frag, baseURL string) string {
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

func wave3K1ExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	anchors := waveCommonExtractAnchors(frag, maxLinks*3)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, a := range anchors {
		if len(out) >= maxLinks {
			break
		}
		u := SanitizeSchemaHTTPSURL(stdhtml.UnescapeString(strings.TrimSpace(a[0])), baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := waveCommonCleanText(a[1])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

func wave3K1CapRecords(recs []map[string]any, total int) ([]map[string]any, *int, *int, *bool) {
	if len(recs) == 0 {
		return nil, nil, nil, nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	if len(recs) > wave3K1MaxRecords {
		recs = recs[:wave3K1MaxRecords]
		return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), wave3K1BoolPtr(true)
	}
	if total > len(recs) {
		return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), wave3K1BoolPtr(true)
	}
	return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), nil
}

func wave3K1MDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func wave3K1PickISODate(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 10 && waveCommonFindISODateInText(raw[:10], false) == raw[:10] {
		return raw[:10]
	}
	return ""
}

func wave3K1ExtractTables(frag, baseURL, source string, maxRows int) ([]map[string]any, [][]string, []string, []string) {
	var headers []string
	var rowsMD [][]string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	trPos := 0
	for trCount := 0; trPos < len(frag) && trCount < maxRows+10; trCount++ {
		openTR, okTR := findOpenTagLinearDeclHTML(frag, "tr", nil, trPos)
		if !okTR {
			break
		}
		if openTR.selfClosing {
			trPos = openTR.openEnd
			continue
		}
		cStart, cEnd, okClose := findCloseTagLinearDeclHTML(frag, "tr", openTR.openEnd)
		if !okClose {
			break
		}
		trPos = cEnd
		trInner := frag[openTR.openEnd:cStart]
		parsedRows := waveCommonExtractTableRows("<tr>"+trInner+"</tr>", 1, 12)
		if len(parsedRows) == 0 || len(parsedRows[0]) < 2 {
			continue
		}
		cells := parsedRows[0]
		if len(headers) == 0 && indexFoldASCIIExtract(trInner, "<th") >= 0 {
			for _, c := range cells {
				h := waveCommonCleanText(c)
				if h == "" {
					h = "Column"
				}
				headers = append(headers, h)
			}
			continue
		}
		rowVals := make([]string, 0, len(cells))
		for _, c := range cells {
			rowVals = append(rowVals, waveCommonCleanText(c))
		}
		nonEmpty := false
		for _, rv := range rowVals {
			if rv != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}
		if len(recs) < maxRows {
			rec := map[string]any{"source": source}
			for i, val := range rowVals {
				if val == "" {
					continue
				}
				key := "col" + strconv.Itoa(i+1)
				if i < len(headers) && headers[i] != "" {
					key = strings.ToLower(strings.ReplaceAll(headers[i], " ", "_"))
				}
				rec[key] = val
			}
			for _, lk := range wave3K1ExtractLinks(trInner, baseURL, 2) {
				if _, has := rec["url"]; !has {
					rec["url"] = lk.URL
				}
				wave3K1AddLink(&links, seen, lk.URL, baseURL)
			}
			recs = append(recs, rec)
			rowsMD = append(rowsMD, rowVals)
		}
	}
	return recs, rowsMD, headers, links
}

// ── #279 DOL Enforcement JSON & HTML ─────────────────────────────────────────────────────────────

func wave3K1ExtractDOLHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject empty React shell on data.dol.gov
	if strings.Contains(probeLower, "data.dol.gov") &&
		(func() bool {
			inner, ok := findElementInnerLinearDeclHTML(probeLower, "title", nil, 0)
			return ok && strings.TrimSpace(stripTagsInlineLinear(inner)) == ""
		}() || strings.Contains(probeLower, `<div id="root"></div>`)) &&
		!strings.Contains(probeLower, "<article") && !strings.Contains(probeLower, "<table") {
		return nil
	}
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "apiprod.dol.gov") || strings.Contains(low, "/agencies/") || strings.Contains(low, "data") || strings.Contains(low, ".csv") {
			recs = append(recs, map[string]any{"source": "dol-enforcement", "title": lk.Text, "url": lk.URL})
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "dol-enforcement", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: U.S. Department of Labor (`dol.gov`)\n\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #280 OSHA Establishment HTML ─────────────────────────────────────────────────────────────────

func wave3K1ExtractOSHAHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "osha-establishment", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 20) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "osha-establishment", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: Occupational Safety and Health Administration (OSHA)\n")
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Inspection & Establishment Records\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #281 NLRB Cases HTML ─────────────────────────────────────────────────────────────────────────

func wave3K1ExtractNLRBHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	if block := wave3K1ExtractByID(mainFrag, "div", "block-mainpagecontent"); block != "" {
		mainFrag = block
	}
	h1 := wave3K1FirstNonEmpty(waveCommonExtractH1(mainFrag), waveCommonExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}

	fields := make(map[string]string)
	for _, m := range wave3K1RxNLRBField.FindAllStringSubmatch(mainFrag, 10) {
		if len(m) >= 3 {
			k := strings.TrimSpace(m[1])
			v := waveCommonCleanText(m[2])
			if k != "" && v != "" {
				fields[k] = v
			}
		}
	}
	if fields["Case Number"] == "" {
		if cm := wave3K1RxNLRBCaseNo.FindString(baseURL + " " + mainFrag); cm != "" {
			fields["Case Number"] = cm
		}
	}

	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "nlrb-cases", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "/case/") || strings.Contains(low, ".pdf") || strings.Contains(low, "/sites/default/files/") {
			wave3K1AddLink(&links, seen, lk.URL, baseURL)
			if len(rowsMD) == 0 && strings.Contains(low, "/case/") {
				recs = append(recs, map[string]any{"source": "nlrb-cases", "title": lk.Text, "url": lk.URL})
			}
		}
	}

	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if fields["Case Number"] == "" && len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	// Reject generic "Cases" landing page without docket/case rows or case number
	if strings.Contains(urlLower, "/cases-decisions/") && fields["Case Number"] == "" && len(recs) == 0 {
		return nil
	}

	if len(recs) == 0 {
		rec := map[string]any{
			"source": "nlrb-cases",
			"title":  title,
			"url":    baseURL,
		}
		if cn := fields["Case Number"]; cn != "" {
			rec["caseNumber"] = cn
		}
		if df := fields["Date Filed"]; df != "" {
			rec["dateFiled"] = df
		}
		if st := fields["Status"]; st != "" {
			rec["status"] = st
		}
		if loc := fields["Location"]; loc != "" {
			rec["location"] = loc
		}
		if reg := fields["Region Assigned"]; reg != "" {
			rec["region"] = reg
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: National Labor Relations Board (NLRB)\n")
	for _, k := range []string{"Case Number", "Date Filed", "Status", "Location", "Region Assigned"} {
		if v := fields[k]; v != "" {
			md.WriteString("- **")
			md.WriteString(k)
			md.WriteString("**: ")
			if k == "Case Number" {
				md.WriteByte('`')
				md.WriteString(v)
				md.WriteByte('`')
			} else {
				md.WriteString(v)
			}
			md.WriteByte('\n')
		}
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Docket & Case Table\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(rawHTML, "description"),
		PublishedTime: fields["Date Filed"],
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #282 EEOC Litigation HTML ────────────────────────────────────────────────────────────────────

func wave3K1ExtractEEOCHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	if art, okA := findElementInnerLinearDeclHTML(mainFrag, "article", nil, 0); okA && art != "" {
		mainFrag = art
	}
	h1 := wave3K1FirstNonEmpty(waveCommonExtractH1(mainFrag), waveCommonExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}

	subHead := waveCommonCleanText(wave3K1ExtractByClassSub(mainFrag, "div", "press-release__site-subheading"))
	pubDate := wave3K1RxDateLike.FindString(subHead)
	if pubDate == "" {
		pubDate = wave3K1RxDateLike.FindString(waveCommonCleanText(mainFrag))
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	settlement := wave3K1RxMoney.FindString(title + " " + bodyMD)

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "/newsroom/") && len(lk.Text) >= 12 {
			recs = append(recs, map[string]any{"source": "eeoc-litigation", "title": lk.Text, "url": lk.URL})
		}
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "eeoc-litigation",
			"title":  title,
			"url":    baseURL,
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		if settlement != "" {
			rec["monetaryRelief"] = settlement
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: U.S. Equal Employment Opportunity Commission (EEOC)\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if settlement != "" {
		md.WriteString("- **Monetary Relief / Amount**: ")
		md.WriteString(settlement)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #283 FTC Cases & Proceedings HTML ────────────────────────────────────────────────────────────

func wave3K1ExtractFTCHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	h1 := wave3K1FirstNonEmpty(waveCommonExtractH1(mainFrag), waveCommonExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}

	matterNum := ""
	if mm := wave3K1RxFTCMatter.FindStringSubmatch(mainFrag); len(mm) >= 2 {
		matterNum = waveCommonCleanText(mm[1])
	}
	pubDate := wave3K1RxDateLike.FindString(waveCommonCleanText(wave3K1FirstNonEmpty(
		wave3K1ExtractByClassSub(mainFrag, "div", "field--name-field-date"),
		wave3K1ExtractByClassSub(mainFrag, "div", "field--name-field-last-updated"),
		mainFrag,
	)))

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 30) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if (strings.Contains(low, "/legal-library/browse/") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 8 {
			recs = append(recs, map[string]any{
				"source": "ftc-cases",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}

	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": "ftc-cases", "title": title, "url": baseURL}
		if matterNum != "" {
			rec["matterNumber"] = matterNum
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: Federal Trade Commission (FTC)\n")
	if matterNum != "" {
		md.WriteString("- **Matter / Docket Number**: `")
		md.WriteString(matterNum)
		md.WriteString("`\n")
	}
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #284 FCC ECFS JSON & HTML ────────────────────────────────────────────────────────────────────

func wave3K1ExtractFCCECFSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "fcc-ecfs", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "fcc-ecfs", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **System**: FCC Electronic Comment Filing System (ECFS)\n")
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #285 FCC ULS JSON & HTML ─────────────────────────────────────────────────────────────────────

func wave3K1ExtractFCCULSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "fcc-uls", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	callSign := wave3K1RxCallSign.FindString(title + " " + bodyMD)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": "fcc-uls", "title": title, "url": baseURL}
		if callSign != "" {
			rec["callSign"] = callSign
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **System**: FCC Universal Licensing System (ULS)\n")
	if callSign != "" {
		md.WriteString("- **Call Sign**: `")
		md.WriteString(callSign)
		md.WriteString("`\n")
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #286 FERC eLibrary & NRC ADAMS Dockets HTML ──────────────────────────────────────────────────

func wave3K1ExtractFERCNRCHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	agency := "NRC ADAMS"
	if strings.Contains(urlLower, "ferc.gov") || strings.Contains(strings.ToLower(title), "ferc") || strings.Contains(strings.ToLower(title), "elibrary") {
		agency = "FERC eLibrary"
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "ferc-nrc-dockets", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	accNo := wave3K1RxAccession.FindString(title + " " + bodyMD)
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "ferc-nrc-dockets",
			"agency": agency,
			"title":  title,
			"url":    baseURL,
		}
		if accNo != "" {
			rec["accessionNumber"] = accNo
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency / System**: ")
	md.WriteString(agency)
	md.WriteByte('\n')
	if accNo != "" {
		md.WriteString("- **Accession Number**: `")
		md.WriteString(accNo)
		md.WriteString("`\n")
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Docket & Document Table\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #287 CFTC, OCC & FinCEN Enforcement HTML ─────────────────────────────────────────────────────

func wave3K1ExtractFinRegHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	agency := "Financial Regulator"
	switch {
	case strings.Contains(urlLower, "cftc.gov"):
		agency = "Commodity Futures Trading Commission (CFTC)"
	case strings.Contains(urlLower, "occ.gov"):
		agency = "Office of the Comptroller of the Currency (OCC)"
	case strings.Contains(urlLower, "fincen.gov"):
		agency = "Financial Crimes Enforcement Network (FinCEN)"
	}

	h1 := wave3K1FirstNonEmpty(waveCommonExtractH1(mainFrag), waveCommonExtractH1(rawHTML))
	ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
	rawTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML))
	// On CFTC, the first <h1> is "Release Number 9331-26" and the headline is in <h1><span>...</span></h1> or <title>.
	releaseNum := ""
	if rm := wave3K1RxReleaseNum.FindStringSubmatch(h1 + " " + waveCommonCleanText(mainFrag[:minIntReg(len(mainFrag), 2048)])); len(rm) >= 2 {
		releaseNum = strings.TrimSpace(rm[1])
	}
	title := wave3K1FirstNonEmpty(ogTitle, rawTitle, h1)
	if strings.HasPrefix(strings.ToLower(h1), "release number") && rawTitle != "" {
		title = rawTitle
	} else if h1 != "" && !strings.HasPrefix(strings.ToLower(h1), "release number") {
		title = h1
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}

	pubDate := wave3K1RxDateLike.FindString(waveCommonCleanText(mainFrag[:minIntReg(len(mainFrag), 4096)]))
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 10 {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if (strings.Contains(low, "/pressroom/") || strings.Contains(low, "/news-issuances/") || strings.Contains(low, "/news/") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 10 {
			recs = append(recs, map[string]any{
				"source": "financial-regulators-enforcement",
				"agency": agency,
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "financial-regulators-enforcement",
			"agency": agency,
			"title":  title,
			"url":    baseURL,
		}
		if releaseNum != "" {
			rec["releaseNumber"] = releaseNum
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: ")
	md.WriteString(agency)
	md.WriteByte('\n')
	if releaseNum != "" {
		md.WriteString("- **Release / Bulletin**: `")
		md.WriteString(releaseNum)
		md.WriteString("`\n")
	}
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

func minIntReg(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── #288 Oversight.gov IG Reports HTML ───────────────────────────────────────────────────────────

func wave3K1ExtractOversightHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3K1TitleOpts) || waveCommonIsGenericTitle(title, &wave3K1TitleOpts) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "oversight-gov", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if len(rowsMD) == 0 && (strings.Contains(low, "/report") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 10 {
			recs = append(recs, map[string]any{
				"source": "oversight-gov",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	pubDate := wave3K1RxDateLike.FindString(waveCommonCleanText(mainFrag[:minIntReg(len(mainFrag), 4096)]))
	if len(recs) == 0 {
		rec := map[string]any{"source": "oversight-gov", "title": title, "url": baseURL}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: Oversight.gov (CIGIE Inspector General Reports)\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Reports\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

const wave3GovMaxRecords = 25

var (
	wave3GovNegShellOpts = waveNegativeShellOpts{
		SPAShellMaxBytes:     8192,
		ExtraRichBodyMarkers: []string{"__og_zeus_global_vars", "reporting-classic-app", "window.gon"},
		URL: waveNegativeURLOpts{
			RejectErrorAspx:  true,
			RejectLoginPaths: true,
		},
		Title: wave3GovTitleOpts,
		HardBodyMarkers: []string{
			"just a moment...", "error from cloudfront", "the request could not be satisfied",
			"<title>not acceptable</title>", "window.kpsdk", "kp_uidz",
			"_incapsula_resource", "incapsula incident", "x-amzn-waf-action",
		},
	}
	wave3GovJSONErrorOpts = waveJSONErrorOpts{
		CheckStatusFailWords: true,
		CheckMessageMaxKeys:  3,
	}
	wave3GovFinalizeOpts = waveFinalizeOpts{
		MaxRecords:        wave3GovMaxRecords,
		SanitizeScrapedMD: true,
		EscapeRawHTML:     true,
		SetReturnedTotal:  true,
	}
	wave3GovRxDateLike = newLazyRegexp(`\b(?:\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{2,4}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+\d{1,2},\s+\d{4})\b`)
)

func frozenB44GovRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GovMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GovMaxHTMLBytes)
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

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM extraction.
	if !wave3GovMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, probeLower, urlLower, &wave3GovNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3GovDefaultExtractorID(mode)
	}

	switch mode {
	case "govdelivery_html":
		return wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID)
	case "municipal_cms_html":
		return wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "opengov_html":
		return wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "public_bid_html":
		return wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "junar_tyler_html":
		return wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	default:
		return nil
	}
}

func wave3GovMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "govdelivery_html":
		return strings.Contains(probeLower, "shared_bulletin") ||
			strings.Contains(probeLower, "bulletin_display") ||
			strings.Contains(probeLower, "bulletin_content") ||
			strings.Contains(probeLower, "bulletin_subject") ||
			strings.Contains(probeLower, "bulletin_body") ||
			strings.Contains(urlLower, "govdelivery.com")
	case "municipal_cms_html":
		return strings.Contains(probeLower, "revize") ||
			strings.Contains(probeLower, "opencities") ||
			strings.Contains(probeLower, "visioninternet") ||
			strings.Contains(probeLower, "revizebaseurl")
	case "opengov_html":
		return strings.Contains(probeLower, "opengov") ||
			strings.Contains(probeLower, "window.__og_zeus") ||
			strings.Contains(probeLower, "rapp_standalone") ||
			strings.Contains(urlLower, "opengov.com")
	case "public_bid_html":
		return strings.Contains(probeLower, "bidnet") ||
			strings.Contains(probeLower, "bonfirehub") ||
			strings.Contains(probeLower, "bidsync") ||
			strings.Contains(probeLower, "periscope") ||
			strings.Contains(probeLower, "mets-field") ||
			strings.Contains(urlLower, "bidnetdirect.com") ||
			strings.Contains(urlLower, "bonfirehub.com") ||
			strings.Contains(urlLower, "bidsync.com")
	case "junar_tyler_html":
		return strings.Contains(probeLower, "junar") ||
			strings.Contains(probeLower, "datastreambox") ||
			strings.Contains(probeLower, "datastream/datatable") ||
			strings.Contains(probeLower, "dataviews/") ||
			strings.Contains(urlLower, "junar.com") ||
			strings.Contains(urlLower, "data.paloalto.gov") ||
			strings.Contains(urlLower, "data.tylertech.com")
	default:
		return false
	}
}

func wave3GovFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3GovMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3GovSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3GovIntPtr(n int) *int {
	v := n
	return &v
}

func wave3GovBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3GovAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3GovExtractByID(rawHTML, tagName, id string) string {
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3GovExtractByClassSub(rawHTML, tagName, classNeedle string) string {
	needle := strings.ToLower(classNeedle)
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			return okC && strings.Contains(strings.ToLower(v), needle)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(v), needle)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3GovFragToMD(frag, baseURL string) string {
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

func wave3GovExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	anchors := waveCommonExtractAnchors(frag, maxLinks*3)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, a := range anchors {
		if len(out) >= maxLinks {
			break
		}
		u := SanitizeSchemaHTTPSURL(stdhtml.UnescapeString(strings.TrimSpace(a[0])), baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := waveCommonCleanText(a[1])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

func wave3GovHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		if idx := strings.LastIndexByte(p, ':'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave3GovNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return waveCommonCleanText(tv)
	case map[string]any:
		if n := waveCommonCleanText(wave3GovStringVal(tv["name"])); n != "" {
			return n
		}
		if d := wave3GovMap(tv["data"]); d != nil {
			return waveCommonCleanText(wave3GovStringVal(d["name"]))
		}
		return ""
	case []any:
		var parts []string
		for _, el := range tv {
			if n := wave3GovNameField(el); n != "" {
				parts = append(parts, n)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func wave3GovStripHeaderChrome(rawHTML string) string {
	out := rawHTML
	for _, tag := range []string{"header", "nav"} {
		for i := 0; i < 6; i++ {
			open, ok := findOpenTagLinearDeclHTML(out, tag, nil, 0)
			if !ok {
				break
			}
			_, closeEnd, okClose := findCloseTagLinearDeclHTML(out, tag, open.openEnd)
			if !okClose {
				break
			}
			out = out[:open.index] + " " + out[closeEnd:]
		}
	}
	return out
}

func wave3GovCapRecords(recs []map[string]any, total int) ([]map[string]any, *int, *int, *bool) {
	if len(recs) == 0 {
		return nil, nil, nil, nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	if len(recs) > wave3GovMaxRecords {
		recs = recs[:wave3GovMaxRecords]
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	trunc := total > len(recs)
	if trunc {
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), nil
}

func wave3GovMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// ── #202 Granicus GovDelivery (`govdelivery_html`) ───────────────────────────────────────────────

func wave3GovExtractGovDeliveryBodyFrag(slimHTML string) string {
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		if frag := wave3GovExtractByID(slimHTML, "div", id); frag != "" {
			return frag
		}
	}
	for _, cls := range []string{"bulletin_body", "bulletin_content"} {
		if frag := wave3GovExtractByClassSub(slimHTML, "div", cls); frag != "" {
			return frag
		}
	}
	// Email HTML inside #bulletin_body / #bulletin_content frequently contains unclosed <div> tags
	// that cause balanced-div depth matching to reach EOF. Slice boundedly up to bulletin_footer / </body>.
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		open, ok := findOpenTagLinearDeclHTML(slimHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok || open.selfClosing || open.openEnd >= len(slimHTML) {
			continue
		}
		tail := slimHTML[open.openEnd:]
		if len(tail) > 262_144 {
			tail = truncateUTF8SafeFullDocGo(tail, 262_144)
		}
		endIdx := len(tail)
		for _, stopNeedle := range []string{`id="bulletin_footer"`, `id='bulletin_footer'`, `class="bulletin_footer"`, `class='bulletin_footer'`, "</body", "</html"} {
			if idx := indexFoldASCIIExtract(tail, stopNeedle); idx >= 0 && idx < endIdx {
				if lt := strings.LastIndexByte(tail[:idx], '<'); lt >= 0 {
					endIdx = lt
				} else {
					endIdx = idx
				}
			}
		}
		if endIdx > 0 {
			return tail[:endIdx]
		}
	}
	if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM && strings.TrimSpace(mFrag) != "" {
		return mFrag
	}
	if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA && strings.TrimSpace(aFrag) != "" {
		return aFrag
	}
	// Email-style GovDelivery templates wrap the entire bulletin inside a layout <table>.
	bestTable := ""
	pos := 0
	for i := 0; i < 8 && pos < len(slimHTML); i++ {
		openT, okT := findOpenTagLinearDeclHTML(slimHTML, "table", nil, pos)
		if !okT {
			break
		}
		if openT.selfClosing {
			pos = openT.openEnd
			continue
		}
		innerT, okInner := findElementInnerLinearDeclHTML(slimHTML, "table", nil, openT.index)
		if okInner && len(innerT) > len(bestTable) {
			bestTable = innerT
		}
		pos = openT.openEnd
		if okInner {
			pos = openT.openEnd + len(innerT)
		}
	}
	if len(strings.Fields(waveCommonCleanText(bestTable))) >= 5 {
		return bestTable
	}
	if bFrag, okB := findElementInnerLinearDeclHTML(slimHTML, "body", nil, 0); okB {
		return bFrag
	}
	return ""
}

func wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 393_216 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 393_216)
	}

	subjFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(slimHTML, "h1", "bulletin_subject"),
		wave3GovExtractByClassSub(slimHTML, "div", "bulletin_subject"),
	)
	h1 := wave3GovFirstNonEmpty(waveCommonCleanText(subjFrag), waveCommonExtractH1(slimHTML))
	if h1 != "" && waveCommonIsGenericTitle(h1, &wave3GovTitleOpts) {
		h1 = ""
	}
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(headProbe, "og:title"), waveCommonCleanText(extractTitleLinearQuick(headProbe)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	bodyFrag := wave3GovExtractGovDeliveryBodyFrag(slimHTML)
	var bodyMD string
	if strings.TrimSpace(bodyFrag) != "" {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+bodyFrag+"</body></html>", FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         false,
			IncludeImages:           false,
			IsFragment:              false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		bodyMD = strings.TrimSpace(doc.Markdown)
	}
	if len(strings.Fields(bodyMD)) < 5 {
		return nil
	}

	headerFrag := wave3GovExtractByID(slimHTML, "div", "bulletin_header")
	headerTxt := waveCommonCleanText(headerFrag)
	pubDate := wave3GovRxDateLike.FindString(headerTxt + " " + waveCommonCleanText(wave3GovExtractByID(slimHTML, "div", "bulletin_footer")))

	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(bodyFrag, baseURL, 25) {
		wave3GovAddLink(&links, seen, lk.URL, baseURL)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Granicus GovDelivery\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if headerTxt != "" && len(headerTxt) <= 180 {
		md.WriteString("- **Sender**: ")
		md.WriteString(headerTxt)
		md.WriteByte('\n')
	}
	md.WriteString("\n## Bulletin\n\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	rec := map[string]any{
		"source": "granicus-govdelivery",
		"title":  title,
		"url":    baseURL,
	}
	if pubDate != "" {
		rec["date"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(headProbe, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3GovIntPtr(1),
		Returned:      wave3GovIntPtr(1),
	}
}

// ── #203 Municipal CMS Pack (`municipal_cms_html`) ───────────────────────────────────────────────

func wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	platform := "revize"
	if strings.Contains(probeLower, "opencities") || strings.Contains(probeLower, "visioninternet") {
		platform = "opencities"
	}
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 786_432 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 786_432)
	}

	ogTitle := waveCommonExtractMetaBounded(headProbe, "og:title")
	pageTitle := waveCommonCleanText(extractTitleLinearQuick(headProbe))
	h1 := waveCommonExtractH1(slimHTML)
	if h1 != "" {
		if waveCommonIsNegativeTitle(h1, &wave3GovTitleOpts) {
			return nil
		}
		if waveCommonIsGenericTitle(h1, &wave3GovTitleOpts) {
			h1 = ""
		}
	}
	title := wave3GovFirstNonEmpty(h1, ogTitle, pageTitle)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	var bodyFrag string
	if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main-content"); bodyFrag == "" {
		if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main"); bodyFrag == "" {
			if bodyFrag = wave3GovExtractByID(slimHTML, "div", "post"); bodyFrag == "" {
				if bodyFrag = wave3GovExtractByID(slimHTML, "main", "main"); bodyFrag == "" {
					if bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "document-center"); bodyFrag == "" {
						bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "main-content")
					}
				}
			}
		}
	}
	if bodyFrag == "" {
		if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM {
			bodyFrag = mFrag
		} else if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA {
			bodyFrag = aFrag
		}
	}
	if len(bodyFrag) > 80*1024 {
		bodyFrag = truncateUTF8SafeFullDocGo(bodyFrag, 80*1024)
	}
	bodyMD := wave3GovFragToMD(bodyFrag, baseURL)

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	linkSource := bodyFrag
	if linkSource == "" {
		linkSource = slimHTML
	}
	for _, lk := range wave3GovExtractLinks(linkSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.HasSuffix(lowU, ".pdf") || strings.Contains(lowU, "document_center") ||
			strings.Contains(lowU, "agenda") || strings.Contains(lowU, "minutes") ||
			strings.Contains(lowU, "revize") {
			if !seen[lk.URL] {
				wave3GovAddLink(&links, seen, lk.URL, baseURL)
				recs = append(recs, map[string]any{
					"source":   "municipal-cms-pack",
					"platform": platform,
					"title":    lk.Text,
					"url":      lk.URL,
				})
			}
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}

	desc := waveCommonExtractMetaBounded(headProbe, "description")
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **CMS Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if desc != "" {
		md.WriteString("- **Summary**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if len(recs) > 0 {
		md.WriteString("\n## Documents & Resources\n\n| Title | URL |\n|---|---|\n")
		capN := len(recs)
		if capN > wave3GovMaxRecords {
			capN = wave3GovMaxRecords
		}
		for _, r := range recs[:capN] {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #204 BoardDocs (`boarddocs_text` & `boarddocs_html` are 100% pure-data dslV2 as of batch 37) ─

// ── #205 CivicClerk (`civicclerk_json` & `civicclerk_html`) ──────────────────────────────────────

// ── #206 PrimeGov (`primegov_html`; the JSON twins are `dsl: 2`) ────────────────────────────────────────────

// ── #207 Agenda Portal Pack (`agenda_portal_html`) ───────────────────────────────────────────────

// ── #209 Accela Citizen Access (`accela_html`, strictly read-only GET) ───────────────────────────

// ── #210 Tyler EnerGov (`tyler_energov_json` & `tyler_energov_html`) ────────────────────────────

// ── #211 OpenGov Portals (`opengov_json` & `opengov_html`) ───────────────────────────────────────

func wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	rawTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML))
	if waveCommonIsNegativeTitle(rawTitle, &wave3GovTitleOpts) {
		return nil
	}

	var entityName, fiscalYear, desc string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	hasGonAssign := strings.Contains(rawHTML, "window.gon =") || strings.Contains(rawHTML, "window.gon=")
	hasOpenGovMarkers := hasGonAssign ||
		strings.Contains(rawHTML, "window.__data") ||
		strings.Contains(rawHTML, "__OG_ZEUS_GLOBAL_VARS") ||
		strings.Contains(rawHTML, "reporting-classic-app")
	if hasOpenGovMarkers {
		var gon map[string]any
		if strings.Contains(rawHTML, "window.gon =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.gon=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon=", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data=", 262144)
		}
		if gon != nil {
			entityName = wave3GovFirstNonEmpty(
				wave3GovPlain(getByDotPath(gon, "entity.name"), 180),
				wave3GovPlain(getByDotPath(gon, "site.name"), 180),
				wave3GovPlain(gon["entityName"], 180),
			)
			fiscalYear = wave3GovPlain(gon["currentFiscalYear"], 24)
			if views := wave3GovSlice(gon["views"]); len(views) > 0 {
				for _, v := range views {
					vm := wave3GovMap(v)
					if vm == nil {
						continue
					}
					vt := wave3GovFirstNonEmpty(wave3GovPlain(vm["title"], 180), wave3GovPlain(vm["name"], 180))
					if vt != "" {
						recs = append(recs, map[string]any{
							"source": "opengov-portals",
							"title":  vt,
							"id":     wave3GovPlain(vm["id"], 64),
						})
					}
				}
			}
		}
		if zeus := wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__OG_ZEUS_GLOBAL_VARS", 131072); zeus != nil {
			entityName = wave3GovFirstNonEmpty(entityName, wave3GovPlain(zeus["entityName"], 180), wave3GovPlain(zeus["title"], 180))
		}
	}

	h1 := waveCommonExtractH1(rawHTML)
	if h1 != "" && waveCommonIsNegativeTitle(h1, &wave3GovTitleOpts) {
		return nil
	}
	ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
	desc = waveCommonExtractMetaBounded(rawHTML, "description")
	if waveCommonIsNegativeTitle(ogTitle, &wave3GovTitleOpts) || waveCommonIsNegativeTitle(desc, &wave3GovTitleOpts) {
		return nil
	}
	title := wave3GovFirstNonEmpty(entityName, h1, ogTitle, rawTitle)
	if title == "" && (hasOpenGovMarkers || strings.Contains(strings.ToLower(baseURL), "opengov.com")) {
		if descTitle := wave3GovPlain(desc, 140); descTitle != "" && !waveCommonIsGenericTitle(descTitle, &wave3GovTitleOpts) {
			title = descTitle
		} else if host := waveCommonHostOf(baseURL); host != "" {
			title = "OpenGov Transparency — " + host
		}
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 25) {
		if strings.Contains(strings.ToLower(lk.URL), "opengov.com") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	bodyMD := wave3GovFragToMD(wave3GovFirstNonEmpty(wave3GovExtractByID(rawHTML, "main", "main"), wave3GovExtractByID(rawHTML, "div", "App")), baseURL)
	hasTransparencySignal := hasOpenGovMarkers && (desc != "" || len(links) > 0 || strings.Contains(strings.ToLower(baseURL), "/transparency"))
	if len(recs) == 0 && entityName == "" && len(strings.Fields(bodyMD)) < 15 && !hasTransparencySignal {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "opengov-portals",
			"title":  title,
			"url":    baseURL,
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: OpenGov Portal\n")
	if fiscalYear != "" {
		md.WriteString("- **Fiscal Year**: ")
		md.WriteString(fiscalYear)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("- **Description**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #212 Public Bid Portals (`public_bid_html`) ──────────────────────────────────────────────────

func wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	platform := "bidnet"
	if strings.Contains(probeLower, "bonfirehub") || strings.Contains(urlLower, "bonfirehub.com") {
		platform = "bonfire"
	} else if strings.Contains(probeLower, "bidsync") || strings.Contains(probeLower, "periscope") || strings.Contains(urlLower, "bidsync.com") {
		platform = "periscope"
	}

	// Strip header/nav (including BidNet's header .loginWindow password dropdown!) before checking bid content.
	mainSource := wave3GovStripHeaderChrome(rawHTML)
	mainLower := asciiLowerExtractString(mainSource)

	// Extract BidNet .mets-field pairs (using balanced div scanner because mets-field contains nested label/body divs)
	type kvPair struct{ K, V string }
	var fields []kvPair
	pos := 0
	for i := 0; i < 60 && pos < len(mainSource); i++ {
		open, ok := findOpenTagLinearDeclHTML(mainSource, "div", func(attrStr string) bool {
			c, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			if !okC {
				return false
			}
			lc := strings.ToLower(c)
			return strings.Contains(lc, "mets-field") && !strings.Contains(lc, "mets-field-body") && !strings.Contains(lc, "mets-field-label")
		}, pos)
		if !ok {
			break
		}
		chunk, okDiv := extractBalancedDivAtDeclHTML(mainSource, open.index)
		if !okDiv {
			pos = open.openEnd
			continue
		}
		pos = open.openEnd + len(chunk)
		lbl := waveCommonCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-label"))
		if lbl == "" {
			lbl = waveCommonCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-label"))
		}
		val := waveCommonCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-body"))
		if val == "" {
			val = waveCommonCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-body"))
		}
		if lbl != "" && val != "" {
			fields = append(fields, kvPair{K: strings.TrimSuffix(lbl, ":"), V: val})
		}
	}

	var orgName string
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 20) {
		if wave3GovHasType(obj, "Organization", "GovernmentOrganization") {
			orgName = wave3GovNameField(obj["name"])
			break
		}
	}

	h1 := waveCommonExtractH1(mainSource)
	if h1 == "" {
		h1 = waveCommonExtractH1(rawHTML)
	}
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	// Collect solicitation links
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(mainSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/solicitations/") ||
			strings.Contains(lowU, "/portal/opportunities/") ||
			strings.Contains(lowU, "biddetail") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source":   "public-bid-portals",
				"platform": platform,
				"title":    lk.Text,
				"url":      lk.URL,
			})
		}
	}

	hasBidData := len(fields) > 0 || len(recs) > 0
	if !hasBidData {
		// Genuinely login-gated detail/download pages without bid metadata -> return nil so ClassifyContentState emits login_wall!
		if strings.Contains(mainLower, `type="password"`) ||
			strings.Contains(mainLower, `type='password'`) ||
			strings.Contains(mainLower, "register to download") ||
			strings.Contains(mainLower, "must be logged in") ||
			strings.Contains(mainLower, "sign in to view") ||
			strings.Contains(mainLower, "log in to view") {
			return nil
		}
		bodyMD := wave3GovFragToMD(mainSource, baseURL)
		if len(strings.Fields(bodyMD)) < 25 {
			return nil
		}
	}

	if len(recs) == 0 {
		rec := map[string]any{
			"source":   "public-bid-portals",
			"platform": platform,
			"title":    title,
			"url":      baseURL,
		}
		if orgName != "" {
			rec["agency"] = orgName
		}
		for _, f := range fields {
			lk := strings.ToLower(f.K)
			switch {
			case strings.Contains(lk, "closing") || strings.Contains(lk, "due"):
				rec["closingDate"] = f.V
			case strings.Contains(lk, "reference") || strings.Contains(lk, "solicitation") || strings.Contains(lk, "bid number"):
				rec["solicitationId"] = f.V
			case strings.Contains(lk, "location") || strings.Contains(lk, "state"):
				rec["location"] = f.V
			}
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if orgName != "" {
		md.WriteString("- **Agency**: ")
		md.WriteString(orgName)
		md.WriteByte('\n')
	}
	for _, f := range fields {
		md.WriteString("- **")
		md.WriteString(f.K)
		md.WriteString("**: ")
		md.WriteString(f.V)
		md.WriteByte('\n')
	}
	if desc := waveCommonExtractMetaBounded(rawHTML, "description"); desc != "" {
		md.WriteString("\n## Solicitation Summary\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if mainFrag, okM := findElementInnerLinearDeclHTML(mainSource, "main", nil, 0); okM {
		if mainMD := wave3GovFragToMD(mainFrag, baseURL); mainMD != "" && len(strings.Fields(mainMD)) >= 10 {
			md.WriteString("\n## Details\n\n")
			md.WriteString(mainMD)
			md.WriteByte('\n')
		}
	}
	if len(recs) > 1 {
		md.WriteString("\n## Open Solicitations\n\n| Solicitation | URL |\n|---|---|\n")
		cappedTmp, _, _, _ := wave3GovCapRecords(recs, len(recs))
		for _, r := range cappedTmp {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #213 ArcGIS Hub (`arcgis_hub_json` & `arcgis_hub_html`) ────────────────────────────────────

// ── #216 Junar & Tyler Data & Insights (`junar_tyler_json` & `junar_tyler_html`) ─────────────────

func wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	dsFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(rawHTML, "div", "dataStreamBox"),
		wave3GovExtractByClassSub(rawHTML, "div", "datastream"),
		wave3GovExtractByID(rawHTML, "main", "main"),
	)
	bodyMD := wave3GovFragToMD(dsFrag, baseURL)

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3GovExtractLinks(wave3GovFirstNonEmpty(dsFrag, rawHTML), baseURL, 35) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/dataviews/") || strings.Contains(lowU, "/datastreams/") || strings.HasSuffix(lowU, ".csv") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source": "junar-tyler-data",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 10 && !strings.Contains(probeLower, "datatable") {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "junar-tyler-data",
			"title":  title,
			"url":    baseURL,
		})
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Junar / Tyler Open Data\n")
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

var (
	wave3FinTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"forbidden", "blocked"},
		ExtraGenericTitles: []string{
			"search", "login", "log in", "signin", "sign in",
			"emma", "msrb emma", "ffiec cdr", "federal reserve",
		},
	}
	wave3FinNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		CheckOGURL404:         true,
		CheckPasswordWall:     true,
		PasswordExemptMarkers: []string{"h15table", "cusip"},
		SPAShellMaxBytes:      0,
		UseRootDivRegex:       true,
		IncludeMainContentDiv: true,
		ExtraRichBodyMarkers:  []string{"<select"},
		URL: waveNegativeURLOpts{
			RejectPageNotFound: true,
			RejectError1:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
		},
		Title: wave3FinTitleOpts,
		HardBodyMarkers: []string{
			"awselb/2.0", "403 forbidden", "cf-mitigated", "just a moment...",
			"checking your browser", "error from cloudfront",
			"the request could not be satisfied", "the requested url was rejected",
			"your support id is", "_incapsula_resource", "incapsula incident",
			"scheduled maintenance", "down for maintenance", "temporarily unavailable",
			"site maintenance", "server error in '/' application",
			"runtime error", "you must log in to continue", `id="login_form"`,
		},
	}

	wave3FinRxCUSIP        = newLazyRegexp(`\b([0-9A-Z]{6}[0-9A-Z*@#]{2}[0-9])\b`)
	wave3FinRxCUSIPLabeled = newLazyRegexp(`(?i)\bCUSIP\s*(?:No\.?|Number|#|:)?\s*([0-9A-Za-z]{9})\b`)
	wave3FinRxCoupon       = newLazyRegexp(`(?i)\b(?:coupon(?:\s+rate)?|interest\s+rate)\s*:?\s*([0-9]+(?:\.[0-9]+)?\s*%)`)
	wave3FinRxMaturity     = newLazyRegexp(`(?i)\bmaturity\s+date\s*:?\s*([A-Za-z0-9,/\- ]{4,32})`)
	wave3FinRxDatedDate    = newLazyRegexp(`(?i)\bdated\s+date\s*:?\s*([A-Za-z0-9,/\- ]{4,32})`)
	wave3FinRxAmount       = newLazyRegexp(`(?i)\b(?:par\s+amount|offering\s+amount|principal\s+amount|issue\s+amount)\s*:?\s*(\$[0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
)

func frozenB44FinanceRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3FinanceHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3FinanceMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3FinanceMaxHTMLBytes)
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

	if !wave3FinMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, probeLower, urlLower, &wave3FinNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3FinDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "fed_h15_html":
		res = wave3FinExtractFedH15HTML(rawHTML, baseURL, extractorID)
	case "msrb_emma_html":
		res = wave3FinExtractMSRBEmmaHTML(rawHTML, baseURL, extractorID)
	case "ffiec_cdr_html":
		res = wave3FinExtractFFIECCDRHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3FinFinalizePostFetch(res)
}

func wave3FinMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "fed_h15_html":
		return strings.Contains(urlLower, "federalreserve.gov") ||
			strings.Contains(probeLower, "h15table") ||
			strings.Contains(probeLower, "selected interest rates") ||
			strings.Contains(probeLower, "federal reserve") ||
			strings.Contains(probeLower, "datadownload")
	case "msrb_emma_html":
		return strings.Contains(urlLower, "msrb.org") ||
			strings.Contains(probeLower, "emma.msrb.org") ||
			strings.Contains(probeLower, "municipal securities rulemaking board") ||
			strings.Contains(probeLower, "cusip") ||
			strings.Contains(probeLower, "official statement")
	case "ffiec_cdr_html":
		return strings.Contains(urlLower, "cdr.ffiec.gov") ||
			strings.Contains(probeLower, "central data repository") ||
			strings.Contains(probeLower, "ffiec") ||
			strings.Contains(probeLower, "managefacsimiles") ||
			strings.Contains(probeLower, "downloadbulkdata") ||
			strings.Contains(probeLower, "ubpr")
	default:
		return false
	}
}

func wave3FinFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3FinanceMaxRecords {
		if res.Total == nil {
			res.Total = wave3FinIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3FinanceMaxRecords]
		res.Returned = wave3FinIntPtr(len(res.Records))
		res.Truncated = wave3FinBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3FinSafeHTTPSLink(raw, baseURL string) string {
	t := strings.TrimSpace(raw)
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(strings.ToLower(t), "javascript:") {
		return ""
	}
	if strings.HasPrefix(t, "https://") {
		if isSafePublicTwinURL(t) {
			return t
		}
		return ""
	}
	if baseURL != "" {
		bu, err := url.Parse(baseURL)
		if err == nil {
			ru, err2 := url.Parse(t)
			if err2 == nil {
				abs := bu.ResolveReference(ru).String()
				if isSafePublicTwinURL(abs) {
					return abs
				}
			}
		}
	}
	return ""
}

func wave3FinExtractFedH15HTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3FinFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		waveCommonExtractTitleBounded(rawHTML),
	)
	if waveCommonIsNegativeTitle(title, &wave3FinTitleOpts) {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	addLink := func(href string) {
		if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
			seenLinks[safe] = true
			links = append(links, safe)
		}
	}
	for _, a := range doc.Select("a", 60) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "/datadownload/") || strings.Contains(hl, "/releases/h15") {
			addLink(href)
		}
	}

	// Primary path: #h15table on /releases/h15/
	rows := doc.TableRows("#h15table")
	if len(rows) < 2 {
		rows = doc.TableRows("table")
	}
	var records []map[string]any
	var md strings.Builder
	if title == "" {
		title = "Federal Reserve H.15 Selected Interest Rates"
	}
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")

	totalRows := 0
	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 8 {
			cols = 8
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = SanitizeSchemaPlainField(hdr[i], 60)
			if cleanHdr[i] == "" {
				cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
			}
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
			if len(r) == 0 {
				continue
			}
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 120)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				for c, hName := range cleanHdr {
					key := hName
					if c == 0 {
						key = "instrument"
					}
					if dr[c] != "" {
						rec[key] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("## Selected Interest Rates\n\n")
			md.WriteString(waveCommonBuildGFMTable(cleanHdr, tblRows))
			md.WriteString("\n\n")
		}
	}

	// Secondary path: Choose.aspx selection options
	if len(records) == 0 {
		var options []string
		for _, opt := range doc.Select("select option", 40) {
			txt := SanitizeSchemaPlainField(opt.Text(), 140)
			val := SanitizeSchemaPlainField(opt.AttrOrEmpty("value"), 80)
			if txt != "" {
				options = append(options, txt)
				if len(records) < wave3FinanceMaxRecords {
					rec := map[string]any{"label": txt}
					if val != "" {
						rec["value"] = val
					}
					records = append(records, rec)
				}
			}
		}
		if len(options) > 0 {
			totalRows = len(options)
			md.WriteString("## Available Data Download Options\n\n")
			for i, o := range options {
				if i >= wave3FinanceMaxRecords {
					break
				}
				md.WriteString("- ")
				md.WriteString(escapeDeclMarkdownBrackets(o))
				md.WriteByte('\n')
			}
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 {
		// Require at least meaningful content from H.15 release page if no table/options matched
		if !strings.Contains(asciiLowerExtractString(rawHTML), "h15") && !strings.Contains(asciiLowerExtractString(rawHTML), "interest rate") {
			return nil
		}
		ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		body := strings.TrimSpace(ext.Markdown)
		if len(body) < 80 {
			return nil
		}
		md.WriteString(body)
	}

	if len(links) > 0 {
		md.WriteString("## Data Download Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

func wave3FinExtractMSRBEmmaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 220)
	metaTitle := waveCommonExtractTitleBounded(rawHTML)
	title := wave3FinFirstNonEmpty(h1, metaTitle)
	if waveCommonIsNegativeTitle(title, &wave3FinTitleOpts) || waveCommonIsGenericTitle(title, &wave3FinTitleOpts) {
		if doc.First("table") == nil && doc.First("dl") == nil {
			return nil
		}
	}

	bodyText := SanitizeSchemaPlainField(doc.Text("main"), 8000)
	if bodyText == "" {
		bodyText = SanitizeSchemaPlainField(doc.Text("body"), 8000)
	}
	cusip := ""
	if m := wave3FinRxCUSIPLabeled.FindStringSubmatch(bodyText); len(m) >= 2 {
		cusip = strings.ToUpper(m[1])
	} else if m := wave3FinRxCUSIP.FindStringSubmatch(strings.ToUpper(baseURL + " " + title + " " + bodyText)); len(m) >= 2 {
		cusip = m[1]
	}

	dl := doc.DLMap("dl")
	rows := doc.TableRows("table")

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range doc.Select("a", 60) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "official") || strings.Contains(hl, "/er/") || strings.Contains(hl, "/security/") || strings.Contains(hl, "/issueview/") || strings.HasSuffix(hl, ".pdf") {
			if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
				seenLinks[safe] = true
				links = append(links, safe)
			}
		}
	}

	coupon := ""
	if m := wave3FinRxCoupon.FindStringSubmatch(bodyText); len(m) >= 2 {
		coupon = SanitizeSchemaPlainField(m[1], 32)
	}
	maturity := ""
	if m := wave3FinRxMaturity.FindStringSubmatch(bodyText); len(m) >= 2 {
		maturity = SanitizeSchemaPlainField(m[1], 40)
	}
	dated := ""
	if m := wave3FinRxDatedDate.FindStringSubmatch(bodyText); len(m) >= 2 {
		dated = SanitizeSchemaPlainField(m[1], 40)
	}
	amount := ""
	if m := wave3FinRxAmount.FindStringSubmatch(bodyText); len(m) >= 2 {
		amount = SanitizeSchemaPlainField(m[1], 40)
	}

	// Require genuine EMMA municipal security / disclosure content
	if cusip == "" && len(dl) == 0 && len(rows) < 2 && len(links) == 0 {
		return nil
	}

	if title == "" {
		if cusip != "" {
			title = "MSRB EMMA Security " + cusip
		} else {
			title = "MSRB EMMA Municipal Bond Disclosure"
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	if cusip != "" {
		md.WriteString("- **CUSIP:** `")
		md.WriteString(sanitizeDeclInlineCodeVal(cusip))
		md.WriteString("`\n")
	}
	for _, pair := range [][2]string{
		{"Coupon Rate", coupon},
		{"Maturity Date", maturity},
		{"Dated Date", dated},
		{"Amount", amount},
	} {
		if pair[1] != "" {
			md.WriteString("- **")
			md.WriteString(pair[0])
			md.WriteString(":** ")
			md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
			md.WriteByte('\n')
		}
	}
	if len(dl) > 0 {
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			ck := SanitizeSchemaPlainField(k, 80)
			cv := SanitizeSchemaPlainField(dl[k], 200)
			if ck != "" && cv != "" {
				md.WriteString("- **")
				md.WriteString(escapeDeclMarkdownBrackets(ck))
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(cv))
				md.WriteByte('\n')
			}
		}
	}

	var records []map[string]any
	totalRows := 0
	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 6 {
			cols = 6
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = wave3FinFirstNonEmpty(SanitizeSchemaPlainField(hdr[i], 60), fmt.Sprintf("Col %d", i+1))
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
			if len(r) == 0 {
				continue
			}
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 140)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				if cusip != "" {
					rec["cusip"] = cusip
				}
				for c, hName := range cleanHdr {
					if dr[c] != "" {
						rec[hName] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("\n## Securities & Disclosures\n\n")
			md.WriteString(waveCommonBuildGFMTable(cleanHdr, tblRows))
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 && (cusip != "" || len(dl) > 0) {
		rec := map[string]any{"title": title}
		if cusip != "" {
			rec["cusip"] = cusip
		}
		if coupon != "" {
			rec["coupon"] = coupon
		}
		if maturity != "" {
			rec["maturityDate"] = maturity
		}
		if amount != "" {
			rec["amount"] = amount
		}
		records = append(records, rec)
		totalRows = 1
	}

	if len(links) > 0 {
		md.WriteString("\n## Disclosure Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

// ── #392 FFIEC Central Data Repository (HTML + JSON) ────────────────────────────────────────────

func wave3FinExtractFFIECCDRHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3FinFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("h2"), 200),
		waveCommonExtractTitleBounded(rawHTML),
	)
	if waveCommonIsNegativeTitle(title, &wave3FinTitleOpts) || waveCommonIsGenericTitle(title, &wave3FinTitleOpts) {
		if doc.First("table") == nil && doc.First("select") == nil {
			return nil
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range doc.Select("a", 80) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "/public/") || strings.Contains(hl, "download") || strings.Contains(hl, "facsimile") || strings.Contains(hl, "xbrl") || strings.Contains(hl, "ubpr") {
			if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
				seenLinks[safe] = true
				links = append(links, safe)
			}
		}
	}

	var periods []string
	var products []string
	for _, sel := range doc.Select("select", 10) {
		selName := strings.ToLower(sel.AttrOrEmpty("name") + " " + sel.AttrOrEmpty("id"))
		isPeriod := strings.Contains(selName, "period") || strings.Contains(selName, "date") || strings.Contains(selName, "quarter")
		for _, opt := range sel.Select("option", 30) {
			txt := SanitizeSchemaPlainField(opt.Text(), 140)
			if txt == "" || strings.HasPrefix(strings.ToLower(txt), "--") || strings.EqualFold(txt, "select") {
				continue
			}
			if isPeriod || wave3FinIsValidDateToken(txt) {
				periods = append(periods, txt)
			} else {
				products = append(products, txt)
			}
		}
	}

	rows := doc.TableRows("table")
	var records []map[string]any
	totalRows := 0
	var md strings.Builder
	if title == "" {
		title = "FFIEC Central Data Repository"
	}
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")

	if len(products) > 0 {
		md.WriteString("## Data Products & Report Types\n\n")
		for i, p := range products {
			if i >= wave3FinanceMaxRecords {
				break
			}
			md.WriteString("- ")
			md.WriteString(escapeDeclMarkdownBrackets(p))
			md.WriteByte('\n')
		}
		md.WriteByte('\n')
	}

	if len(periods) > 0 {
		md.WriteString("## Reporting Periods\n\n")
		limit := len(periods)
		if limit > 12 {
			limit = 12
		}
		md.WriteString("- **Available Periods:** ")
		md.WriteString(escapeDeclMarkdownBrackets(strings.Join(periods[:limit], ", ")))
		md.WriteString("\n\n")
	}

	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 6 {
			cols = 6
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = wave3FinFirstNonEmpty(SanitizeSchemaPlainField(hdr[i], 60), fmt.Sprintf("Col %d", i+1))
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
			if len(r) == 0 {
				continue
			}
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 140)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				for c, hName := range cleanHdr {
					if dr[c] != "" {
						rec[hName] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("## CDR Records\n\n")
			md.WriteString(waveCommonBuildGFMTable(cleanHdr, tblRows))
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 && (len(products) > 0 || len(periods) > 0) {
		for _, p := range products {
			if len(records) >= wave3FinanceMaxRecords {
				break
			}
			records = append(records, map[string]any{"product": p})
			totalRows++
		}
		if len(records) == 0 {
			for _, per := range periods {
				if len(records) >= wave3FinanceMaxRecords {
					break
				}
				records = append(records, map[string]any{"reportingPeriod": per})
				totalRows++
			}
		}
	}

	if len(records) == 0 && len(links) == 0 {
		return nil
	}

	if len(links) > 0 {
		md.WriteString("\n## Public CDR Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

const wave3SecMaxSnippetByte = 2400

var (
	wave3SecRxCVE     = newLazyRegexp(`(?i)\bCVE-\d{4}-\d{4,7}\b`)
	wave3SecRxEDBID   = newLazyRegexp(`(?i)(?:/exploits/|EDB-ID\s*:?\s*)(\d{1,8})`)
	wave3SecRxASN     = newLazyRegexp(`(?i)\bAS\d{1,10}\b`)
	wave3SecRxPreCode = newLazyRegexp(`(?is)<pre\b[^>]*>(.*?)</pre>|<code\b[^>]*>(.*?)</code>`)
)

var wave3SecTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "forbidden", "bad gateway", "502 bad gateway",
	},
	ExtraGenericTitles: []string{
		"search", "crt.sh", "bgp.he.net", "cve record",
	},
}

var wave3SecNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title:                 wave3SecTitleOpts,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	CheckAppRootPrefix:    true,
	FullScanRichBodyMaxB:  -1,
	HardBodyMarkers: []string{
		"just a moment...", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "var dd=", "var dd =", "dd={'rt'",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "anubis_version", "anubis_challenge",
		"cae-xauth-err", "scheduled maintenance", "down for maintenance",
		"temporarily unavailable", "502 bad gateway",
	},
}

var wave3SecJSONErrOpts = waveJSONErrorOpts{
	CheckStatusFailWords: true,
	CheckTypeError:       true,
	CheckMessageMaxKeys:  4,
}

func frozenB44SecurityIntelRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3SecurityIntelHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if mode == "bgp_he_html" {
		if len(rawHTML) > wave3SecBGPHEMaxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecBGPHEMaxBytes)
		}
	} else if len(rawHTML) > wave3SecMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecMaxHTMLBytes)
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
	if !wave3SecMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3SecNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3SecDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "cisa_kev_html":
		res = wave3SecExtractCISAKEVHTML(rawHTML, baseURL, extractorID)
	case "mitre_attack_html":
		res = wave3SecExtractMitreAttackHTML(rawHTML, baseURL, extractorID)
	case "mitre_cwe_capec_html":
		res = wave3SecExtractMitreCWECAPECHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "cve_org_html":
		res = wave3SecExtractCVEOrgHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cisa_advisories_html":
		res = wave3SecExtractCISAAdvisoriesHTML(rawHTML, baseURL, extractorID)
	case "exploit_db_html":
		res = wave3SecExtractExploitDBHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cert_transparency_html":
		res = wave3SecExtractCertTransparencyHTML(rawHTML, baseURL, extractorID)
	case "bgp_he_html":
		res = wave3SecExtractBGPHEHTML(rawHTML, probeLower, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3SecFinalizePostFetch(res)
}

func wave3SecMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "cisa_kev_html":
		return strings.Contains(urlLower, "known-exploited-vulnerabilities-catalog") ||
			strings.Contains(probeLower, "known exploited vulnerabilities") ||
			strings.Contains(probeLower, "known_exploited_vulnerabilities")
	case "mitre_attack_html":
		return strings.Contains(urlLower, "attack.mitre.org") ||
			strings.Contains(probeLower, "attack.mitre.org") ||
			strings.Contains(probeLower, "card-data") ||
			strings.Contains(probeLower, "description-body") ||
			strings.Contains(probeLower, "mitre att&ck")
	case "mitre_cwe_capec_html":
		return strings.Contains(urlLower, "cwe.mitre.org") ||
			strings.Contains(urlLower, "capec.mitre.org") ||
			strings.Contains(probeLower, "cwe-") ||
			strings.Contains(probeLower, "capec-")
	case "cve_org_html":
		return strings.Contains(urlLower, "cve.org") ||
			strings.Contains(probeLower, "cve-") ||
			strings.Contains(probeLower, "common vulnerabilities and exposures")
	case "cisa_advisories_html":
		return strings.Contains(urlLower, "cisa.gov") ||
			strings.Contains(probeLower, "cisa.gov") ||
			strings.Contains(probeLower, "l-page__main") ||
			strings.Contains(probeLower, "icsa-") ||
			strings.Contains(probeLower, "icsma-")
	case "exploit_db_html":
		return strings.Contains(urlLower, "exploit-db.com") ||
			strings.Contains(probeLower, "exploit-db") ||
			strings.Contains(probeLower, "exploit database") ||
			strings.Contains(probeLower, "edb-id")
	case "cert_transparency_html":
		return strings.Contains(urlLower, "crt.sh") ||
			strings.Contains(probeLower, "crt.sh") ||
			strings.Contains(probeLower, "certificate search") ||
			strings.Contains(probeLower, "logged at")
	case "bgp_he_html":
		return strings.Contains(urlLower, "bgp.he.net") ||
			strings.Contains(probeLower, "bgp.he.net") ||
			strings.Contains(probeLower, "asinfo") ||
			strings.Contains(probeLower, "hurricane electric")
	default:
		return false
	}
}

func wave3SecFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3SecMaxRecords {
		if res.Total == nil {
			res.Total = wave3SecIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3SecMaxRecords]
		res.Returned = wave3SecIntPtr(len(res.Records))
		res.Truncated = wave3SecBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3SecFloatVal(v any) (float64, bool) {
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

func wave3SecFragToMD(frag, baseURL string) string {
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

func wave3SecExtractCVEs(text string, max int) []string {
	if text == "" {
		return nil
	}
	matches := wave3SecRxCVE.FindAllString(text, max*3)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		up := strings.ToUpper(m)
		if !seen[up] {
			seen[up] = true
			out = append(out, up)
			if len(out) >= max {
				break
			}
		}
	}
	return out
}

// ── #315 CISA KEV (HTML; the JSON and CSV feeds run the adapter's dslV2 routes) ─────────────────────

func wave3SecExtractCISAKEVHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > wave3SecMaxHTMLBytes {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, wave3SecMaxHTMLBytes)
	}

	h1 := ""
	if h1Inner, okH1 := findElementInnerLinearDeclHTML(slimHTML, "h1", nil, 0); okH1 {
		h1 = SanitizeSchemaPlainField(waveCommonCleanText(h1Inner), 240)
		if waveCommonIsGenericTitle(h1, &wave3SecTitleOpts) {
			h1 = ""
		}
	}
	ogTitle := SanitizeSchemaPlainField(extractMetaContentDeclHTML(headProbe, "og:title"), 240)
	if waveCommonIsGenericTitle(ogTitle, &wave3SecTitleOpts) {
		ogTitle = ""
	}
	desc := waveCommonExtractMetaDesc(headProbe)
	mainDoc := ExtractHTMLDocumentFull(slimHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	mainTitle := SanitizeSchemaPlainField(mainDoc.Title, 240)
	if waveCommonIsGenericTitle(mainTitle, &wave3SecTitleOpts) {
		mainTitle = ""
	}
	rawTitle := SanitizeSchemaPlainField(extractTitleLinearQuick(headProbe), 240)
	if waveCommonIsGenericTitle(rawTitle, &wave3SecTitleOpts) {
		rawTitle = ""
	}
	title := wave3SecFirstNonEmpty(h1, ogTitle, mainTitle, rawTitle, "Known Exploited Vulnerabilities Catalog")

	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && desc == "" {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		if strings.Contains(l, "known_exploited_vulnerabilities") || strings.Contains(l, "cisa.gov") {
			wave3SecAddLink(&links, seen, l, baseURL)
		}
	}
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
	}
}

func wave3SecExtractMitreAttackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	var bullets []string
	if doc != nil {
		for _, cardNode := range doc.Select(".card-data", 12) {
			if c := SanitizeSchemaPlainField(waveCommonCleanText(cardNode.Text()), 180); c != "" {
				bullets = append(bullets, "- "+c)
			}
		}
	}
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && len(bullets) == 0 {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if len(bullets) > 0 {
		md.WriteString(strings.Join(bullets, "\n") + "\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
	}
}

// ── #318 MITRE CWE & CAPEC (JSON + XHTML) ────────────────────────────────────────────────────────

func wave3SecExtractMitreCWECAPECHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	desc := ""
	var sectionBlocks []string
	if doc != nil {
		for _, sid := range []string{"Description", "Extended_Description", "Execution_Flow", "Common_Consequences", "Potential_Mitigations", "Mitigations", "Related_Weaknesses", "Observed_Examples"} {
			node := doc.First("#" + sid)
			if node == nil {
				continue
			}
			frag := node.HTML()
			secMD := wave3SecFragToMD(frag, baseURL)
			if secMD != "" {
				heading := strings.ReplaceAll(sid, "_", " ")
				sectionBlocks = append(sectionBlocks, "## "+heading+"\n\n"+secMD)
				if sid == "Description" && desc == "" {
					desc = SanitizeSchemaPlainField(waveCommonCleanText(node.Text()), 320)
				}
			}
		}
	}
	if len(sectionBlocks) == 0 {
		mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		if strings.TrimSpace(mainDoc.Markdown) == "" {
			return nil
		}
		sectionBlocks = append(sectionBlocks, strings.TrimSpace(mainDoc.Markdown))
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString(strings.Join(sectionBlocks, "\n\n"))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
	}
}

// ── #319 CVE.org (CVE JSON 5.x + Vue CSR Shell Guard) ────────────────────────────────────────────

func wave3SecExtractCVEOrgHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Strictly reject Vue CSR SPA shell (<div id="app"></div> + <h1 hidden>)
	if strings.Contains(probeLower, "<div id=\"app\"></div>") || strings.Contains(probeLower, "<div id='app'></div>") {
		return nil
	}
	if strings.Contains(probeLower, "<h1 hidden") && !strings.Contains(probeLower, "description") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if len(bodyMD) < 40 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaDesc(rawHTML),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + bodyMD,
	}
}

// ── #320 CISA Advisories & ICS (RSS + Drupal 11 HTML) ────────────────────────────────────────────

func wave3SecExtractCISAAdvisoriesHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" {
		return nil
	}
	cves := wave3SecExtractCVEs(rawHTML, 15)
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if len(cves) > 0 {
		md.WriteString("- **CVEs Referenced**: `" + strings.Join(cves, "`, `") + "`\n\n")
	}
	md.WriteString(bodyMD)

	var records []map[string]any
	if len(cves) > 0 {
		records = []map[string]any{{"title": title, "url": baseURL, "cves": cves}}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     records,
	}
}

// ── #322 RFC 9116 security.txt (Text) ────────────────────────────────────────────────────────────

// ── #323 Exploit-DB (Bounded CSV / RSS / HTML) ───────────────────────────────────────────────────

func wave3SecExtractExploitDBHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	rawTitle := extractTitleLinearQuick(rawHTML)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawTitle)), "exploit database - exploits") &&
		!strings.Contains(probeLower, "edb-id") && !strings.Contains(probeLower, "<code") && !strings.Contains(probeLower, "<pre") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	edbID := ""
	if m := wave3SecRxEDBID.FindStringSubmatch(baseURL + " " + rawHTML); len(m) >= 2 {
		edbID = m[1]
	}
	cves := wave3SecExtractCVEs(rawHTML, 10)
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	snippet := ""
	if pm := wave3SecRxPreCode.FindStringSubmatch(rawHTML); len(pm) >= 2 {
		rawCode := wave3SecFirstNonEmpty(pm[1], pm[2])
		cleanCode := strings.TrimSpace(stdhtml.UnescapeString(waveCommonStripHTMLTags(rawCode, false)))
		if len(cleanCode) > wave3SecMaxSnippetByte {
			cleanCode = truncateUTF8SafeFullDocGo(cleanCode, wave3SecMaxSnippetByte) + "\n..."
		}
		snippet = cleanCode
	}
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && snippet == "" {
		return nil
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if edbID != "" {
		md.WriteString("- **EDB-ID**: `" + edbID + "`\n")
	}
	if len(cves) > 0 {
		md.WriteString("- **CVEs**: `" + strings.Join(cves, "`, `") + "`\n")
	}
	md.WriteString("\n")
	if bodyMD != "" {
		md.WriteString(bodyMD + "\n\n")
	}
	if snippet != "" && !strings.Contains(bodyMD, snippet[:wave3SecMinInt(len(snippet), 64)]) {
		md.WriteString("## Exploit Snippet\n\n```\n" + snippet + "\n```\n")
	}
	rec := map[string]any{"title": title, "url": baseURL}
	if edbID != "" {
		rec["edbId"] = edbID
	}
	if len(cves) > 0 {
		rec["cves"] = cves
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaDesc(rawHTML),
		Markdown:    md.String(),
		Records:     []map[string]any{rec},
	}
}

func wave3SecMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── #324 Certificate Transparency (Cert Spotter + crt.sh JSON/HTML) ──────────────────────────────

func wave3SecExtractCertTransparencyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if strings.Contains(lower, "none found") || strings.Contains(lower, "no certificates found") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	tblMD, rows := waveCommonExtractTableBlock(doc, "table", wave3SecMaxRecords, true)
	if tblMD == "" || len(rows) == 0 {
		return nil
	}
	title := wave3SecFirstNonEmpty(waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false), "crt.sh Certificate Search")
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + tblMD,
		Total:       wave3SecIntPtr(len(rows)),
		Returned:    wave3SecIntPtr(len(rows)),
	}
}

// ── #326 BGP & ASN (RIPEstat JSON + bgp.he.net <= 1 MiB HTML) ────────────────────────────────────

func wave3SecIsASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func wave3SecContainsWordPhraseASCII(s, lowerNeedle string) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 || len(s) < nLen {
		return false
	}
	pos := 0
	for pos <= len(s)-nLen {
		rel := indexFoldASCIIExtract(s[pos:], lowerNeedle)
		if rel < 0 {
			return false
		}
		idx := pos + rel
		end := idx + nLen
		leftOK := idx == 0 || !wave3SecIsASCIIAlphaNum(s[idx-1])
		rightOK := end == len(s) || !wave3SecIsASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		pos = idx + 1
	}
	return false
}

func wave3SecExtractBGPHEHTML(rawHTML, _ /* probeLower */, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave3SecContainsWordPhraseASCII(rawHTML, "invalid as") ||
		wave3SecContainsWordPhraseASCII(rawHTML, "not a valid asn") ||
		indexFoldASCIIExtract(rawHTML, "could not find") >= 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecBGPHEMaxBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3SecTitleOpts, false, false)
	if title == "" {
		return nil
	}
	asn := ""
	if m := wave3SecRxASN.FindString(title + " " + baseURL); m != "" {
		asn = strings.ToUpper(m)
	}
	asInfoMD := ""
	if doc != nil {
		if asInfoNode := doc.First("#asinfo"); asInfoNode != nil {
			asInfoMD = wave3SecFragToMD(asInfoNode.HTML(), baseURL)
		}
	}
	tblMD, rows := waveCommonExtractTableBlock(doc, "table", wave3SecMaxRecords, true)
	if asInfoMD == "" && tblMD == "" {
		mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		if strings.TrimSpace(mainDoc.Markdown) == "" {
			return nil
		}
		asInfoMD = strings.TrimSpace(mainDoc.Markdown)
	}

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if asn != "" {
		md.WriteString("- **ASN**: `" + asn + "`\n\n")
	}
	if asInfoMD != "" {
		md.WriteString("## AS Information\n\n" + asInfoMD + "\n\n")
	}
	if tblMD != "" {
		md.WriteString("## Prefixes & Peers\n\n" + tblMD)
	}
	rec := map[string]any{"title": title, "url": baseURL}
	if asn != "" {
		rec["asn"] = asn
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaDesc(rawHTML),
		Markdown:    md.String(),
		Records:     []map[string]any{rec},
		Total:       wave3SecIntPtr(wave3SecMaxInt(1, len(rows))),
		Returned:    wave3SecIntPtr(wave3SecMaxInt(1, len(rows))),
	}
}

func wave3SecMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
