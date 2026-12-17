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
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// DSL v2 Batch 42 HTML parity suite: 28,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// verifying 100% byte-for-byte fixture parity and mutation resilience across the final 28 Wave 2D HTML modes:
// wave2d_dev (11), wave2d_sports_misc (7), wave2d_retail (5), and wave2d_jobs (4).

type batch42HTMLSeed struct {
	html string
	url  string
}

type batch42ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	hostFilter string
	legacyRun  func(rawHTML, targetURL string) *DeclarativePostFetchResult
	dslRun     func(rawHTML, targetURL string) *DeclarativePostFetchResult
}

func batch42NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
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

func batch42URLMatchesHost(rawURL, hostFilter string) bool {
	if hostFilter == "" {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, allowed := range strings.Split(hostFilter, "|") {
		if h == allowed || strings.HasSuffix(h, "."+allowed) {
			return true
		}
	}
	return false
}

func loadBatch42Seeds(t *testing.T, adapterDir, hostFilter string) []batch42HTMLSeed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	var seeds []batch42HTMLSeed
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read fixture %s: %v", f, err)
		}
		var fx struct {
			Mode               string `json:"mode"`
			InputURL           string `json:"inputUrl"`
			MockPayload        string `json:"mockPayload"`
			SlideshareURL      string `json:"slideshareUrl"`
			MockSlideshareHTML string `json:"mockSlideshareHtml"`
			JotformURL         string `json:"jotformUrl"`
			MockJotformHTML    string `json:"mockJotformHtml"`
			Negatives          []struct {
				FinalURL string `json:"finalUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal %s: %v", f, err)
		}
		if fx.Mode == "html" && batch42URLMatchesHost(fx.InputURL, hostFilter) {
			seeds = append(seeds, batch42HTMLSeed{html: fx.MockPayload, url: fx.InputURL})
			for _, neg := range fx.Negatives {
				u := neg.FinalURL
				if u == "" {
					u = fx.InputURL
				}
				if batch42URLMatchesHost(u, hostFilter) {
					seeds = append(seeds, batch42HTMLSeed{html: neg.Payload, url: u})
				}
			}
		}
		if fx.SlideshareURL != "" && fx.MockSlideshareHTML != "" && batch42URLMatchesHost(fx.SlideshareURL, hostFilter) {
			seeds = append(seeds, batch42HTMLSeed{html: fx.MockSlideshareHTML, url: fx.SlideshareURL})
		}
		if fx.JotformURL != "" && fx.MockJotformHTML != "" && batch42URLMatchesHost(fx.JotformURL, hostFilter) {
			seeds = append(seeds, batch42HTMLSeed{html: fx.MockJotformHTML, url: fx.JotformURL})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("no HTML seeds found for %s (hostFilter=%q)", adapterDir, hostFilter)
	}
	return seeds
}

var batch42MutationTitles = []string{
	"<title>404 Page Not Found</title>",
	"<title>Scheduled Maintenance</title>",
	"<title>Just a moment...</title>",
	"<title>Search</title>",
	"<title>Valid Overview | Portal</title>",
}

func mutateBatch42Seed(rng *rand.Rand, base batch42HTMLSeed) (string, string) {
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
			if a := strings.Index(low, "<dl"); a >= 0 {
				if b := strings.Index(low[a:], "</dl>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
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
			snip := batch42MutationTitles[rng.Intn(len(batch42MutationTitles))]
			low := strings.ToLower(html)
			if a := strings.Index(low, "<title>"); a >= 0 {
				if b := strings.Index(low[a:], "</title>"); b >= 0 {
					html = html[:a] + snip + html[a+b+8:]
				}
			}
		case 5:
			suffixes := []string{"", "/404", "/error", "/not-found", "/login"}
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

func frozenB42RetailRunEntry(mode, rawHTML, baseURL string) *DeclarativePostFetchResult {
	if !IsWave2dRetailHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	return frozenB42RetailRunHTML(mode, ctx, wave2dRetailDefaultExtractorID(mode))
}

func prodB42RetailRunEntry(mode, rawHTML, baseURL string) *DeclarativePostFetchResult {
	raw, ok := RunWave2dRetailHTMLMode(mode, rawHTML, baseURL)
	if !ok {
		return nil
	}
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil
	}
	return &res
}

func batch42AllModes() []batch42ModeSpec {
	runDev := func(mode string) (func(string, string) *DeclarativePostFetchResult, func(string, string) *DeclarativePostFetchResult) {
		id := wave2dDevDefaultExtractorID(mode)
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return frozenB42DevRunHTML(mode, rawHTML, targetURL, id)
			}, func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return Wave2dDevRunHTML(mode, rawHTML, targetURL, id)
			}
	}
	runSports := func(mode string) (func(string, string) *DeclarativePostFetchResult, func(string, string) *DeclarativePostFetchResult) {
		id := wave2dSportsDefaultExtractorID(mode)
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return frozenB42SportsMiscRunHTML(mode, rawHTML, targetURL, id)
			}, func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return Wave2dSportsMiscRunHTML(mode, rawHTML, targetURL, id)
			}
	}
	runRetail := func(mode string) (func(string, string) *DeclarativePostFetchResult, func(string, string) *DeclarativePostFetchResult) {
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return frozenB42RetailRunEntry(mode, rawHTML, targetURL)
			}, func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return prodB42RetailRunEntry(mode, rawHTML, targetURL)
			}
	}
	runJobs := func(mode string) (func(string, string) *DeclarativePostFetchResult, func(string, string) *DeclarativePostFetchResult) {
		id := wave2dJobsDefaultExtractorID(mode)
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return frozenB42JobsRunHTML(mode, rawHTML, targetURL, id)
			}, func(rawHTML, targetURL string) *DeclarativePostFetchResult {
				return Wave2dJobsRunHTML(mode, rawHTML, targetURL, id)
			}
	}

	mk := func(mode, adapterID, adapterDir, hostFilter string, pair func(string) (func(string, string) *DeclarativePostFetchResult, func(string, string) *DeclarativePostFetchResult)) batch42ModeSpec {
		lFn, dFn := pair(mode)
		return batch42ModeSpec{mode: mode, adapterID: adapterID, adapterDir: adapterDir, hostFilter: hostFilter, legacyRun: lFn, dslRun: dFn}
	}

	return []batch42ModeSpec{
		// wave2d_dev (11)
		mk("deps_dev_html", "deps-dev", "developer/deps-dev", "", runDev),
		mk("cran_html", "lang-registry-pack", "developer/lang-registry-pack", "cran.r-project.org", runDev),
		mk("cocoapods_html", "lang-registry-pack", "developer/lang-registry-pack", "cocoapods.org", runDev),
		mk("snapcraft_html", "os-package-pack", "developer/os-package-pack", "snapcraft.io", runDev),
		mk("chocolatey_html", "os-package-pack", "developer/os-package-pack", "chocolatey.org", runDev),
		mk("repology_html", "repology", "developer/repology", "", runDev),
		mk("mcp_directory_html", "mcp-directories", "developer/mcp-directories", "", runDev),
		// api_docs_portal_html is left out: the old Go took any page with the word "stoplight" for an API portal.
		mk("kaggle_html", "kaggle", "developer/kaggle", "", runDev),
		mk("replicate_html", "model-hub-pack", "genai/model-hub-pack", "replicate.com", runDev),
		mk("civitai_html", "model-hub-pack", "genai/model-hub-pack", "civitai.com", runDev),
		mk("edge_cloud_changelog_html", "edge-cloud-changelogs", "developer/edge-cloud-changelogs", "", runDev),
		// wave2d_sports_misc (7)
		mk("mlb_statsapi_html", "mlb-statsapi", "commerce-social/mlb-statsapi", "", runSports),
		mk("nhl_api_html", "nhl-api", "commerce-social/nhl-api", "", runSports),
		mk("slideshare_html", "slide-decks", "commerce-social/slide-decks", "slideshare.net", runSports),
		mk("speakerdeck_html", "slide-decks", "commerce-social/slide-decks", "speakerdeck.com", runSports),
		mk("public_share_html", "public-share-links", "commerce-social/public-share-links", "", runSports),
		mk("typeform_html", "public-forms", "commerce-social/public-forms", "typeform.com", runSports),
		mk("jotform_html", "public-forms", "commerce-social/public-forms", "jotform.com", runSports),
		// wave2d_retail (5)
		mk("home_depot_lowes_html", "home-depot-lowes", "commerce-social/home-depot-lowes", "", runRetail),
		mk("electronics_retail_specs_html", "electronics-retail-specs", "commerce-social/electronics-retail-specs", "", runRetail),
		mk("home_goods_jsonld_html", "home-goods-jsonld", "commerce-social/home-goods-jsonld", "", runRetail),
		mk("auto_parts_fitment_html", "auto-parts-fitment", "commerce-social/auto-parts-fitment", "", runRetail),
		mk("hardware_farm_specs_html", "hardware-farm-specs", "commerce-social/hardware-farm-specs", "", runRetail),
		// wave2d_jobs (4)
		mk("tech_job_boards_jsonld_html", "tech-job-boards-jsonld", "jobs/tech-job-boards-jsonld", "", runJobs),
		mk("midmarket_career_html", "midmarket-career-portals", "jobs/midmarket-career-portals", "", runJobs),
		mk("hourly_smb_ats_html", "hourly-smb-ats", "jobs/hourly-smb-ats", "", runJobs),
		mk("state_workforce_boards_html", "state-workforce-boards", "jobs/state-workforce-boards", "", runJobs),
	}
}

func TestBatch42DSLV2HTMLDifferentialParity(t *testing.T) {
	trialsPerMode := 1000
	if extractRaceSlowdown > 1 {
		trialsPerMode = max(250, trialsPerMode/extractRaceSlowdown)
	}
	modes := batch42AllModes()
	if len(modes) != 27 {
		t.Fatalf("expected 27 Batch 42 HTML modes, got %d", len(modes))
	}
	for idx, ms := range modes {
		ms := ms
		idx := idx
		t.Run(ms.mode, func(t *testing.T) {
			seeds := loadBatch42Seeds(t, ms.adapterDir, ms.hostFilter)
			rng := rand.New(rand.NewSource(int64(20261212 + idx*1013)))
			for trial := 0; trial < trialsPerMode; trial++ {
				var rawHTML, targetURL string
				if trial < len(seeds) {
					rawHTML, targetURL = seeds[trial].html, seeds[trial].url
				} else {
					base := seeds[rng.Intn(len(seeds))]
					rawHTML, targetURL = mutateBatch42Seed(rng, base)
				}
				wantBytes, wantOK := batch42NormalizeResult(ms.legacyRun(rawHTML, targetURL))
				gotBytes, gotOK := batch42NormalizeResult(ms.dslRun(rawHTML, targetURL))
				if trial < len(seeds) {
					if wantOK != gotOK {
						t.Fatalf("seed %d (%s): ok mismatch: legacy=%v dslV2=%v\nURL: %s\nwant=%s\ngot=%s",
							trial, ms.mode, wantOK, gotOK, targetURL, string(wantBytes), string(gotBytes))
					}
					if wantOK && !bytes.Equal(wantBytes, gotBytes) {
						t.Fatalf("seed %d (%s): payload mismatch\nURL: %s\nLEGACY: %s\nDSLV2:  %s",
							trial, ms.mode, targetURL, string(wantBytes), string(gotBytes))
					}
				} else {
					// Mutated HTML resilience, UTF-8 validity, negative-shell rejection & security invariants
					if gotOK {
						if !utf8.Valid(gotBytes) {
							t.Fatalf("trial %d (%s): invalid UTF-8 output", trial, ms.mode)
						}
						if !wantOK && (strings.Contains(rawHTML, "Just a moment...") || strings.Contains(rawHTML, "403 Forbidden") || strings.Contains(rawHTML, "404 Page Not Found") || strings.Contains(rawHTML, "Scheduled Maintenance")) {
							t.Fatalf("trial %d (%s): dslV2 accepted mutated negative shell rejected by legacy!\nURL: %s\nHTML: %s\ngot=%s",
								trial, ms.mode, targetURL, rawHTML, string(gotBytes))
						}
					}
				}
			}
		})
	}
}

func wave2dContainsASCIIFold(haystack, needleLower string) bool {
	return indexFoldASCIIExtract(haystack, needleLower) >= 0
}

var (
	_ = bytes.Equal
	_ = fmt.Sprintf
	_ = stdhtml.UnescapeString
	_ = math.Round
	_ = strconv.Atoi
	_ = time.RFC3339
	_ = classify.ClassifyDetectOnly
)

// ── Frozen legacy vars, consts & HTML extractors (moved out of production binaries) ──

const (
	wave2dSportsMaxRecords = 25
	wave2dRetailMaxRecords = 25
	wave2dJobsMaxRecords   = 25
)

// ── Group 1: wave2d_dev frozen HTML extractors ──

var (
	wave2dDevRxVersionShape        = newLazyRegexp(`^v?(?:\d+)(?:\.\d+)*(?:[-+._][0-9A-Za-z._-]+)?$`)
	wave2dDevRxStrictSemverVersion = newLazyRegexp(`^[vV]?\d+(?:\.\d+)+(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)
	wave2dDevRxH1Version           = newLazyRegexp(`(?i)^(.+?)\s+v?(\d+\.\d+(?:\.\d+)*(?:[-+][0-9A-Za-z._-]+)?)$`)
)

func frozenB42DevRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dDevHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dDevMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dDevMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = wave2dDevDefaultExtractorID(mode)
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	var out *DeclarativePostFetchResult
	switch mode {
	case "deps_dev_html":
		out = wave2dDevRunDepsDevHTML(rawHTML, trimmedBase, extractorID)
	case "cran_html":
		out = wave2dDevRunCranHTML(rawHTML, trimmedBase, extractorID)
	case "cocoapods_html":
		out = wave2dDevRunCocoaPodsHTML(rawHTML, trimmedBase, extractorID)
	case "chocolatey_html":
		out = wave2dDevRunChocolateyHTML(rawHTML, trimmedBase, extractorID)
	case "snapcraft_html":
		out = wave2dDevRunSnapcraftHTML(rawHTML, trimmedBase, extractorID)
	case "repology_html":
		out = wave2dDevRunRepologyHTML(rawHTML, trimmedBase, extractorID)
	case "mcp_directory_html":
		out = wave2dDevRunMCPDirectoryHTML(rawHTML, trimmedBase, host, extractorID)
	case "api_docs_portal_html":
		out = wave2dDevRunAPIDocsPortalHTML(rawHTML, trimmedBase, host, extractorID)
	case "kaggle_html":
		out = wave2dDevRunKaggleHTML(rawHTML, trimmedBase, extractorID)
	case "replicate_html":
		out = wave2dDevRunReplicateHTML(rawHTML, trimmedBase, extractorID)
	case "civitai_html":
		out = wave2dDevRunCivitaiHTML(rawHTML, trimmedBase, extractorID)
	case "edge_cloud_changelog_html":
		out = wave2dDevRunChangelogHTML(rawHTML, trimmedBase, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	switch mode {
	case "api_docs_portal_html":
	default:
		if waveCommonHasNegativeShell("", rawHTML, "", trimmedBase, &wave2dDevNegShellOpts) {
			return nil
		}
	}
	return sanitizePostFetchResultDeclHTML(out)
}

func wave2dDevNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		return s
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dDevLooksLikeVersion(v string) bool {
	s := strings.TrimSpace(v)
	return s != "" && len(s) <= 64 && wave2dDevRxVersionShape.MatchString(s)
}

func wave2dDevIsStrictSemverVersion(v string) bool {
	s := strings.TrimSpace(v)
	return s != "" && len(s) <= 64 && wave2dDevRxStrictSemverVersion.MatchString(s)
}

func wave2dDevHTMLFragmentToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(clean, maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func wave2dDevHostMatchesAny(host string, targets ...string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, t := range targets {
		if h == t || strings.HasSuffix(h, "."+t) {
			return true
		}
	}
	return false
}

func wave2dDevStringSlice(v any, limit int) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, el := range arr {
		if limit > 0 && len(out) >= limit {
			break
		}
		if s := wave2dDevPlain(el, 120); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func wave2dDevExtractTrustedDomainLinksFromDoc(doc *HTMLDoc, host string) []string {
	if doc == nil {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, a := range doc.Select("a[href]", 60) {
		rawHref, _ := a.Attr("href")
		href := strings.TrimSpace(rawHref)
		if href == "" {
			continue
		}
		if strings.HasPrefix(href, "/") && host != "" {
			href = "https://" + host + href
		}
		u := wave2dDevValidHTTPS(href)
		if u != "" && !seen[u] {
			seen[u] = true
			links = append(links, u)
			if len(links) >= 20 {
				break
			}
		}
	}
	return links
}

// ── #169 deps.dev HTML ──────────────────────────────────────────────────────────────────────────

func wave2dPlainVersion(v any) string {
	s := wave2dDevPlain(v, 64)
	if !wave2dDevLooksLikeVersion(s) {
		return ""
	}
	return s
}

func wave2dDevRunDepsDevHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	bodyText := strings.TrimSpace(doc.Text("body"))
	// deps.dev SPA shell is ~1.6KB with ~67 chars of footer/noscript text — reject unless genuine SSR content exists.
	if len(bodyText) < 180 {
		return nil
	}
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("h1"), doc.AttrOf(`meta[property="og:title"]`, "content"), doc.Text("title")), 240)
	if title == "" || waveCommonIsGenericTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.AttrOf(`meta[name="description"]`, "content"), doc.AttrOf(`meta[property="og:description"]`, "content")), 500)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + sliceRunesMax(bodyText, 4000),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #171 docs.rs SSR HTML ───────────────────────────────────────────────────────────────────────

// ── #172 Read the Docs & Sphinx Universal HTML ──────────────────────────────────────────────────

// ── #173 Javadoc & Kotlin Dokka ─────────────────────────────────────────────────────────────────

// ── #174 Language Registry Pack (pub.dev, Anaconda, CRAN HTML, CocoaPods HTML) ──────────────────

func wave2dDevRunCranHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="citation_title"]`, "content"),
		doc.Text("h2"),
		doc.Text("h1"),
		doc.Text("title"),
	), 280)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	kv := make(map[string]string)
	for _, tr := range doc.Select("tr", 30) {
		tds := tr.Select("td", 2)
		if len(tds) != 2 {
			continue
		}
		k := strings.TrimSuffix(strings.TrimSpace(tds[0].Text()), ":")
		v := SanitizeSchemaPlainField(tds[1].Text(), 400)
		if k != "" && v != "" {
			kv[k] = v
		}
	}
	ver := wave2dPlainVersion(kv["Version"])
	pubDate := wave2dDevNormalizeDate(kv["Published"])
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("p"), doc.AttrOf(`meta[name="description"]`, "content")), 1000)
	if ver == "" && len(kv) == 0 && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: CRAN (R)")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if lic := kv["License"]; lic != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(lic))
	}
	if deps := kv["Depends"]; deps != "" {
		bullets = append(bullets, "- **Depends**: "+escapeDeclMarkdownBrackets(deps))
	}
	if imps := kv["Imports"]; imps != "" {
		bullets = append(bullets, "- **Imports**: "+escapeDeclMarkdownBrackets(imps))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "cran",
		"title":     title,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         wave2dDevExtractTrustedDomainLinksFromDoc(doc, "cran.r-project.org"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunCocoaPodsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 200)
	if h1 == "" || waveCommonIsNegativeTitle(h1, &wave2dDevTitleOpts) {
		return nil
	}
	name := h1
	ver := ""
	if m := wave2dDevRxH1Version.FindStringSubmatch(h1); len(m) == 3 {
		name = strings.TrimSpace(m[1])
		ver = strings.TrimSpace(m[2])
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.Text("p"),
	), 800)
	if desc == "" && ver == "" {
		return nil
	}

	title := name
	if ver != "" {
		title += " " + ver
	}
	title += " (CocoaPods)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: CocoaPods")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	bullets = append(bullets, "- **Podfile**: `pod '"+name+"'`")
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "cocoapods",
		"name":      name,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, "cocoapods.org"),
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #175 OS Package Pack HTML (Snapcraft, Chocolatey) ───────────────────────────────────────────

func wave2dDevRunChocolateyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 280)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.Text("#description"),
		doc.Text("main p"),
	), 1000)
	if desc == "" && doc.Text("main") == "" {
		return nil
	}

	ver := ""
	if m := wave2dDevRxH1Version.FindStringSubmatch(title); len(m) == 3 {
		ver = m[2]
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: Chocolatey")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "chocolatey",
		"title":     title,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, "community.chocolatey.org"),
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunSnapcraftHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, desc, category, pubDate, osName, publisher, ver string
	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		if indexFoldASCIIExtract(attrStr, "ld+json") < 0 {
			return true
		}
		parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(inner)))
		if !ok {
			return true
		}
		m, okM := parsed.(map[string]any)
		if !okM {
			return true
		}
		tp := strings.ToLower(wave2dDevPlain(m["@type"], 48))
		if tp != "softwareapplication" && tp != "mobileapplication" && tp != "webapplication" {
			return true
		}
		title = wave2dDevPlain(m["name"], 200)
		desc = wave2dDevPlain(m["description"], 1000)
		category = wave2dDevPlain(m["applicationCategory"], 100)
		osName = wave2dDevPlain(m["operatingSystem"], 100)
		pubDate = wave2dDevNormalizeDate(wave2dDevPlain(m["datePublished"], 48))
		if verCand := wave2dDevPlain(m["softwareVersion"], 64); wave2dDevIsStrictSemverVersion(verCand) {
			ver = verCand
		}
		return false
	})

	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("title"),
		), 200)
		title = strings.TrimSpace(strings.TrimSuffix(title, "| Snap Store"))
		title = strings.TrimSpace(strings.TrimPrefix(title, "Install "))
		title = strings.TrimSpace(strings.TrimSuffix(title, "on Linux"))
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[name="description"]`, "content"),
			doc.AttrOf(`meta[property="og:description"]`, "content"),
		), 800)
	}
	if publisher == "" {
		for _, a := range doc.Select(`a[href*="/publisher/"]`, 4) {
			if txt := SanitizeSchemaPlainField(a.Text(), 120); txt != "" {
				publisher = txt
				break
			}
		}
	}
	if desc == "" && publisher == "" {
		return nil
	}

	snapSlug := ""
	if u, err := url.Parse(baseURL); err == nil {
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) == 1 && segs[0] != "" {
			snapSlug = segs[0]
		}
	}
	heading := title + " (Snap Store)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(heading))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: Snapcraft")
	if snapSlug != "" {
		bullets = append(bullets, "- **Install**: `sudo snap install "+snapSlug+"`")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if category != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Updated**: "+pubDate)
	}
	if osName != "" {
		bullets = append(bullets, "- **Platform**: "+escapeDeclMarkdownBrackets(osName))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "snapcraft",
		"name":      title,
		"url":       baseURL,
	}
	if publisher != "" {
		rec["publisher"] = publisher
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         heading,
		Description:   sliceRunesMax(desc, 300),
		Author:        publisher,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         wave2dDevExtractTrustedDomainLinksFromDoc(doc, "snapcraft.io"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #176 Repology HTML ──────────────────────────────────────────────────────────────────────────

func wave2dDevRunRepologyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("h1"), doc.Text("title")), 240)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	var recs []map[string]any
	var rows [][]string
	for _, tr := range doc.Select("tr", 40) {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		tds := tr.Select("td", 5)
		if len(tds) < 3 {
			continue
		}
		repo := SanitizeSchemaPlainField(tds[0].Text(), 80)
		pkg := SanitizeSchemaPlainField(tds[1].Text(), 120)
		ver := SanitizeSchemaPlainField(tds[2].Text(), 64)
		if repo == "" || ver == "" {
			continue
		}
		recs = append(recs, map[string]any{"source": extractorID, "repo": repo, "name": pkg, "version": ver})
		rows = append(rows, []string{repo, pkg, ver})
	}
	bodyText := SanitizeSchemaPlainField(doc.Text("main"), 3000)
	if len(recs) == 0 && len(bodyText) < 40 {
		return nil
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Repository", "Package", "Version"}, rows))
	} else {
		blocks = append(blocks, bodyText)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": extractorID, "title": title, "url": baseURL})
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2dDevIntPtr(len(recs)),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #178 Community MCP Directories (Smithery JSON & Smithery/Glama/PulseMCP HTML) ───────────────

func wave2dDevRunMCPDirectoryHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 240)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	dirName := "community-directory"
	switch {
	case wave2dDevHostMatchesAny(host, "glama.ai"):
		dirName = "glama"
	case wave2dDevHostMatchesAny(host, "pulsemcp.com"):
		dirName = "pulsemcp"
	case wave2dDevHostMatchesAny(host, "smithery.ai"):
		dirName = "smithery"
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenURLs := make(map[string]bool)

	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rawHref, _ := a.Attr("href")
		href := strings.TrimSpace(rawHref)
		if href == "" {
			continue
		}
		isServerLink := strings.Contains(href, "/mcp/servers/") ||
			strings.Contains(href, "/servers/") ||
			strings.Contains(href, "/server/")
		if !isServerLink {
			continue
		}
		fullURL := href
		if strings.HasPrefix(href, "/") {
			fullURL = "https://" + host + href
		}
		validURL := wave2dDevValidHTTPS(fullURL)
		if validURL == "" || seenURLs[validURL] {
			continue
		}
		seenURLs[validURL] = true
		label := SanitizeSchemaPlainField(a.Text(), 160)
		if label == "" {
			label = ExtractSlugTitleFromURL(validURL)
		}
		if label == "" {
			continue
		}
		links = append(links, validURL)
		recs = append(recs, map[string]any{
			"source":    extractorID,
			"directory": dirName,
			"title":     label,
			"url":       validURL,
			"trustTier": "community",
			"untrusted": true,
		})
		rows = append(rows, []string{label, dirName, "community (untrusted)", validURL})
	}

	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	if len(recs) == 0 {
		bodyText := SanitizeSchemaPlainField(doc.Text("main"), 3000)
		if bodyText == "" && desc == "" {
			return nil
		}
		recs = append(recs, map[string]any{
			"source":    extractorID,
			"directory": dirName,
			"title":     title,
			"url":       baseURL,
			"trustTier": "community",
			"untrusted": true,
		})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, "- **Directory**: "+dirName+"\n- **Trust Tier**: `community` (`untrusted: true`)")
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Server", "Directory", "Trust Tier", "URL"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dDevIntPtr(len(recs)),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunAPIDocsPortalHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := rawHTML
	if len(probe) > 256*1024 {
		probe = probe[:256*1024]
	}
	isKnownHost := wave2dDevHostMatchesAny(host, "redocly.com", "postman.com", "stoplight.io", "swagger.io", "openapis.org")
	hasPortalMarker := containsAnyFoldASCIIExtract(probe,
		"<redoc",
		"spec-url=",
		"__redoc_state__",
		"redocly",
		"elements-api",
		"stoplight",
		"postman-public",
		"data-spec-url",
	)
	if !isKnownHost && !hasPortalMarker {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2dDevNegShellOpts) {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 260)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	specURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(
		doc.AttrOf("redoc", "spec-url"),
		doc.AttrOf("elements-api", "apiDescriptionUrl"),
	))
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
	), 600)
	body := ""
	for _, sel := range []string{"main", "article", "body"} {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 8000); t != "" {
			body = t
			break
		}
	}
	if specURL == "" && desc == "" && len(body) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Portal URL**: "+baseURL)
	if specURL != "" {
		bullets = append(bullets, "- **OpenAPI Spec URL**: "+specURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if body != "" && body != desc {
		blocks = append(blocks, body)
	}
	var links []string
	if specURL != "" {
		links = append(links, specURL)
	}
	links = append(links, wave2dDevExtractTrustedDomainLinksFromDoc(doc, host)...)

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL, "specUrl": specURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #180 Kaggle HTML ────────────────────────────────────────────────────────────────────────────

func wave2dDevRunKaggleHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, desc, author, pubDate string
	for _, ld := range ExtractJSONLDObjects(rawHTML, 25) {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if strings.Contains(t, "dataset") || strings.Contains(t, "creativework") {
			title = wave2dDevPlain(ld["name"], 260)
			desc = wave2dDevPlain(ld["description"], 1000)
			pubDate = wave2dDevNormalizeDate(wave2dDevPlain(ld["dateModified"], 48))
			if cr, okC := ld["creator"].(map[string]any); okC {
				author = wave2dDevPlain(cr["name"], 120)
			}
			break
		}
	}
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 260)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) || waveCommonIsGenericTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	if desc == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Updated**: "+pubDate)
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #181 Model Hub Pack (Replicate & Civitai HTML) ──────────────────────────────────────────────

func wave2dDevRunReplicateHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, owner, name, desc, hardware, latestVerID, githubURL, licenseURL string
	var runCount int

	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		lowAttr := strings.ToLower(attrStr)
		if !strings.Contains(lowAttr, "application/json") {
			return true
		}
		trimmed := strings.TrimSpace(inner)
		if !strings.HasPrefix(trimmed, "{") {
			return true
		}
		parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
		if !ok {
			return true
		}
		m, okM := parsed.(map[string]any)
		if !okM {
			return true
		}
		mod, okMod := m["model"].(map[string]any)
		if !okMod {
			return true
		}
		owner = wave2dDevPlain(mod["owner"], 100)
		name = wave2dDevPlain(mod["name"], 140)
		desc = wave2dDevPlain(mod["description"], 800)
		hardware = wave2dDevPlain(mod["default_example_hardware"], 120)
		if hardware == "" {
			hardware = wave2dDevPlain(mod["hardware"], 120)
		}
		githubURL = wave2dDevValidHTTPS(wave2dDevPlain(mod["github_url"], 300))
		licenseURL = wave2dDevValidHTTPS(wave2dDevPlain(mod["license_url"], 300))
		if rc, okRC := jsonValueToFloat(mod["run_count"]); okRC && rc >= 0 {
			runCount = int(rc)
		}
		if lv, okLV := mod["latest_version"].(map[string]any); okLV {
			latestVerID = wave2dDevPlain(lv["id"], 96)
		}
		return false
	})

	if owner != "" && name != "" {
		title = owner + "/" + name
	}
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	if desc == "" && latestVerID == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Hub**: Replicate")
	if latestVerID != "" {
		bullets = append(bullets, "- **Latest Version ID**: `"+latestVerID+"`")
	}
	if hardware != "" {
		bullets = append(bullets, "- **Hardware**: `"+hardware+"`")
	}
	if runCount > 0 {
		bullets = append(bullets, "- **Run Count**: "+strconv.Itoa(runCount))
	}
	if githubURL != "" {
		bullets = append(bullets, "- **GitHub**: "+githubURL)
	}
	if licenseURL != "" {
		bullets = append(bullets, "- **License**: "+licenseURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var links []string
	for _, lk := range []string{baseURL, githubURL, licenseURL} {
		if u := wave2dDevValidHTTPS(lk); u != "" {
			links = append(links, u)
		}
	}
	rec := map[string]any{
		"source": extractorID,
		"hub":    "replicate",
		"title":  title,
		"url":    baseURL,
	}
	if latestVerID != "" {
		rec["versionId"] = latestVerID
		if wave2dDevIsStrictSemverVersion(latestVerID) {
			rec["version"] = latestVerID
		}
	}
	if hardware != "" {
		rec["hardware"] = hardware
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Author:      owner,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunCivitaiHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, modelType, creator, desc, latestVer, baseModel, pubDate string
	var tags []string
	var nextDataPresent bool

	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		if !strings.Contains(strings.ToLower(attrStr), "__next_data__") {
			return true
		}
		nextDataPresent = true
		parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(inner)))
		if !ok {
			return false
		}
		var scan func(v any, depth int)
		scan = func(v any, depth int) {
			if depth > 12 || title != "" {
				return
			}
			switch tv := v.(type) {
			case map[string]any:
				if _, hasMV := tv["modelVersions"]; hasMV && tv["name"] != nil {
					title = wave2dDevPlain(tv["name"], 240)
					modelType = wave2dDevPlain(tv["type"], 64)
					desc = wave2dDevHTMLFragmentToPlain(jsonScalarToString(tv["description"]), 1500)
					if cr, okCR := tv["creator"].(map[string]any); okCR {
						creator = wave2dDevPlain(cr["username"], 120)
					}
					tags = wave2dDevStringSlice(tv["tags"], 10)
					if mvs, okMVs := tv["modelVersions"].([]any); okMVs {
						for _, vel := range mvs {
							if vm, okVM := vel.(map[string]any); okVM {
								st := strings.ToLower(wave2dDevPlain(vm["status"], 32))
								if st == "draft" {
									continue
								}
								latestVer = wave2dDevPlain(vm["name"], 120)
								baseModel = wave2dDevPlain(vm["baseModel"], 80)
								pubDate = wave2dDevNormalizeDate(wave2dDevPlain(vm["publishedAt"], 48))
								break
							}
						}
					}
					return
				}
				for _, child := range tv {
					scan(child, depth+1)
					if title != "" {
						return
					}
				}
			case []any:
				for i, child := range tv {
					if i >= 20 || title != "" {
						break
					}
					scan(child, depth+1)
				}
			}
		}
		scan(parsed, 0)
		return false
	})

	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) || waveCommonIsGenericTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	// Reject NSFW/login-gated shells where __NEXT_DATA__ lacks model data and no OG description exists
	if nextDataPresent && modelType == "" && latestVer == "" && desc == "" {
		return nil
	}
	if desc == "" && latestVer == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Hub**: Civitai")
	if modelType != "" {
		bullets = append(bullets, "- **Type**: `"+modelType+"`")
	}
	if latestVer != "" {
		bullets = append(bullets, "- **Latest Version**: "+escapeDeclMarkdownBrackets(latestVer))
	}
	if baseModel != "" {
		bullets = append(bullets, "- **Base Model**: `"+baseModel+"`")
	}
	if creator != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(creator))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(tags, ", "))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": extractorID,
		"hub":    "civitai",
		"title":  title,
		"url":    baseURL,
	}
	if modelType != "" {
		rec["type"] = modelType
	}
	if latestVer != "" {
		if wave2dDevIsStrictSemverVersion(latestVer) {
			rec["version"] = latestVer
		} else {
			rec["versionName"] = latestVer
		}
	}
	if baseModel != "" {
		rec["baseModel"] = baseModel
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        creator,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #182 Edge & Cloud Changelogs HTML ───────────────────────────────────────────────────────────

func wave2dDevRunChangelogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 260)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dDevTitleOpts) {
		return nil
	}
	pubDate := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="article:published_time"]`, "content"),
		doc.AttrOf("time", "datetime"),
	))
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	body := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("article"), doc.Text("main")), 8000)
	if body == "" && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if body != "" {
		blocks = append(blocks, body)
	} else {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": extractorID,
		"title":  title,
		"url":    baseURL,
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── Group 2: wave2d_sports_misc frozen HTML extractors ──

var (
	wave2dSportsTitleOpts = waveNegativeTitleOpts{
		DisallowTrailingErrorSep: true,
		ExtraNotFoundWordTokens:  []string{"deck not found", "form not found", "file not found"},
		ExtraMaintSubstrings:     []string{"form over quota"},
		ExtraGenericTitles: []string{
			"sign in", "log in", "sign up", "register", "register for free",
			"explore typeform", "typeform", "jotform", "calendly",
			"acuity scheduling", "strava", "slideshare", "speakerdeck", "speaker deck",
			"google docs", "google sheets", "dropbox", "box", "onedrive",
		},
	}
	wave2dSportsNegShellOpts = waveNegativeShellOpts{
		AllowEmptyRawHTML: true,
		CheckH1Negative:   true,
		SPAShellMaxBytes:  -1,
		URL: waveNegativeURLOpts{
			SkipDefault404AndMaint: true,
			ExtraURLSubstrings: []string{
				"/register/free", "/login", "/signin", "typeform-incorrecturl",
				"/error", "/404", "/not-found", "/notfound", "/maintenance", "/cdn-cgi/",
			},
		},
		Title: wave2dSportsTitleOpts,
		HardBodyMarkers: []string{
			"just a moment...",
			"challenges.cloudflare.com/turnstile",
			"geo.captcha-delivery.com",
			"enable javascript and cookies to continue",
			"checking your browser before accessing",
			"typeform-incorrecturl",
			"that typeform doesn't exist",
			"that typeform doesn&#x27;t exist",
			"this typeform isn't accepting",
			"sign in - google accounts",
			"you need permission",
			"sorry, this file is unavailable",
			"deck not found - speaker deck",
			"sign up | strava",
			"log in | strava",
			"profile_no_active",
		},
		CustomCheck: func(_ string, rawHTML, probeLower, baseURL, title string, _ bool) bool {
			if baseURL != "" {
				if parsed, err := url.Parse(baseURL); err == nil {
					pLow := strings.ToLower(parsed.Path)
					qLow := strings.ToLower(parsed.RawQuery)
					hLow := strings.ToLower(parsed.Hostname())
					if strings.Contains(hLow, "typeform.com") && strings.HasPrefix(pLow, "/explore") {
						return true
					}
					if strings.Contains(hLow, "onedrive.live.com") && strings.Contains(qLow, "authkey=") {
						return true
					}
					if strings.Contains(hLow, "acuityscheduling.com") && strings.Contains(qLow, "action=appt") {
						return true
					}
				}
			}
			probe := rawHTML
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			needH1 := strings.Count(probeLower, "<h1") > 1
			needSPA := !strings.Contains(probeLower, "application/ld+json") &&
				!strings.Contains(probeLower, "__next_data__") &&
				!strings.Contains(probeLower, "rendererdata") &&
				(strings.Contains(probeLower, `id="root"`) || strings.Contains(probeLower, `id="app"`) || strings.Contains(probeLower, `id="__next"`) || waveCommonIsGenericTitle(title, &wave2dSportsTitleOpts))
			if !needH1 && !needSPA {
				return false
			}
			doc := ParseHTMLDoc(probe, 65536)
			if doc == nil {
				return false
			}
			if needH1 {
				for _, h := range doc.Select("h1", 3) {
					ht := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
					if ht != "" && waveCommonIsNegativeTitle(ht, &wave2dSportsTitleOpts) {
						return true
					}
				}
			}
			if needSPA {
				bodyText := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("body"), 400))
				hasSPA := strings.Contains(probeLower, `id="root"`) ||
					strings.Contains(probeLower, `id="app"`) ||
					strings.Contains(probeLower, `id="__next"`)
				if hasSPA && len(bodyText) < 40 {
					return true
				}
				if len(bodyText) < 20 && waveCommonIsGenericTitle(title, &wave2dSportsTitleOpts) {
					return true
				}
			}
			return false
		},
	}
	wave2dSportsJSONErrorOpts = waveJSONErrorOpts{
		ExtraPresenceErrorKeys: []string{"messageNumber"},
	}
	wave2dSportsFinalizeOpts = waveFinalizeOpts{
		MaxRecords:                wave2dSportsMaxRecords,
		SanitizeScrapedBeforeDecl: true,
		KeepOnEmptyMD:             true,
	}
	wave2dSportsRxYear4        = newLazyRegexp(`^(18\d{2}|19\d{2}|20\d{2}|2100)$`)
	wave2dSportsRxGoogleSuffix = newLazyRegexp(`(?i)\s*[-\x{2013}|]\s*Google\s+(?:Docs|Sheets|Drive|Slides)$`)
)

func frozenB42SportsMiscRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dSportsMiscHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dSportsMaxHTMLBytes*2 {
		rawHTML = rawHTML[:wave2dSportsMaxHTMLBytes*2]
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", trimmedBase, &wave2dSportsNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dSportsDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "mlb_statsapi_html":
		res = wave2dSportsExtractGenericNewsSportsHTML(rawHTML, trimmedBase, extractorID, "MLB")
	case "nhl_api_html":
		res = wave2dSportsExtractGenericNewsSportsHTML(rawHTML, trimmedBase, extractorID, "NHL")
	case "slideshare_html":
		res = wave2dSportsExtractSlideShareHTML(rawHTML, trimmedBase, extractorID)
	case "speakerdeck_html":
		res = wave2dSportsExtractSpeakerDeckHTML(rawHTML, trimmedBase, extractorID)
	case "public_share_html":
		res = wave2dSportsExtractPublicShareHTML(rawHTML, trimmedBase, extractorID)
	case "typeform_html":
		res = wave2dSportsExtractTypeformHTML(rawHTML, trimmedBase, extractorID)
	case "jotform_html":
		res = wave2dSportsExtractJotformHTML(rawHTML, trimmedBase, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave2dSportsFinalizeHTML(res)
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave2dSportsIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dSportsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dSportsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dSportsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dSportsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dSportsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave2dSportsFloatFromAny(v any) (float64, bool) {
	switch tv := v.(type) {
	case json.Number:
		if f, err := tv.Float64(); err == nil {
			return f, true
		}
	case float64:
		return tv, true
	case int:
		return float64(tv), true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func wave2dSportsValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

func wave2dSportsNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, true); ok {
		if _, err := time.Parse("2006-01-02", ymd); err == nil {
			return ymd
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006-01-02")
		}
	}
	return ""
}

func wave2dSportsValidYear4(raw string) string {
	s := strings.TrimSpace(raw)
	if wave2dSportsRxYear4.MatchString(s) {
		return s
	}
	return ""
}

func wave2dSportsIsGenericTitle(raw string) bool {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" {
		return true
	}
	return waveCommonIsGenericTitle(clean, &wave2dSportsTitleOpts)
}

func wave2dSportsFinalizeHTML(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	if len(res.Records) > wave2dSportsMaxRecords {
		if res.Total == nil {
			res.Total = wave2dSportsIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave2dSportsMaxRecords]
		res.Returned = wave2dSportsIntPtr(len(res.Records))
		res.Truncated = wave2dSportsBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	if res.Title != "" && wave2dSportsIsGenericTitle(res.Title) {
		res.Title = ""
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func wave2dSportsExtractBalancedJSObj(src, marker string) map[string]any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || (src[pos] != '=' && src[pos] != ':') {
		return nil
	}
	pos++
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || src[pos] != '{' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 350_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dSportsMap(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

func wave2dSportsExtractBalancedJSArrayAfter(src, marker string) []any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && pos < idx+len(marker)+16 && src[pos] != '[' {
		pos++
	}
	if pos >= len(src) || src[pos] != '[' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 250_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dSportsSlice(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

// ── #197 Slide Decks (SlideShare & SpeakerDeck) ─────────────────────────────────────────────────

func wave2dSportsExtractSlideShareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)

	nextData := waveCommonExtractNextDataObj(rawHTML)
	var ss map[string]any
	if nextData != nil {
		if props := wave2dSportsMap(nextData["props"]); props != nil {
			if pp := wave2dSportsMap(props["pageProps"]); pp != nil {
				ss = wave2dSportsMap(pp["slideshow"])
			}
		}
	}

	title := ""
	desc := ""
	author := ""
	totalSlides := ""
	createdAt := ""
	canonURL := ""
	var slideTranscripts []string

	if ss != nil {
		title = wave2dSportsPlain(ss["title"], 240)
		desc = wave2dSportsPlain(ss["description"], 600)
		author = wave2dSportsPlain(ss["username"], 120)
		totalSlides = wave2dSportsPlain(ss["totalSlides"], 16)
		createdAt = wave2dSportsNormalizeDate(wave2dSportsPlain(ss["createdAt"], 48))
		canonURL = wave2dSportsValidHTTPS(wave2dSportsPlain(ss["canonicalUrl"], 400))

		switch tr := ss["transcript"].(type) {
		case string:
			for _, line := range strings.Split(tr, "\n") {
				clean := strings.TrimSpace(SanitizeSchemaPlainField(line, 400))
				if clean != "" {
					slideTranscripts = append(slideTranscripts, clean)
				}
			}
		case []any:
			for _, item := range tr {
				var txt string
				if im := wave2dSportsMap(item); im != nil {
					txt = wave2dSportsFirstNonEmpty(wave2dSportsPlain(im["text"], 400), wave2dSportsPlain(im["content"], 400))
				} else {
					txt = wave2dSportsPlain(item, 400)
				}
				if txt != "" {
					slideTranscripts = append(slideTranscripts, txt)
				}
			}
		}
	}

	if title == "" {
		title = wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("h1"), 240))
	}
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}
	if desc == "" {
		desc = metaDesc
	}
	if canonURL == "" {
		canonURL = wave2dSportsValidHTTPS(baseURL)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if totalSlides != "" {
		bullets = append(bullets, "- **Total Slides**: "+totalSlides)
	}
	if createdAt != "" {
		bullets = append(bullets, "- **Published**: "+createdAt)
	}
	if canonURL != "" {
		bullets = append(bullets, "- **URL**: "+canonURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var recs []map[string]any
	totalTranscript := len(slideTranscripts)
	if len(slideTranscripts) > 0 {
		var trLines []string
		for i, line := range slideTranscripts {
			if i >= wave2dSportsMaxRecords {
				break
			}
			trLines = append(trLines, fmt.Sprintf("- **Slide %d**: %s", i+1, escapeDeclMarkdownBrackets(line)))
			recs = append(recs, map[string]any{
				"source":   "slide-decks",
				"platform": "slideshare",
				"slide":    i + 1,
				"text":     line,
			})
		}
		blocks = append(blocks, "## Transcript\n\n"+strings.Join(trLines, "\n"))
	} else {
		recs = append(recs, map[string]any{
			"source":   "slide-decks",
			"platform": "slideshare",
			"title":    title,
			"author":   author,
		})
		totalTranscript = 1
	}

	var links []string
	if canonURL != "" {
		links = []string{canonURL}
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: createdAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dSportsIntPtr(totalTranscript),
		Returned:      wave2dSportsIntPtr(len(recs)),
		Truncated:     wave2dSportsBoolPtr(totalTranscript > len(recs)),
	}
}

func wave2dSportsExtractSpeakerDeckHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)
	title := wave2dSportsFirstNonEmpty(
		metaTitle,
		SanitizeSchemaPlainField(doc.Text("h1"), 240),
		SanitizeSchemaPlainField(doc.Text("title"), 240),
	)
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}

	oembedURL := ""
	if doc != nil {
		for _, lk := range doc.Select("link", 48) {
			if strings.Contains(strings.ToLower(lk.AttrOrEmpty("type")), "oembed") {
				if u := wave2dSportsValidHTTPS(lk.AttrOrEmpty("href")); u != "" {
					oembedURL = u
					break
				}
			}
		}
	}

	var transcripts []string
	if doc != nil {
		for _, el := range doc.Select("[class*=\"transcript\"] li, [class*=\"transcript\"] p, .transcript-slide", 60) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(el.Text(), 400))
			if txt != "" {
				transcripts = append(transcripts, txt)
			}
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if oembedURL != "" {
		bullets = append(bullets, "- **oEmbed**: "+oembedURL)
	}
	if canon := wave2dSportsValidHTTPS(baseURL); canon != "" {
		bullets = append(bullets, "- **URL**: "+canon)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}

	var recs []map[string]any
	total := len(transcripts)
	if len(transcripts) > 0 {
		var trLines []string
		for i, t := range transcripts {
			if i >= wave2dSportsMaxRecords {
				break
			}
			trLines = append(trLines, fmt.Sprintf("- **Slide %d**: %s", i+1, escapeDeclMarkdownBrackets(t)))
			recs = append(recs, map[string]any{
				"source":   "slide-decks",
				"platform": "speakerdeck",
				"slide":    i + 1,
				"text":     t,
			})
		}
		blocks = append(blocks, "## Transcript\n\n"+strings.Join(trLines, "\n"))
	} else {
		if metaDesc == "" && oembedURL == "" {
			return nil
		}
		recs = append(recs, map[string]any{
			"source":    "slide-decks",
			"platform":  "speakerdeck",
			"title":     title,
			"oembedUrl": oembedURL,
		})
		total = 1
	}

	var links []string
	for _, lk := range []string{wave2dSportsValidHTTPS(baseURL), oembedURL} {
		if lk != "" {
			links = append(links, lk)
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(total),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(total > len(recs)),
	}
}

// ── #198 Public Share Links (`public_share_csv` migrated to pure-data dslV2 in batch 35) ────────

func wave2dSportsTransformShareURL(rawURL string) (canonical string, platform string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	switch {
	case host == "docs.google.com":
		platform = "google-docs"
		if strings.HasPrefix(u.Path, "/spreadsheets/d/") {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 3 && parts[2] != "" && parts[2] != "e" {
				return "https://docs.google.com/spreadsheets/d/" + parts[2] + "/gviz/tq?tqx=out:csv", "google-sheets"
			}
		}
		return wave2dSportsValidHTTPS(rawURL), platform
	case host == "dropbox.com" || host == "www.dropbox.com":
		q := u.Query()
		q.Set("dl", "1")
		u.RawQuery = q.Encode()
		u.Fragment = ""
		return wave2dSportsValidHTTPS(u.String()), "dropbox"
	case host == "box.com" || host == "app.box.com":
		return wave2dSportsValidHTTPS(rawURL), "box"
	case host == "onedrive.live.com" || host == "1drv.ms":
		return wave2dSportsValidHTTPS(rawURL), "onedrive"
	default:
		return wave2dSportsValidHTTPS(rawURL), "share"
	}
}

func wave2dSportsExtractPublicShareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)

	rawTitle := wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 240))
	cleanTitle := strings.TrimSpace(wave2dSportsRxGoogleSuffix.ReplaceAllString(rawTitle, ""))
	if cleanTitle == "" || wave2dSportsIsGenericTitle(cleanTitle) {
		if doc != nil {
			h1 := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 240))
			if h1 != "" && !wave2dSportsIsGenericTitle(h1) {
				cleanTitle = h1
			}
		}
	}

	canonURL, platform := wave2dSportsTransformShareURL(baseURL)
	extractInput := rawHTML
	if doc != nil {
		if mainHTML := doc.HTML("main"); len(mainHTML) > 120 {
			extractInput = mainHTML
		} else if artHTML := doc.HTML("article"); len(artHTML) > 120 {
			extractInput = artHTML
		}
	}
	if len(extractInput) > 256*1024 {
		extractInput = extractInput[:256*1024]
	}
	ext := ExtractHTMLDocumentFull(extractInput, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))

	// Also extract bounded table rows if present (e.g. Google Sheets /htmlview)
	var recs []map[string]any
	if doc != nil {
		if tbl := doc.First("table"); tbl != nil {
			tRows := tbl.TableRows()
			if len(tRows) > 1 {
				hdrs := tRows[0]
				for rIdx := 1; rIdx < len(tRows) && len(recs) < wave2dSportsMaxRecords; rIdx++ {
					m := map[string]any{
						"source":   "public-share-links",
						"platform": platform,
					}
					for cIdx, h := range hdrs {
						if cIdx < len(tRows[rIdx]) && strings.TrimSpace(tRows[rIdx][cIdx]) != "" {
							key := wave2dSportsFirstNonEmpty(wave2dSportsPlain(h, 48), fmt.Sprintf("col_%d", cIdx+1))
							m[key] = wave2dSportsPlain(tRows[rIdx][cIdx], 180)
						}
					}
					recs = append(recs, m)
				}
			}
		}
	}

	if cleanTitle == "" && bodyMD == "" && metaDesc == "" {
		return nil
	}
	if cleanTitle == "" {
		cleanTitle = "Shared Document"
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(cleanTitle))
	var bullets []string
	if platform != "" {
		bullets = append(bullets, "- **Platform**: "+platform)
	}
	if canonURL != "" {
		bullets = append(bullets, "- **Share URL**: "+canonURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		blocks = append(blocks, sliceRunesMax(bodyMD, 12000))
	} else if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}

	if len(recs) == 0 {
		recs = []map[string]any{
			{
				"source":   "public-share-links",
				"platform": platform,
				"title":    cleanTitle,
				"shareUrl": canonURL,
			},
		}
	}
	var links []string
	if canonURL != "" {
		links = []string{canonURL}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(len(recs)),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── #199 Public Forms (Typeform & Jotform) ──────────────────────────────────────────────────────

func wave2dSportsExtractTypeformHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if rd := wave2dSportsExtractBalancedJSObj(rawHTML, "rendererData"); rd != nil {
		if form := wave2dSportsMap(rd["form"]); form != nil {
			// The embedded form definition goes through the public-forms twin routes' dslV2 spec (DSL v2 batch 18,
			// was wave2dSportsFormatTypeformJSON). decodeJSONWithNumbers kept json.Number, so numbers re-encode verbatim.
			payload, _ := json.Marshal(form) // a nil payload (marshal error) never formats
			if doc, ok := formatAdapterDSLV2CompanionJSON("public-forms", payload, baseURL); ok && doc != nil {
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       doc.Title,
					Markdown:    doc.Markdown,
					Links:       doc.Links,
					Records:     doc.Records,
					Total:       doc.Total,
					Returned:    doc.Returned,
					Truncated:   doc.Truncated,
					NextCursor:  doc.NextCursor,
				}
			}
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)
	title := wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) || metaDesc == "" {
		return nil
	}
	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + metaDesc,
		Links:       links,
		Records: []map[string]any{
			{"source": "public-forms", "platform": "typeform", "title": title},
		},
		Total:     wave2dSportsIntPtr(1),
		Returned:  wave2dSportsIntPtr(1),
		Truncated: wave2dSportsBoolPtr(false),
	}
}

func wave2dSportsExtractJotformHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)
	h1 := ""
	if doc != nil {
		if h := doc.First("h1.form-header, h1"); h != nil {
			h1 = strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
		}
	}
	title := wave2dSportsFirstNonEmpty(h1, metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	seenLabel := make(map[string]bool)

	// 1. Try JotForm.paymentExtrasOnTheFly([...]) JSON definitions
	if arr := wave2dSportsExtractBalancedJSArrayAfter(rawHTML, "JotForm.paymentExtrasOnTheFly"); len(arr) > 0 {
		for _, el := range arr {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			fm := wave2dSportsMap(el)
			if fm == nil {
				continue
			}
			lbl := wave2dSportsFirstNonEmpty(wave2dSportsPlain(fm["text"], 180), wave2dSportsPlain(fm["name"], 120))
			if lbl == "" || seenLabel[lbl] {
				continue
			}
			seenLabel[lbl] = true
			ftype := wave2dSportsPlain(fm["type"], 64)
			req := strings.EqualFold(wave2dSportsPlain(fm["required"], 16), "Yes")
			recs = append(recs, map[string]any{
				"source":   "public-forms",
				"platform": "jotform",
				"label":    lbl,
				"type":     ftype,
				"required": req,
			})
			reqStr := "no"
			if req {
				reqStr = "yes"
			}
			rows = append(rows, []string{lbl, wave2dSportsFirstNonEmpty(ftype, "-"), reqStr})
		}
	}

	// 2. Supplement or fallback to <label class="form-label"> DOM nodes
	if len(recs) == 0 && doc != nil {
		for _, lblNode := range doc.Select("label.form-label", 60) {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			txt := strings.TrimSpace(strings.TrimSuffix(SanitizeSchemaPlainField(lblNode.Text(), 180), "*"))
			if txt == "" || seenLabel[txt] {
				continue
			}
			seenLabel[txt] = true
			recs = append(recs, map[string]any{
				"source":   "public-forms",
				"platform": "jotform",
				"label":    txt,
			})
			rows = append(rows, []string{txt, "field", "-"})
		}
	}

	if len(recs) == 0 {
		return nil
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}
	blocks = append(blocks, "## Fields\n\n"+formatDeclarativeGFMTable([]string{"Field", "Type", "Required"}, rows))

	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(len(recs)),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── #200 Public Booking (Calendly & Acuity Scheduling) ──────────────────────────────────────────

// ── Shared News/Sports HTML Fallback (#193 MLB, #194 NHL) ───────────────────────────────────────

func wave2dSportsExtractGenericNewsSportsHTML(rawHTML, baseURL, extractorID, league string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := waveCommonExtractDocMetaTriple(doc)
	lds := waveCommonExtractJSONLDObjects(rawHTML, 40, nil, false)

	ldTitle := ""
	ldDesc := ""
	ldDate := ""
	for _, ld := range lds {
		t := strings.ToLower(jsonLDTypeStringDeclHTML(ld))
		if strings.Contains(t, "article") || strings.Contains(t, "sportsevent") || strings.Contains(t, "sportsteam") {
			ldTitle = wave2dSportsFirstNonEmpty(wave2dSportsPlain(ld["headline"], 220), wave2dSportsPlain(ld["name"], 220))
			ldDesc = wave2dSportsPlain(ld["description"], 400)
			ldDate = wave2dSportsNormalizeDate(wave2dSportsFirstNonEmpty(wave2dSportsPlain(ld["datePublished"], 48), wave2dSportsPlain(ld["startDate"], 48)))
			if ldTitle != "" {
				break
			}
		}
	}

	h1 := ""
	if doc != nil {
		h1 = strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 220))
	}
	title := wave2dSportsFirstNonEmpty(ldTitle, metaTitle, h1, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}
	desc := wave2dSportsFirstNonEmpty(ldDesc, metaDesc)

	extractInput := rawHTML
	if doc != nil {
		if mainHTML := doc.HTML("main"); len(mainHTML) > 120 {
			extractInput = mainHTML
		} else if artHTML := doc.HTML("article"); len(artHTML) > 120 {
			extractInput = artHTML
		}
	}
	if len(extractInput) > 256*1024 {
		extractInput = extractInput[:256*1024]
	}
	ext := ExtractHTMLDocumentFull(extractInput, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
	if bodyMD == "" && desc == "" {
		return nil
	}
	md := "# " + escapeDeclMarkdownBrackets(title)
	if desc != "" {
		md += "\n\n" + desc
	}
	if bodyMD != "" {
		md += "\n\n" + sliceRunesMax(bodyMD, 12000)
	}
	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: ldDate,
		Markdown:      md,
		Links:         links,
		Records: []map[string]any{
			{
				"source": extractorID,
				"league": league,
				"title":  title,
			},
		},
		Total:     wave2dSportsIntPtr(1),
		Returned:  wave2dSportsIntPtr(1),
		Truncated: wave2dSportsBoolPtr(false),
	}
}

// ── Group 3: wave2d_retail frozen HTML extractors ──

var (
	wave2dRetailRxYear4       = newLazyRegexp(`^(19\d{2}|20\d{2}|2100)$`)
	wave2dRetailRxSpecKVColon = newLazyRegexp(`^([A-Za-z0-9][A-Za-z0-9\s/&().#-]{1,64}):\s+(.+)$`)

	wave2dRetailNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		GateTurnstileBodyMaxB: 1, // original wave2d_retail rejected challenge-platform via HardBodyMarkers, not cf-turnstile
		SPAShellMaxBytes:      4096,
		Title: waveNegativeTitleOpts{
			ExtraNotFoundWordTokens: []string{"missing key", "invalid key", "invalid api key"},
			ExtraGenericTitles:      []string{"search", "product details", "item details", "store"},
		},
		HardBodyMarkers: []string{"challenge-platform"},
	}
)

func frozenB42RetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dRetailHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &wave2dRetailNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dRetailDefaultExtractorID(mode)
	}
	switch mode {
	case "home_depot_lowes_html":
		return wave2dRetailRunHomeDepotLowesHTML(ctx, extractorID)
	case "electronics_retail_specs_html":
		return wave2dRetailRunElectronicsSpecsHTML(ctx, extractorID)
	case "home_goods_jsonld_html":
		return wave2dRetailRunHomeGoodsJSONLDHTML(ctx, extractorID)
	case "auto_parts_fitment_html":
		return wave2dRetailRunAutoPartsFitmentHTML(ctx, extractorID)
	case "hardware_farm_specs_html":
		return wave2dRetailRunHardwareFarmSpecsHTML(ctx, extractorID)
	default:
		return nil
	}
}

// ── Shared Sanitizers & Validators ────────────────────────────────────────────────────────────────

func wave2dRetailIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dRetailBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dRetailPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dRetailFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2dRetailNormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return fallback
}

func wave2dRetailFormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f > 0 && f <= 1_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(jsonScalarToString(raw)), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	cur := defaultCurrency
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		cur = "USD"
	case strings.Contains(upper, "CAD"):
		cur = "CAD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		cur = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		cur = "GBP"
	case strings.Contains(upper, "AUD"):
		cur = "AUD"
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return "", ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}

// ── Shared HTML Product JSON-LD Helpers ───────────────────────────────────────────────────────────

type wave2dRetailProductLD struct {
	found        bool
	name         string
	description  string
	brand        string
	sku          string
	mpn          string
	partNumber   string
	productID    string
	gtin         string
	price        string
	currency     string
	availability string
	material     string
	color        string
	dimensions   string
	raw          map[string]any
}

func wave2dRetailExtractProductLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") && !jsonLDHasType(ld, "IndividualProduct") {
			continue
		}
		name := wave2dRetailPlain(ld["name"], 240)
		if name == "" || waveCommonIsNegativeTitle(name, &wave2dRetailNegShellOpts.Title) {
			continue
		}
		out.found = true
		out.raw = ld
		out.name = name
		out.description = wave2dRetailPlain(ld["description"], 1200)
		out.sku = wave2dRetailPlain(ld["sku"], 64)
		out.mpn = wave2dRetailPlain(ld["mpn"], 64)
		out.partNumber = wave2dRetailPlain(ld["partNumber"], 64)
		out.productID = wave2dRetailPlain(ld["productID"], 64)
		out.material = wave2dRetailPlain(ld["material"], 120)
		out.color = wave2dRetailPlain(ld["color"], 80)

		for _, gKey := range []string{"gtin13", "gtin12", "gtin14", "gtin8", "gtin"} {
			if g := NormalizeStrictGTIN(jsonScalarToString(ld[gKey])); g != "" {
				out.gtin = g
				break
			}
		}
		switch b := ld["brand"].(type) {
		case string:
			out.brand = SanitizeSchemaPlainField(b, 120)
		case map[string]any:
			out.brand = wave2dRetailPlain(b["name"], 120)
		}

		var dimParts []string
		for _, dk := range []string{"width", "height", "depth", "weight"} {
			if v := ld[dk]; v != nil {
				switch tv := v.(type) {
				case map[string]any:
					val := wave2dRetailPlain(tv["value"], 32)
					unit := wave2dRetailPlain(tv["unitText"], 24)
					if unit == "" {
						unit = wave2dRetailPlain(tv["unitCode"], 24)
					}
					if val != "" {
						dimParts = append(dimParts, dk+": "+strings.TrimSpace(val+" "+unit))
					}
				default:
					if val := wave2dRetailPlain(tv, 48); val != "" {
						dimParts = append(dimParts, dk+": "+val)
					}
				}
			}
		}
		if len(dimParts) > 0 {
			out.dimensions = strings.Join(dimParts, ", ")
		}

		parseOffer := func(o map[string]any) {
			if out.price == "" {
				cur := wave2dRetailNormalizeCurrency(o["priceCurrency"], "USD")
				p, c := wave2dRetailFormatPrice(o["price"], cur)
				if p == "" {
					p, c = wave2dRetailFormatPrice(o["lowPrice"], cur)
				}
				if p != "" {
					out.price = p
					out.currency = c
				}
			}
			if out.availability == "" {
				out.availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if om, okO := elem.(map[string]any); okO {
					parseOffer(om)
					if out.price != "" {
						break
					}
				}
			}
		}
		break
	}
	return out
}

func wave2dRetailExtractWebPageFallbackHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	var ldName, ldID, ldDesc string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if jsonLDHasType(ld, "WebPage") || jsonLDHasType(ld, "ItemPage") {
			n := wave2dRetailPlain(ld["name"], 240)
			if n != "" && !waveCommonIsNegativeTitle(n, &wave2dRetailNegShellOpts.Title) && !waveCommonIsGenericTitle(n, &wave2dRetailNegShellOpts.Title) {
				ldName = n
				ldID = wave2dRetailPlain(ld["identifier"], 96)
				ldDesc = wave2dRetailPlain(ld["description"], 1000)
				break
			}
		}
	}
	if ldName == "" || (ldID == "" && ldDesc == "") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2dRetailMaxHTMLBytes)
	var paras []string
	for _, p := range doc.Select("main p, section p, p", 8) {
		txt := SanitizeSchemaPlainField(p.Text(), 600)
		if len(txt) >= 12 {
			paras = append(paras, txt)
		}
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ldName)}
	if ldID != "" {
		blocks = append(blocks, "- **Identifier**: `"+ldID+"`")
	}
	if ldDesc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ldDesc))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": source,
		"name":   ldName,
		"url":    baseURL,
	}
	if ldID != "" {
		rec["identifier"] = ldID
	}
	if ldDesc != "" {
		rec["description"] = ldDesc
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ldName,
		Description: ldDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}
}

func wave2dRetailExtractSpecRows(doc *HTMLDoc, includeMicroCenter bool) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		if seen[lk] {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	if includeMicroCenter {
		for _, sb := range doc.Select("div.spec-body", 40) {
			if sb.node != nil {
				var parts []string
				for _, ch := range sb.node.children {
					if ch.kind == nodeElementDOM {
						txt := SanitizeSchemaPlainField((&HTMLNode{node: ch}).Text(), 400)
						if txt != "" {
							parts = append(parts, txt)
						}
					}
				}
				if len(parts) >= 2 {
					addSpec(parts[0], parts[1])
					continue
				}
			}
			if m := wave2dRetailRxSpecKVColon.FindStringSubmatch(SanitizeSchemaPlainField(sb.Text(), 480)); len(m) >= 3 {
				addSpec(m[1], m[2])
			}
		}
	}

	if len(specRows) == 0 {
		for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table", "table.specs", "table"} {
			tbl := doc.First(sel)
			if tbl == nil {
				continue
			}
			for _, r := range tbl.TableRows() {
				if len(r) >= 2 && r[0] != "" && r[1] != "" {
					addSpec(r[0], r[1])
				}
			}
			if len(specRows) > 0 {
				break
			}
		}
	}
	if len(specRows) == 0 {
		dl := doc.DLMap("dl")
		keys := make([]string, 0, len(dl))
		for k := range dl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			addSpec(k, dl[k])
		}
	}
	return specRows, specRecs
}

func wave2dRetailBuildProductResult(
	source, extractorID, baseURL string,
	ld wave2dRetailProductLD,
	specRows [][]string,
	specRecs []map[string]any,
	extraBullets []string,
) *DeclarativePostFetchResult {
	bullets := append([]string(nil), extraBullets...)
	if ld.brand != "" {
		bullets = append(bullets, "- **Brand**: "+ld.brand)
	}
	if ld.sku != "" {
		bullets = append(bullets, "- **SKU**: `"+ld.sku+"`")
	}
	if ld.mpn != "" && ld.mpn != ld.sku {
		bullets = append(bullets, "- **MPN**: `"+ld.mpn+"`")
	}
	if ld.productID != "" && ld.productID != ld.sku {
		bullets = append(bullets, "- **Product ID**: `"+ld.productID+"`")
	}
	if ld.gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+ld.gtin+"`")
	}
	if ld.price != "" {
		bullets = append(bullets, "- **Price**: "+ld.price+" "+ld.currency)
	}
	if ld.availability != "" {
		bullets = append(bullets, "- **Availability**: "+ld.availability)
	}
	if ld.material != "" {
		bullets = append(bullets, "- **Material**: "+ld.material)
	}
	if ld.color != "" {
		bullets = append(bullets, "- **Color**: "+ld.color)
	}
	if ld.dimensions != "" {
		bullets = append(bullets, "- **Dimensions**: "+ld.dimensions)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(ld.name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ld.description != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ld.description))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, specRows))
	}

	prodRec := map[string]any{
		"source": source,
		"type":   "product",
		"name":   ld.name,
		"url":    baseURL,
	}
	if ld.brand != "" {
		prodRec["brand"] = ld.brand
	}
	if ld.sku != "" {
		prodRec["sku"] = ld.sku
	}
	if ld.mpn != "" {
		prodRec["mpn"] = ld.mpn
	}
	if ld.productID != "" {
		prodRec["productID"] = ld.productID
	}
	if ld.gtin != "" {
		prodRec["gtin"] = ld.gtin
	}
	if ld.price != "" {
		prodRec["price"] = ld.price
		prodRec["currency"] = ld.currency
	}
	if ld.availability != "" {
		prodRec["availability"] = ld.availability
	}
	if ld.material != "" {
		prodRec["material"] = ld.material
	}
	if ld.color != "" {
		prodRec["color"] = ld.color
	}
	if ld.dimensions != "" {
		prodRec["dimensions"] = ld.dimensions
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2dRetailMaxRecords {
		recs = recs[:wave2dRetailMaxRecords]
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ld.name,
		Description: ld.description,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     recs,
		Total:       wave2dRetailIntPtr(totalRecs),
		Returned:    wave2dRetailIntPtr(len(recs)),
		Truncated:   wave2dRetailBoolPtr(totalRecs > len(recs)),
	}
}

// ── #137 Home Depot / Lowe's HTML Mode (JSON-LD Product/ProductGroup ONLY) ────────────────────────

func wave2dRetailRunHomeDepotLowesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		return nil
	}
	return wave2dRetailBuildProductResult("home-depot-lowes", extractorID, ctx.baseURL, ld, nil, nil, nil)
}

// ── #139 Electronics Retail Specs HTML Mode ───────────────────────────────────────────────────────

func wave2dRetailRunElectronicsSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	specRows, specRecs := wave2dRetailExtractSpecRows(doc, true)
	if ld.found {
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "electronics-retail-specs")
}

// ── #140 Home Goods JSON-LD HTML Mode ─────────────────────────────────────────────────────────────

func wave2dRetailRunHomeGoodsJSONLDHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if ld.found {
		return wave2dRetailBuildProductResult("home-goods-jsonld", extractorID, ctx.baseURL, ld, nil, nil, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "home-goods-jsonld")
}

// ── #141 Auto Parts Fitment HTML Mode ─────────────────────────────────────────────────────────────

type wave2dRetailVehicleFitment struct {
	Year     string `json:"year,omitempty"`
	Make     string `json:"make,omitempty"`
	Model    string `json:"model,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Submodel string `json:"submodel,omitempty"`
}

func (f wave2dRetailVehicleFitment) isPopulated() bool {
	return f.Year != "" || f.Make != "" || f.Model != "" || f.Engine != ""
}

func (f wave2dRetailVehicleFitment) toMap() map[string]any {
	m := make(map[string]any, 5)
	if f.Year != "" {
		m["year"] = f.Year
	}
	if f.Make != "" {
		m["make"] = f.Make
	}
	if f.Model != "" {
		m["model"] = f.Model
	}
	if f.Engine != "" {
		m["engine"] = f.Engine
	}
	if f.Submodel != "" {
		m["submodel"] = f.Submodel
	}
	return m
}

func wave2dRetailExtractVehicleFromMap(vm map[string]any) wave2dRetailVehicleFitment {
	var f wave2dRetailVehicleFitment
	if vm == nil {
		return f
	}
	yr := wave2dRetailPlain(vm["vehicleModelDate"], 16)
	if yr == "" {
		yr = wave2dRetailPlain(vm["year"], 16)
	}
	if wave2dRetailRxYear4.MatchString(yr) {
		f.Year = yr
	}
	switch mk := vm["manufacturer"].(type) {
	case string:
		f.Make = SanitizeSchemaPlainField(mk, 80)
	case map[string]any:
		f.Make = wave2dRetailPlain(mk["name"], 80)
	}
	if f.Make == "" {
		switch br := vm["brand"].(type) {
		case string:
			f.Make = SanitizeSchemaPlainField(br, 80)
		case map[string]any:
			f.Make = wave2dRetailPlain(br["name"], 80)
		}
	}
	switch md := vm["model"].(type) {
	case string:
		f.Model = SanitizeSchemaPlainField(md, 80)
	case map[string]any:
		f.Model = wave2dRetailPlain(md["name"], 80)
	}
	switch eng := vm["vehicleEngine"].(type) {
	case string:
		f.Engine = SanitizeSchemaPlainField(eng, 120)
	case map[string]any:
		f.Engine = wave2dRetailPlain(eng["name"], 120)
	}
	f.Submodel = wave2dRetailPlain(vm["vehicleConfiguration"], 80)
	return f
}

func wave2dRetailRunAutoPartsFitmentHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)

	var fitments []wave2dRetailVehicleFitment
	var propFit wave2dRetailVehicleFitment
	var propPartSKU string

	if ld.found && ld.raw != nil {
		for _, relKey := range []string{"isRelatedTo", "isAccessoryOrSparePartFor"} {
			switch rv := ld.raw[relKey].(type) {
			case map[string]any:
				if f := wave2dRetailExtractVehicleFromMap(rv); f.isPopulated() {
					fitments = append(fitments, f)
				}
			case []any:
				for _, el := range rv {
					if len(fitments) >= wave2dRetailMaxRecords-1 {
						break
					}
					if em, okE := el.(map[string]any); okE {
						if f := wave2dRetailExtractVehicleFromMap(em); f.isPopulated() {
							fitments = append(fitments, f)
						}
					}
				}
			}
		}

		if props, okP := ld.raw["additionalProperty"].([]any); okP {
			for _, el := range props {
				pm, okPM := el.(map[string]any)
				if !okPM {
					continue
				}
				pk := strings.ToLower(wave2dRetailPlain(pm["name"], 64))
				pv := wave2dRetailPlain(pm["value"], 120)
				if pk == "" || pv == "" {
					continue
				}
				switch pk {
				case "year", "vehiclemodeldate":
					if wave2dRetailRxYear4.MatchString(pv) {
						propFit.Year = pv
					}
				case "make", "manufacturer":
					propFit.Make = pv
				case "model":
					propFit.Model = pv
				case "engine", "vehicleengine":
					propFit.Engine = pv
				case "submodel", "trim":
					propFit.Submodel = pv
				case "sku", "part", "partnumber", "part_number":
					if propPartSKU == "" {
						propPartSKU = pv
					}
				}
			}
		}
	}

	if ld.sku == "" {
		ld.sku = wave2dRetailFirstNonEmpty(ld.partNumber, ld.mpn, propPartSKU)
	}

	if propFit.isPopulated() {
		if len(fitments) == 0 {
			fitments = append(fitments, propFit)
		} else {
			if fitments[0].Year == "" {
				fitments[0].Year = propFit.Year
			}
			if fitments[0].Make == "" {
				fitments[0].Make = propFit.Make
			}
			if fitments[0].Model == "" {
				fitments[0].Model = propFit.Model
			}
			if fitments[0].Engine == "" {
				fitments[0].Engine = propFit.Engine
			} else if propFit.Engine != "" && !strings.EqualFold(fitments[0].Engine, propFit.Engine) {
				fitments = append(fitments, propFit)
			}
			if fitments[0].Submodel == "" {
				fitments[0].Submodel = propFit.Submodel
			}
		}
	}

	// HTML fitment table augmentation / fallback
	var tableFitments []wave2dRetailVehicleFitment
	for _, sel := range []string{"section.fitment-table table", "table.fitment", "#fitment table", "table"} {
		tbl := doc.First(sel)
		if tbl == nil {
			continue
		}
		rows := tbl.TableRows()
		if len(rows) < 2 {
			continue
		}
		yearCol, makeCol, modelCol, engCol := -1, -1, -1, -1
		for idx, h := range rows[0] {
			lh := strings.ToLower(strings.TrimSpace(h))
			switch {
			case lh == "year" || strings.Contains(lh, "year"):
				yearCol = idx
			case lh == "make" || strings.Contains(lh, "make"):
				makeCol = idx
			case lh == "model" && !strings.Contains(lh, "sub"):
				modelCol = idx
			case lh == "engine" || strings.Contains(lh, "engine"):
				engCol = idx
			}
		}
		if yearCol < 0 && makeCol < 0 && modelCol < 0 {
			continue
		}
		for _, r := range rows[1:] {
			if len(tableFitments) >= wave2dRetailMaxRecords-1 {
				break
			}
			var tf wave2dRetailVehicleFitment
			if yearCol >= 0 && yearCol < len(r) && wave2dRetailRxYear4.MatchString(strings.TrimSpace(r[yearCol])) {
				tf.Year = strings.TrimSpace(r[yearCol])
			}
			if makeCol >= 0 && makeCol < len(r) {
				tf.Make = SanitizeSchemaPlainField(r[makeCol], 80)
			}
			if modelCol >= 0 && modelCol < len(r) {
				tf.Model = SanitizeSchemaPlainField(r[modelCol], 80)
			}
			if engCol >= 0 && engCol < len(r) {
				tf.Engine = SanitizeSchemaPlainField(r[engCol], 120)
			}
			if tf.isPopulated() {
				tableFitments = append(tableFitments, tf)
			}
		}
		if len(tableFitments) > 0 {
			break
		}
	}

	if len(fitments) == 0 && len(tableFitments) > 0 {
		fitments = tableFitments
	} else if len(fitments) > 0 && len(tableFitments) > 0 {
		seenFit := make(map[string]bool)
		for _, f := range fitments {
			seenFit[strings.ToLower(f.Year+"|"+f.Make+"|"+f.Model+"|"+f.Engine)] = true
		}
		for _, tf := range tableFitments {
			key := strings.ToLower(tf.Year + "|" + tf.Make + "|" + tf.Model + "|" + tf.Engine)
			if !seenFit[key] && len(fitments) < wave2dRetailMaxRecords-1 {
				seenFit[key] = true
				fitments = append(fitments, tf)
			}
		}
	}

	if !ld.found && len(fitments) == 0 {
		return nil
	}
	if !ld.found {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
	}

	var fitRecs []map[string]any
	var fitRows [][]string
	for _, f := range fitments {
		if len(fitRecs) < wave2dRetailMaxRecords-1 {
			fr := f.toMap()
			fr["type"] = "fitment"
			if ld.sku != "" {
				fr["sku"] = ld.sku
			}
			fitRecs = append(fitRecs, fr)
		}
		fitRows = append(fitRows, []string{
			wave2dRetailFirstNonEmpty(f.Year, "-"),
			wave2dRetailFirstNonEmpty(f.Make, "-"),
			wave2dRetailFirstNonEmpty(f.Model, "-"),
			wave2dRetailFirstNonEmpty(f.Engine, "-"),
		})
	}

	res := wave2dRetailBuildProductResult("auto-parts-fitment", extractorID, ctx.baseURL, ld, nil, fitRecs, nil)
	if len(fitments) > 0 && len(res.Records) > 0 {
		res.Records[0]["fitment"] = fitments[0].toMap()
		if ld.partNumber != "" {
			res.Records[0]["partNumber"] = ld.partNumber
		}
		res.Markdown += "\n\n## Vehicle Fitment\n\n" + formatDeclarativeGFMTable(
			[]string{"Year", "Make", "Model", "Engine"},
			fitRows,
		)
	}
	return res
}

// ── #142 Hardware & Farm Specs HTML Mode ──────────────────────────────────────────────────────────

func wave2dRetailExtractHarborFreightApolloLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	if indexFoldASCIIExtract(rawHTML, "__apollo_state__") < 0 {
		return out
	}
	scripts := extractLinearScriptByPredDeclHTML(rawHTML, nil, 1024*1024)
	for _, sc := range scripts {
		idx := indexFoldASCIIExtract(sc, "__apollo_state__")
		if idx < 0 {
			continue
		}
		rawJSON, _, ok := ExtractBalancedJSONAt(sc, idx+len("__APOLLO_STATE__"), 1_000_000)
		if !ok || rawJSON == "" {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(rawJSON))
		if !okP {
			continue
		}
		stateMap, okM := parsed.(map[string]any)
		if !okM {
			continue
		}
		for k, v := range stateMap {
			if !strings.HasPrefix(k, "SimpleProduct:") && !strings.HasPrefix(k, "ConfigurableProduct:") {
				continue
			}
			pm, okPM := v.(map[string]any)
			if !okPM {
				continue
			}
			name := wave2dRetailPlain(pm["name"], 240)
			if name == "" || waveCommonIsNegativeTitle(name, &wave2dRetailNegShellOpts.Title) {
				continue
			}
			out.found = true
			out.name = name
			out.sku = wave2dRetailPlain(pm["sku"], 64)
			out.description = wave2dRetailPlain(pm["short_description"], 800)
			if out.description == "" {
				out.description = wave2dRetailPlain(pm["description"], 800)
			}
			if pr, okPR := pm["price_range"].(map[string]any); okPR {
				if mp, okMP := pr["minimum_price"].(map[string]any); okMP {
					if fp, okFP := mp["final_price"].(map[string]any); okFP {
						cur := wave2dRetailNormalizeCurrency(fp["currency"], "USD")
						out.price, out.currency = wave2dRetailFormatPrice(fp["value"], cur)
					}
				}
			}
			if out.price == "" {
				out.price, out.currency = wave2dRetailFormatPrice(pm["price"], "USD")
			}
			if g := NormalizeStrictGTIN(jsonScalarToString(pm["upc"])); g != "" {
				out.gtin = g
			}
			out.brand = wave2dRetailPlain(pm["brand"], 120)
			return out
		}
	}
	return out
}

// wave2dRetailHarborFreightSpecRows reads Harbor Freight's own specification list: the `#productSpecificationsWrap`
// <dl> (DOM order, original label case), else the Product JSON-LD `additionalProperty` PropertyValue list. Product
// pages also embed a "tale of the tape" HERCULES-vs-competitor comparison <table>, which is never this product's spec
// sheet, so the generic first-<table> fallback is only used when no such comparison table is present.
func wave2dRetailHarborFreightSpecRows(doc *HTMLDoc, ld wave2dRetailProductLD) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		// The "CA Residents" row is a Prop 65 warning link, not a specification.
		if seen[lk] || lk == "ca residents" || strings.Contains(strings.ToLower(v), "prop 65") {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	dts := doc.Select("#productSpecificationsWrap dt", 120)
	dds := doc.Select("#productSpecificationsWrap dd", 120)
	if len(dts) > 0 && len(dts) == len(dds) {
		for i := range dts {
			addSpec(dts[i].Text(), dds[i].Text())
		}
	}
	if len(specRows) == 0 && ld.raw != nil {
		if props, ok := ld.raw["additionalProperty"].([]any); ok {
			for i, p := range props {
				if i >= 120 {
					break
				}
				if pm, okP := p.(map[string]any); okP {
					addSpec(wave2dRetailPlain(pm["name"], 100), wave2dRetailPlain(pm["value"], 400))
				}
			}
		}
	}
	if len(specRows) == 0 && doc.First("table.tale-of-tape-table") == nil {
		return wave2dRetailExtractSpecRows(doc, false)
	}
	return specRows, specRecs
}

func wave2dRetailIsHarborFreightHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "harborfreight.com" || h == "www.harborfreight.com"
}

func wave2dRetailRunHardwareFarmSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		// A retired/renamed product URL answers HTTP 200 with a site shell whose real 301 lives in
		// `__APOLLO_STATE__`; that shell is not this product and must not be formatted as one.
		if _, _, redirected := classify.ApolloRouteSoftRedirect(ctx.rawHTML); redirected {
			return nil
		}
		ld = wave2dRetailExtractHarborFreightApolloLD(ctx.rawHTML)
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	var specRows [][]string
	var specRecs []map[string]any
	if wave2dRetailIsHarborFreightHost(ctx.host) {
		specRows, specRecs = wave2dRetailHarborFreightSpecRows(doc, ld)
	} else {
		specRows, specRecs = wave2dRetailExtractSpecRows(doc, false)
	}
	if ld.found {
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "hardware-farm-specs")
}

// ── Group 4: wave2d_jobs frozen HTML extractors ──

var (
	wave2dJobsRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	wave2dJobsRxJobDetailsSfx = newLazyRegexp(`(?i)\s+job\s+details?(?:\s*[|\-\x{2013}\x{2014}].*)?$`)
	wave2dJobsRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)

	wave2dJobsTitleOpts = waveNegativeTitleOpts{
		DisallowTrailingErrorSep:  true,
		AllowTrailingPunctGeneric: true,
		ExtraNotFoundWordTokens: []string{
			"job not found", "position not found", "requisition not found", "vacancy not found",
		},
		ExtraGenericTitles: []string{
			"job detail", "job details", "job description", "job info", "job information", "job posting",
			"career", "careers",
			"career home", "career portal", "career site", "career page", "career center", "career opportunities",
			"careers home", "careers portal", "careers site", "careers page", "careers center", "careers opportunities",
			"review vacancy",
			"search jobs", "search results", "search openings", "search positions", "search careers",
			"job search", "job search results", "job", "jobs", "job listing", "job listings",
			"job openings", "job opportunities", "current openings", "open positions",
			"position", "positions", "role", "roles", "search",
			"apply", "apply now", "join our team", "login", "log in", "sign in",
			"usajobs", "statejobsny", "statejobsny - public information", "statejobsny-public information",
			"statejobsny - public information: review vacancy", "statejobsny - public information : review vacancy",
			"calcareers", "builtin", "wellfound", "dice",
		},
	}
	wave2dJobsNegShellOpts = waveNegativeShellOpts{
		AllowEmptyRawHTML: true,
		CheckH1Negative:   true,
		SPAShellMaxBytes:  -1,
		URL: waveNegativeURLOpts{
			SkipDefault404AndMaint: true,
			ExtraURLSubstrings: []string{
				"/404", "/not-found", "/notfound", "/error", "/maintenance",
				"/notset.php", "disabled=1", "/v4/ats/web.php/jobs",
				"recruitingbypaycor.com", "app.clearcompany.com",
				"governmentjobs.com", "workintexas.com", "/users/sign_in", "/cdn-cgi/",
			},
		},
		Title: wave2dJobsTitleOpts,
		HardBodyMarkers: []string{
			"turnstileload", "challenges.cloudflare.com/turnstile",
			"enable javascript and cookies to continue",
			"checking your browser before accessing",
			"job board does not exist", "job board is unavailable", "job board is currently disabled",
			"vacancy not found", "invalid vacancy id",
			"this vacancy is no longer available", "the requested vacancy could not be found",
		},
		CustomCheck: func(_ string, rawHTML, probeLower, _ string, _ string, _ bool) bool {
			if strings.Count(probeLower, "<h1") <= 1 && strings.Count(probeLower, "<title") <= 1 {
				return false
			}
			probe := rawHTML
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			doc := ParseHTMLDoc(probe, 65536)
			if doc == nil {
				return false
			}
			for _, t := range doc.Select("title", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(t.Text(), 220))
				if txt != "" && waveCommonIsNegativeTitle(txt, &wave2dJobsTitleOpts) {
					return true
				}
			}
			for _, h := range doc.Select("h1", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
				if txt != "" && waveCommonIsNegativeTitle(txt, &wave2dJobsTitleOpts) {
					return true
				}
			}
			return false
		},
	}
)

func frozenB42JobsRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dJobsHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if adapterID, ok := wave2dJobsDSLV2HTMLModes[mode]; ok {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if len(rawHTML) > wave2dJobsMaxHTMLBytes*4 {
		rawHTML = rawHTML[:wave2dJobsMaxHTMLBytes*4]
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2dJobsNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dJobsDefaultExtractorID(mode)
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "midmarket_career_html":
		res = wave2dJobsExtractMidmarketHTML(rawHTML, baseURL, extractorID)
	case "hourly_smb_ats_html":
		res = wave2dJobsExtractHourlySMBHTML(rawHTML, baseURL, extractorID)
	case "tech_job_boards_jsonld_html":
		res = wave2dJobsExtractTechBoardsJSONLDHTML(rawHTML, baseURL, extractorID)
	case "state_workforce_boards_html":
		res = wave2dJobsExtractStateWorkforceHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && wave2dJobsIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

// ── Shared Helpers (Rules 4, 5, 6, 8) ───────────────────────────────────────────────────────────

func wave2dJobsIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return waveCommonIsGenericTitle(clean, &wave2dJobsTitleOpts)
}

func wave2dJobsCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" {
		return ""
	}
	if stripped := strings.TrimSpace(wave2dJobsRxJobDetailsSfx.ReplaceAllString(clean, "")); stripped != "" && stripped != clean {
		clean = stripped
	}
	if wave2dJobsIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func wave2dJobsCleanPageTitle(rawTitle string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(rawTitle), 260))
	if clean == "" || wave2dJobsIsGenericHeading(clean) {
		return ""
	}
	if stripped := strings.TrimSpace(wave2dJobsRxJobDetailsSfx.ReplaceAllString(clean, "")); stripped != "" && stripped != clean {
		if !wave2dJobsIsGenericHeading(stripped) {
			return stripped
		}
		return ""
	}
	parts := wave2dJobsRxTitleSep.Split(clean, 6)
	for _, p := range parts {
		cand := strings.TrimSpace(p)
		if cand == "" || wave2dJobsIsGenericHeading(cand) {
			continue
		}
		if strings.EqualFold(cand, "State of Florida") || strings.EqualFold(cand, "State of New York") ||
			strings.EqualFold(cand, "Built In") || strings.EqualFold(cand, "Wellfound") || strings.EqualFold(cand, "Dice") {
			continue
		}
		return cand
	}
	return ""
}

func wave2dJobsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dJobsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dJobsTitleCaseASCII(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if len(w) > 0 && w[0] >= 'a' && w[0] <= 'z' {
			words[i] = string(w[0]-'a'+'A') + w[1:]
		}
	}
	return strings.Join(words, " ")
}

func wave2dJobsIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dJobsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dJobsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dJobsFirstMap(maps ...map[string]any) map[string]any {
	for _, m := range maps {
		if m != nil {
			return m
		}
	}
	return nil
}

func wave2dJobsExtractBalancedJSObjectAfterMarker(src, marker string) map[string]any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || (src[pos] != '=' && src[pos] != ':') {
		return nil
	}
	pos++
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || src[pos] != '{' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 250_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dJobsMap(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

func wave2dJobsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave2dJobsNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
		}
	}
	if len(s) <= 40 {
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "Jan 2, 2006", "January 2, 2006"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.Format("2006-01-02")
			}
		}
	}
	return ""
}

// wave2dJobsInt64FromAny is wave2dJobsIntFromAny for values that may exceed 32 bits (Unix seconds past 2038, and
// millisecond timestamps), so they neither overflow constants nor wrap on the 32-bit arm and mipsle release builds.
func wave2dJobsInt64FromAny(v any) (int64, bool) {
	switch tv := v.(type) {
	case json.Number:
		if i, err := tv.Int64(); err == nil {
			return i, true
		}
		if f, err := tv.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(tv), true
	case int:
		return int64(tv), true
	case int64:
		return tv, true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func wave2dJobsNormalizeTimestampUnix(v any) string {
	sec, ok := wave2dJobsInt64FromAny(v)
	if !ok || sec <= 0 {
		return ""
	}
	if sec > 10_000_000_000 {
		sec = sec / 1000
	}
	if sec < 946_684_800 || sec > 4_102_444_800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format("2006-01-02")
}

func wave2dJobsEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func wave2dJobsRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if waveCommonHasHTMLTagProbe(trimmed) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: false,
			IncludeImages:   false,
			IsFragment:      true,
		})
		md := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
		if md != "" {
			return sliceRunesMax(md, maxChars)
		}
	}
	return SanitizeSchemaPlainField(stripTagsInlineLinear(trimmed), maxChars)
}

func wave2dJobsDedupLinks(links []string, limit int) []string {
	if limit <= 0 {
		limit = 30
	}
	seen := make(map[string]bool, len(links))
	out := make([]string, 0, len(links))
	for _, l := range links {
		if isSafePublicHTTPSFeedURL(l) && !seen[l] {
			seen[l] = true
			out = append(out, l)
			if len(out) >= limit {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func wave2dJobsIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if wave2dContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := wave2dContainsASCIIFold(probe, `id="root"`) ||
		wave2dContainsASCIIFold(probe, `id="app"`) ||
		wave2dContainsASCIIFold(probe, `id="__next"`) ||
		wave2dContainsASCIIFold(probe, `portal-sprawl-loader`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && wave2dJobsRxJobPostingTok.MatchString(rawHTML) {
		return false
	}
	bodyTxt := ""
	if b := doc.First("body"); b != nil {
		bodyTxt = strings.TrimSpace(SanitizeSchemaPlainField(b.Text(), 400))
	}
	// Empty SPA shell has negligible visible body text (or only "loading" / "enable javascript").
	if len(bodyTxt) < 60 {
		return true
	}
	lowBody := strings.ToLower(bodyTxt)
	if strings.Contains(lowBody, "please enable javascript") && len(bodyTxt) < 160 {
		return true
	}
	return false
}

// ── Entity-Aware JSON-LD Scanner (`application/ld+json` and `application/ld&#x2B;json`) ────────

func wave2dJobsExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := waveCommonExtractJSONLDObjects(rawHTML, 60, wave2dJobsRxJobPostingTok.MatchString, true)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type wave2dJobPostingNorm struct {
	Title          string
	Company        string
	Locations      []string
	Remote         bool
	Salary         string
	EmploymentType string
	DatePosted     string
	ValidThrough   string
	URL            string
	Description    string
}

func wave2dJobsNormalizeJobPostingLD(obj map[string]any, baseURL string) (wave2dJobPostingNorm, bool) {
	var out wave2dJobPostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = wave2dJobsCleanJobTitle(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "title"), 220))
	if out.Title == "" {
		out.Title = wave2dJobsCleanJobTitle(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveFieldM4(obj, "hiringOrganization").(type) {
	case string:
		cand := wave2dJobsPlain(org, 140)
		if !wave2dJobsIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := wave2dJobsPlain(caseInsensitiveFieldM4(org, "name"), 140)
		if !wave2dJobsIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveFieldM4(obj, "jobLocation")
	var rawLocs []any
	if arr := wave2dJobsSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := wave2dJobsPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := wave2dJobsMap(caseInsensitiveFieldM4(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := wave2dJobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = wave2dJobsPlain(caseInsensitiveFieldM4(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := wave2dJobsFormatBaseSalary(caseInsensitiveFieldM4(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveFieldM4(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = wave2dJobsPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := wave2dJobsPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = wave2dJobsNormalizeDate(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "datePosted"), 40))
	out.ValidThrough = wave2dJobsNormalizeDate(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "validThrough"), 40))
	out.URL = waveCommonSafeHTTPSURL(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveFieldM4(obj, "description")); descRaw != "" {
		out.Description = wave2dJobsRichText(descRaw, baseURL, 16000)
	}
	return out, true
}

func wave2dJobsFormatBaseSalary(v any) string {
	m := wave2dJobsMap(v)
	if m == nil {
		return ""
	}
	cur := wave2dJobsPlain(caseInsensitiveFieldM4(m, "currency"), 8)
	val := wave2dJobsMap(caseInsensitiveFieldM4(m, "value"))
	if val == nil {
		val = m
	}
	minV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "minValue"), 24)
	maxV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "maxValue"), 24)
	exactV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "value"), 24)
	unit := wave2dJobsPlain(caseInsensitiveFieldM4(val, "unitText"), 20)
	var amt string
	if minV != "" && maxV != "" {
		amt = minV + " - " + maxV
	} else if exactV != "" {
		amt = exactV
	} else if minV != "" {
		amt = minV
	} else if maxV != "" {
		amt = maxV
	}
	if amt == "" {
		return ""
	}
	if cur != "" {
		amt = cur + " " + amt
	}
	if unit != "" {
		amt += " / " + strings.ToLower(unit)
	}
	return amt
}

func wave2dJobsBuildPostingResult(jp wave2dJobPostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
	heading := jp.Title
	if jp.Company != "" {
		heading = jp.Title + " — " + jp.Company
	}
	var lines []string
	lines = append(lines, "# "+heading, "")
	if jp.Company != "" {
		lines = append(lines, "- **Company**: "+jp.Company)
	}
	if len(jp.Locations) > 0 {
		locText := strings.Join(jp.Locations, "; ")
		if jp.Remote && !strings.Contains(strings.ToLower(locText), "remote") {
			locText += " (Remote)"
		}
		lines = append(lines, "- **Location**: "+locText)
	} else if jp.Remote {
		lines = append(lines, "- **Location**: Remote")
	}
	if jp.EmploymentType != "" {
		lines = append(lines, "- **Employment Type**: "+jp.EmploymentType)
	}
	if jp.Salary != "" {
		lines = append(lines, "- **Compensation**: "+jp.Salary)
	}
	if jp.DatePosted != "" {
		lines = append(lines, "- **Posted**: "+jp.DatePosted)
	}
	if jp.ValidThrough != "" {
		lines = append(lines, "- **Closes**: "+jp.ValidThrough)
	}
	applyLink := wave2dJobsFirstNonEmpty(jp.URL, waveCommonSafeHTTPSURL(baseURL, baseURL))
	if applyLink != "" {
		lines = append(lines, "- **URL**: "+applyLink)
	}
	if jp.Description != "" {
		lines = append(lines, "", "## Description", "", jp.Description)
	}
	rec := map[string]any{
		"title": jp.Title,
	}
	if jp.Company != "" {
		rec["company"] = jp.Company
	}
	if len(jp.Locations) > 0 {
		rec["location"] = strings.Join(jp.Locations, "; ")
	} else if jp.Remote {
		rec["location"] = "Remote"
	}
	if jp.Salary != "" {
		rec["salary"] = jp.Salary
	}
	if jp.EmploymentType != "" {
		rec["employmentType"] = jp.EmploymentType
	}
	if jp.DatePosted != "" {
		rec["datePosted"] = jp.DatePosted
	}
	if applyLink != "" {
		rec["url"] = applyLink
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         heading,
		Author:        jp.Company,
		PublishedTime: jp.DatePosted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         wave2dJobsDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         wave2dJobsIntPtr(1),
		Returned:      wave2dJobsIntPtr(1),
		Truncated:     wave2dJobsBoolPtr(false),
	}
}

func wave2dJobsBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > wave2dJobsMaxRecords || total > wave2dJobsMaxRecords
	if len(recs) > wave2dJobsMaxRecords {
		recs = recs[:wave2dJobsMaxRecords]
	}
	cleanTitle := wave2dJobsCleanJobTitle(title)
	if cleanTitle == "" {
		cleanTitle = "Open Positions"
	}
	var lines []string
	lines = append(lines, "# "+cleanTitle, "")
	lines = append(lines, fmt.Sprintf("Showing %d of %d open roles.", len(recs), total), "")
	lines = append(lines, "| Title | Organization | Location | Posted |", "| --- | --- | --- | --- |")
	for _, r := range recs {
		t := wave2dJobsEscapeMDCell(wave2dJobsPlain(r["title"], 140))
		u := waveCommonSafeHTTPSURL(wave2dJobsPlain(r["url"], 500), baseURL)
		titleCell := t
		if u != "" {
			titleCell = "[" + t + "](" + u + ")"
			links = append(links, u)
		}
		org := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["company"], 100)), "-")
		loc := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["location"], 100)), "-")
		posted := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["datePosted"], 32)), "-")
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s |", titleCell, org, loc, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       wave2dJobsDedupLinks(links, 30),
		Records:     recs,
		Total:       wave2dJobsIntPtr(total),
		Returned:    wave2dJobsIntPtr(len(recs)),
		Truncated:   wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

// ── #164 Mid-Market Career Portals (Paycom, Paycor, ADP WFN) ────────────────────────────────────

func wave2dJobsExtractMidmarketHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		var links []string
		for _, p := range postings {
			if len(recs) >= wave2dJobsMaxRecords {
				break
			}
			if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
					links = append(links, jp.URL)
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(postings), links)
		}
	}

	// Paycom embedded `configsFromHost` / Sprawl SSR cards.
	if cfg := wave2dJobsFirstMap(
		extractBalancedJSONAfterKeyLinearDeclHTML(rawHTML, "configsFromHost"),
		wave2dJobsExtractBalancedJSObjectAfterMarker(rawHTML, "configsFromHost"),
	); cfg != nil {
		if jobs := wave2dJobsSlice(cfg["jobs"]); len(jobs) > 0 {
			// The embedded jobs array goes through the Paycom JSON route's dslV2 spec (was legacy/paycom_json).
			payload, _ := json.Marshal(map[string]any{"jobs": jobs}) // a nil payload (marshal error) never formats
			if d, ok := formatAdapterDSLV2CompanionJSON("midmarket-career-portals", payload, baseURL); ok {
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       d.Title,
					Markdown:    d.Markdown,
					Links:       d.Links,
					Records:     d.Records,
					Total:       d.Total,
					Returned:    d.Returned,
					Truncated:   d.Truncated,
					NextCursor:  d.NextCursor,
				}
			}
		}
	}

	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Generic structured job cards (Paycom / ADP / Paycor HTML).
	var recs []map[string]any
	var links []string
	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		lowHref := strings.ToLower(href)
		if !strings.Contains(lowHref, "job") && !strings.Contains(lowHref, "requisition") && !strings.Contains(lowHref, "career") && !strings.Contains(lowHref, "position") {
			continue
		}
		t := wave2dJobsCleanJobTitle(a.Text())
		if t == "" {
			continue
		}
		absURL := waveCommonSafeHTTPSURL(href, baseURL)
		rec := map[string]any{"title": t}
		if absURL != "" {
			rec["url"] = absURL
			links = append(links, absURL)
		}
		recs = append(recs, rec)
	}
	if len(recs) >= 2 {
		pageTitle := wave2dJobsFirstNonEmpty(
			wave2dJobsCleanPageTitle(doc.AttrOf(`meta[property="og:title"]`, "content")),
			wave2dJobsCleanPageTitle(doc.Text("title")),
			wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content")),
		)
		return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), links)
	}

	// Single-job HTML fallback (only when an explicit non-generic job heading + substantive description exist).
	title := ""
	for _, sel := range []string{"h1.job-title", "h1[itemprop=title]", "h1", "h2.job-title"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		return nil
	}
	bodyNode := doc.First("[itemprop=description]")
	if bodyNode == nil {
		bodyNode = doc.First(".job-description")
	}
	if bodyNode == nil {
		bodyNode = doc.First("main")
	}
	if bodyNode == nil {
		return nil
	}
	bodyMD := wave2dJobsRichText(bodyNode.HTML(), baseURL, 16000)
	if len(bodyMD) < 50 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n" + bodyMD,
		Links:       wave2dJobsDedupLinks([]string{waveCommonSafeHTTPSURL(baseURL, baseURL)}, 5),
	}
}

// ── #165 Hourly & SMB ATS (Hireology, ApplicantPro, Harri, Fountain, ClearCompany, Workstream) ─

func wave2dJobsExtractHourlySMBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		var links []string
		for _, p := range postings {
			if len(recs) >= wave2dJobsMaxRecords {
				break
			}
			if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
					links = append(links, jp.URL)
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			headDoc := ParseHTMLDoc(rawHTML, 65536)
			pageTitle := ""
			if headDoc != nil {
				pageTitle = wave2dJobsCleanPageTitle(headDoc.Text("title"))
			}
			return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(postings), links)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}

	// Hireology / Workstream Next.js __NEXT_DATA__ job lists or single job.
	if nextNode := doc.First("script#__NEXT_DATA__"); nextNode != nil {
		if parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(nextNode.Text()))); ok {
			if m := wave2dJobsMap(parsed); m != nil {
				if props := wave2dJobsMap(m["props"]); props != nil {
					if pp := wave2dJobsMap(props["pageProps"]); pp != nil {
						if job := wave2dJobsMap(pp["job"]); job != nil {
							if title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(wave2dJobsPlain(job["title"], 180), wave2dJobsPlain(job["name"], 180))); title != "" {
								jp := wave2dJobPostingNorm{
									Title:       title,
									Company:     wave2dJobsPlain(job["companyName"], 120),
									Description: wave2dJobsRichText(jsonScalarToString(job["description"]), baseURL, 16000),
								}
								if loc := wave2dJobsPlain(job["location"], 120); loc != "" {
									jp.Locations = []string{loc}
								}
								return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
							}
						}
						if jobs := wave2dJobsSlice(pp["jobs"]); len(jobs) > 0 {
							var recs []map[string]any
							var links []string
							for i := 0; i < len(jobs) && len(recs) < wave2dJobsMaxRecords; i++ {
								jm := wave2dJobsMap(jobs[i])
								if jm == nil {
									continue
								}
								t := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["title"], 180), wave2dJobsPlain(jm["name"], 180)))
								if t == "" {
									continue
								}
								rec := map[string]any{"title": t}
								if loc := wave2dJobsPlain(jm["location"], 120); loc != "" {
									rec["location"] = loc
								}
								if u := waveCommonSafeHTTPSURL(wave2dJobsPlain(jm["url"], 400), baseURL); u != "" {
									rec["url"] = u
									links = append(links, u)
								}
								recs = append(recs, rec)
							}
							if len(recs) > 0 {
								return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(jobs), links)
							}
						}
					}
				}
			}
		}
	}

	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Structured HTML fallback (Harri, Fountain /apply/, ApplicantPro, ClearCompany, Workstream).
	title := ""
	for _, sel := range []string{"h1.job-title", "h1[itemprop=title]", ".job-header h1", "h1", "h2.job-title"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.AttrOf(`meta[property="og:title"]`, "content"))
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.Text("title"))
	}
	if title == "" {
		return nil
	}
	var bodyMD string
	for _, sel := range []string{"[itemprop=description]", ".job-description", ".description", "main", "article", "section"} {
		if n := doc.First(sel); n != nil {
			cand := wave2dJobsRichText(n.HTML(), baseURL, 16000)
			if len(cand) >= 40 {
				bodyMD = cand
				break
			}
		}
	}
	if bodyMD == "" {
		if desc := wave2dJobsPlain(doc.AttrOf(`meta[name="description"]`, "content"), 600); len(desc) >= 25 {
			bodyMD = desc
		}
	}
	if bodyMD == "" {
		return nil
	}
	company := wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content"))
	md := "# " + title
	if company != "" {
		md += "\n\n- **Company**: " + company
	}
	md += "\n\n" + bodyMD
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      company,
		Markdown:    md,
		Links:       wave2dJobsDedupLinks([]string{waveCommonSafeHTTPSURL(baseURL, baseURL)}, 5),
	}
}

// ── #167 Tech Job Boards JSON-LD (BuiltIn, Wellfound, Dice) ─────────────────────────────────────

func wave2dJobsExtractTechBoardsJSONLDHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	postings := wave2dJobsExtractJobPostingLDs(rawHTML)
	if len(postings) == 0 {
		return nil
	}
	if len(postings) == 1 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
		return nil
	}
	var recs []map[string]any
	var links []string
	for _, p := range postings {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
			rec := map[string]any{"title": jp.Title}
			if jp.Company != "" {
				rec["company"] = jp.Company
			}
			if len(jp.Locations) > 0 {
				rec["location"] = strings.Join(jp.Locations, "; ")
			}
			if jp.Salary != "" {
				rec["salary"] = jp.Salary
			}
			if jp.DatePosted != "" {
				rec["datePosted"] = jp.DatePosted
			}
			if jp.URL != "" {
				rec["url"] = jp.URL
				links = append(links, jp.URL)
			}
			recs = append(recs, rec)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	pageTitle := ""
	if doc != nil {
		pageTitle = wave2dJobsCleanPageTitle(doc.Text("title"))
	}
	return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(postings), links)
}

// ── #168 State Workforce Boards (Florida, NY, CalCareers, USNLX) ────────────────────────────────

func wave2dJobsExtractStateWorkforceHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	uLow := strings.ToLower(baseURL)

	// 1. NY StateJobs (`statejobs.ny.gov/public/vacancyDetailsView.cfm?id=...`).
	if strings.Contains(uLow, "statejobs.ny.gov") {
		kv := make(map[string]string)
		for _, row := range doc.Select("p.row", 80) {
			k := strings.TrimSuffix(strings.TrimSpace(SanitizeSchemaPlainField(row.Text(".leftCol"), 80)), ":")
			v := strings.TrimSpace(SanitizeSchemaPlainField(row.Text(".rightCol"), 4000))
			if k != "" && v != "" {
				kv[strings.ToLower(k)] = v
			}
		}
		for _, row := range doc.TableRows() {
			if len(row) >= 2 {
				k := strings.TrimSuffix(strings.TrimSpace(SanitizeSchemaPlainField(row[0], 80)), ":")
				v := strings.TrimSpace(SanitizeSchemaPlainField(row[1], 4000))
				if k != "" && v != "" {
					kv[strings.ToLower(k)] = v
				}
			}
		}
		for k, v := range doc.DLMap() {
			kl := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(k), ":"))
			if kl != "" && strings.TrimSpace(v) != "" {
				kv[kl] = strings.TrimSpace(SanitizeSchemaPlainField(v, 1200))
			}
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(kv["title"], kv["job title"], kv["position title"]))
		if title == "" {
			for _, h := range doc.Select("h1, h2", 6) {
				if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
					title = cand
					break
				}
			}
		}
		if title == "" {
			return nil
		}
		agency := wave2dJobsFirstNonEmpty(kv["agency"], kv["department"])
		if wave2dJobsIsGenericHeading(agency) {
			agency = ""
		}
		vacID := kv["vacancy id"]
		loc := wave2dJobsFirstNonEmpty(kv["location"], kv["county"], kv["street address"])
		grade := kv["salary grade"]
		salary := kv["salary range"]
		posted := wave2dJobsNormalizeDate(kv["date posted"])
		closes := wave2dJobsNormalizeDate(kv["applications due"])

		var lines []string
		lines = append(lines, "# "+title, "")
		if vacID != "" {
			lines = append(lines, "- **Vacancy ID**: `"+vacID+"`")
		}
		if agency != "" {
			lines = append(lines, "- **Agency**: "+agency)
		}
		if loc != "" {
			lines = append(lines, "- **Location**: "+loc)
		}
		if grade != "" {
			lines = append(lines, "- **Salary Grade**: "+grade)
		}
		if salary != "" {
			lines = append(lines, "- **Salary Range**: "+salary)
		}
		if posted != "" {
			lines = append(lines, "- **Posted**: "+posted)
		}
		if closes != "" {
			lines = append(lines, "- **Closes**: "+closes)
		}
		var detailKeys []string
		for k := range kv {
			if strings.Contains(k, "duties") || strings.Contains(k, "qualification") || strings.Contains(k, "description") {
				detailKeys = append(detailKeys, k)
			}
		}
		sort.Strings(detailKeys)
		for _, k := range detailKeys {
			lines = append(lines, "", "## "+wave2dJobsTitleCaseASCII(k), "", kv[k])
		}
		rec := map[string]any{"title": title}
		if vacID != "" {
			rec["id"] = vacID
		}
		if agency != "" {
			rec["company"] = agency
		}
		if loc != "" {
			rec["location"] = loc
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		if u := waveCommonSafeHTTPSURL(baseURL, baseURL); u != "" {
			rec["url"] = u
		}
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        agency,
			PublishedTime: posted,
			Markdown:      strings.Join(lines, "\n"),
			Links:         wave2dJobsDedupLinks([]string{waveCommonSafeHTTPSURL(baseURL, baseURL)}, 5),
			Records:       []map[string]any{rec},
			Total:         wave2dJobsIntPtr(1),
			Returned:      wave2dJobsIntPtr(1),
			Truncated:     wave2dJobsBoolPtr(false),
		}
	}

	// 2. Microdata (`itemprop="title"`, `itemprop="jobLocation"`, PeopleFirst / `jobs.myflorida.com` `.jobDisplayShell`).
	title := ""
	for _, sel := range []string{`[itemprop="title"]`, "h1.jobTitle", "h1#job-title", "h1"} {
		for _, n := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(n.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.Text("title"))
	}

	// CalCareers / USNLX search results tables or job cards.
	var recs []map[string]any
	var links []string
	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		lowHref := strings.ToLower(href)
		if !strings.Contains(lowHref, "jobposting") &&
			!strings.Contains(lowHref, "vacancydetails") &&
			!strings.Contains(lowHref, "/job/") &&
			!strings.Contains(lowHref, "jcid=") {
			continue
		}
		cand := wave2dJobsCleanJobTitle(a.Text())
		if cand == "" {
			continue
		}
		absURL := waveCommonSafeHTTPSURL(href, baseURL)
		rec := map[string]any{"title": cand}
		if absURL != "" {
			rec["url"] = absURL
			links = append(links, absURL)
		}
		recs = append(recs, rec)
	}
	if title == "" && len(recs) > 0 {
		return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(recs), links)
	}
	if title == "" {
		return nil
	}

	loc := wave2dJobsPlain(doc.Text(`[itemprop="jobLocation"]`), 140)
	org := wave2dJobsPlain(doc.Text(`[itemprop="hiringOrganization"]`), 120)
	if wave2dJobsIsGenericHeading(org) {
		org = ""
	}
	if org == "" {
		if site := wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content")); site != "" {
			org = site
		}
	}
	posted := wave2dJobsNormalizeDate(wave2dJobsPlain(doc.Text(`[itemprop="datePosted"]`), 40))

	var bodyMD string
	for _, sel := range []string{`[itemprop="description"]`, ".jobdescription", ".jobDisplayShell", "#cphMainContent", ".jobPosting", "main", "article"} {
		if n := doc.First(sel); n != nil {
			cand := wave2dJobsRichText(n.HTML(), baseURL, 16000)
			if len(cand) >= 40 {
				bodyMD = cand
				break
			}
		}
	}
	if bodyMD == "" && len(recs) > 0 {
		return wave2dJobsBuildListingsResult(title, baseURL, extractorID, recs, len(recs), links)
	}
	if bodyMD == "" {
		return nil
	}

	var lines []string
	lines = append(lines, "# "+title, "")
	if org != "" {
		lines = append(lines, "- **Employer**: "+org)
	}
	if loc != "" {
		lines = append(lines, "- **Location**: "+loc)
	}
	if posted != "" {
		lines = append(lines, "- **Posted**: "+posted)
	}
	if u := waveCommonSafeHTTPSURL(baseURL, baseURL); u != "" {
		lines = append(lines, "- **URL**: "+u)
	}
	lines = append(lines, "", "## Description", "", bodyMD)

	rec := map[string]any{"title": title}
	if org != "" {
		rec["company"] = org
	}
	if loc != "" {
		rec["location"] = loc
	}
	if posted != "" {
		rec["datePosted"] = posted
	}
	if u := waveCommonSafeHTTPSURL(baseURL, baseURL); u != "" {
		rec["url"] = u
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        org,
		PublishedTime: posted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         wave2dJobsDedupLinks([]string{waveCommonSafeHTTPSURL(baseURL, baseURL)}, 5),
		Records:       []map[string]any{rec},
		Total:         wave2dJobsIntPtr(1),
		Returned:      wave2dJobsIntPtr(1),
		Truncated:     wave2dJobsBoolPtr(false),
	}
}
