package main

import (
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// adapterFixtureEvalInput describes a single live-manifest evaluation request (zero network I/O, fixtures only).
type adapterFixtureEvalInput struct {
	ManifestJSON string `json:"manifestJson,omitempty"`
	ManifestYAML string `json:"manifestYaml,omitempty"`
	URL          string `json:"url"`
	FinalURL     string `json:"finalUrl,omitempty"`
	Status       int    `json:"status,omitempty"`
	ContentType  string `json:"contentType,omitempty"`
	Body         string `json:"body"`
	CurrentMD    string `json:"currentMd,omitempty"`
	// OnlyMainContent asks for the document a default scrape returns, with the page's own text below a thin card.
	// Fixture checks leave it unset and compare the adapter's own output.
	OnlyMainContent   bool   `json:"onlyMainContent,omitempty"`
	Mode              string `json:"mode,omitempty"` // "", "auto", "twin", "html"
	AllowPageKeyTwins *bool  `json:"allowPageKeyTwins,omitempty"`
}

// adapterFixtureTwinInfo reports pre-fetch twin route resolution metadata for an evaluated URL.
type adapterFixtureTwinInfo struct {
	ID                   string            `json:"id"`
	AdapterID            string            `json:"adapterId"`
	FetchURL             string            `json:"fetchUrl"`
	Kind                 string            `json:"kind"`
	Accept               string            `json:"accept"`
	Method               string            `json:"method,omitempty"`
	Headers              map[string]string `json:"headers,omitempty"`
	CompanionURL         string            `json:"companionUrl,omitempty"`
	RequiresPageKeyOptIn bool              `json:"requiresPageKeyOptIn,omitempty"`
	AuthMode             string            `json:"authMode,omitempty"`
}

// adapterFixtureEvalOutput is the unified JSON response from evalAdapterFixture (shared by adapter:dev and the browser WASM playground).
type adapterFixtureEvalOutput struct {
	OK                 bool                             `json:"ok"`
	ValidationError    string                           `json:"validationError,omitempty"`
	AdapterID          string                           `json:"adapterId,omitempty"`
	Extracted          bool                             `json:"extracted"`
	MatchedRoute       string                           `json:"matchedRoute,omitempty"` // "twin", "html", or ""
	ExtractorID        string                           `json:"extractorId,omitempty"`
	TwinMatched        bool                             `json:"twinMatched"`
	Twin               *adapterFixtureTwinInfo          `json:"twin,omitempty"`
	HTMLRouteMatch     bool                             `json:"htmlRouteMatch"`
	RedirectTrusted    *bool                            `json:"redirectTrusted,omitempty"`
	Doc                *extract.DeclarativeFormattedDoc `json:"doc,omitempty"`
	ContentState       string                           `json:"contentState,omitempty"`
	AdapterDiagnostics []extract.AdapterDiagnostic      `json:"adapterDiagnostics,omitempty"`
}

func matchesManifestDomainPattern(host, rawPat string) bool {
	pat := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawPat)), ".")
	if pat == "" {
		return false
	}
	if !strings.Contains(pat, "*") {
		return host == pat
	}
	return extract.MatchesApprovedWildcard(pat, host)
}

func firstNonWsByte(s string) byte {
	trimmed := strings.TrimLeft(strings.TrimPrefix(s, "\ufeff"), " \t\r\n\v\f")
	if len(trimmed) == 0 {
		return 0
	}
	return trimmed[0]
}

func manifestHasMatchingHTMLRoute(m *extract.DeclarativeAdapterManifest, rawURL string) bool {
	if m == nil || len(m.HTMLRoutes) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	domainOK := m.UniversalEngine
	for _, dp := range m.Domains {
		if matchesManifestDomainPattern(host, dp) {
			domainOK = true
			break
		}
	}
	if !domainOK {
		return false
	}
	for _, hr := range m.HTMLRoutes {
		if _, ok := extract.MatchDeclarativeRouteURL(hr.Match, trimmed); ok {
			return true
		}
	}
	return false
}

func validateTwinRedirectForLiveManifest(m *extract.DeclarativeAdapterManifest, twinID, initialFetchURL, finalURL string) bool {
	trusted, errPage := extract.ValidateTwinRedirectFull(twinID, initialFetchURL, finalURL, "")
	if errPage {
		return false
	}
	if trusted {
		return true
	}
	if m == nil || m.UniversalEngine || len(m.Domains) == 0 {
		return false
	}
	finalParsed, err := url.Parse(strings.TrimSpace(finalURL))
	if err != nil || strings.ToLower(finalParsed.Scheme) != "https" || finalParsed.User != nil {
		return false
	}
	if port := finalParsed.Port(); port != "" && port != "443" {
		return false
	}
	finalHost := strings.TrimSuffix(strings.ToLower(finalParsed.Hostname()), ".")
	if !extract.IsSafeDeclarativeTwinURL("https://"+finalHost+"/") ||
		extract.IsPublicOrPrivateSuffix(finalHost) ||
		extract.HasPrivateSharedHostingSuffix(finalHost) {
		return false
	}
	for _, d := range m.Domains {
		if strings.Contains(d, "*") {
			return false
		}
	}
	for _, d := range m.Domains {
		if matchesManifestDomainPattern(finalHost, d) {
			return true
		}
	}
	return false
}

func postFetchToFormattedDoc(res *extract.DeclarativePostFetchResult) *extract.DeclarativeFormattedDoc {
	if res == nil {
		return nil
	}
	return &extract.DeclarativeFormattedDoc{
		Title:         res.Title,
		Description:   res.Description,
		Author:        res.Author,
		PublishedTime: res.PublishedTime,
		Markdown:      res.Markdown,
		Links:         res.Links,
		Records:       res.Records,
		Total:         res.Total,
		Returned:      res.Returned,
		Truncated:     res.Truncated,
		NextCursor:    res.NextCursor,
	}
}

func evalAdapterFixture(in adapterFixtureEvalInput, htmlToMD func(frag, base string) (string, []string)) adapterFixtureEvalOutput {
	var m *extract.DeclarativeAdapterManifest
	var err error
	if strings.TrimSpace(in.ManifestJSON) != "" {
		m, err = extract.ParseDeclarativeManifest([]byte(in.ManifestJSON))
	} else if strings.TrimSpace(in.ManifestYAML) != "" {
		m, err = extract.ParseDeclarativeYAMLManifest([]byte(in.ManifestYAML))
	} else {
		return adapterFixtureEvalOutput{OK: false, ValidationError: "missing manifestJson or manifestYaml"}
	}
	if err == nil {
		err = extract.CheckApprovedWildcardDomains(m)
	}
	if err != nil {
		return adapterFixtureEvalOutput{OK: false, ValidationError: err.Error()}
	}

	reqURL := strings.TrimSpace(in.URL)
	finalURL := strings.TrimSpace(in.FinalURL)
	if finalURL == "" {
		finalURL = reqURL
	}
	status := in.Status
	if status == 0 {
		status = 200
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	opts := extract.DeclarativeResolveOptions{AllowPageKeyTwins: in.AllowPageKeyTwins}

	out := adapterFixtureEvalOutput{
		OK:        true,
		AdapterID: m.ID,
	}

	tm, twinMatched := extract.ResolveTwinOnValidatedManifestWithOptions(m, reqURL, opts)
	if twinMatched && tm != nil {
		out.TwinMatched = true
		out.Twin = &adapterFixtureTwinInfo{
			ID:                   tm.ID,
			AdapterID:            tm.AdapterID,
			FetchURL:             tm.FetchURL,
			Kind:                 string(tm.Kind),
			Accept:               tm.RawAccept(),
			Method:               tm.Method,
			Headers:              tm.Headers,
			CompanionURL:         tm.CompanionURL,
			RequiresPageKeyOptIn: tm.RequiresPageKeyOptIn,
			AuthMode:             tm.AuthMode,
		}
	}

	htmlEvalURL := reqURL
	if mode == "html" && finalURL != "" {
		htmlEvalURL = finalURL
	}
	out.HTMLRouteMatch = manifestHasMatchingHTMLRoute(m, htmlEvalURL)

	if in.FinalURL != "" && finalURL != reqURL {
		initFetch := reqURL
		twinID := m.ID
		if tm != nil {
			initFetch = tm.FetchURL
			twinID = tm.ID
		}
		trusted := validateTwinRedirectForLiveManifest(m, twinID, initFetch, finalURL)
		out.RedirectTrusted = &trusted
	}

	ctLower := strings.ToLower(strings.TrimSpace(in.ContentType))
	isExplicitHTMLCT := strings.HasPrefix(ctLower, "text/html") || strings.HasPrefix(ctLower, "application/xhtml")
	firstByte := firstNonWsByte(in.Body)
	looksLikeHTMLBody := firstByte == '<' &&
		!strings.HasPrefix(ctLower, "application/xml") &&
		!strings.HasPrefix(ctLower, "text/xml") &&
		!strings.HasPrefix(ctLower, "application/rss") &&
		!strings.HasPrefix(ctLower, "application/atom")

	runTwin := func() bool {
		if !twinMatched || tm == nil {
			return false
		}
		doc, ok := extract.FormatTwinOnValidatedManifestWithOptions(m, reqURL, in.Body, reqURL, opts)
		if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return false
		}
		out.Extracted = true
		out.MatchedRoute = "twin"
		out.ExtractorID = tm.ID
		out.Doc = doc
		return true
	}

	runHTML := func() bool {
		if len(m.HTMLRoutes) == 0 {
			return false
		}
		if firstByte == '{' || firstByte == '[' {
			return false
		}
		res, ok := extract.ExtractHTMLOnValidatedManifest(m, in.Body, htmlEvalURL, in.CurrentMD, htmlToMD)
		if !ok || res == nil || strings.TrimSpace(res.Markdown) == "" {
			return false
		}
		out.Extracted = true
		out.MatchedRoute = "html"
		out.ExtractorID = res.ExtractorID
		doc := postFetchToFormattedDoc(res)
		if doc != nil {
			// The page's Markdown is the caller's when it sent one, and is otherwise read from the body as a scrape does.
			hasPageMD := strings.TrimSpace(in.CurrentMD) != ""
			doc.Markdown = extract.SiteMarkdownWithPageText(doc.Markdown, in.OnlyMainContent || hasPageMD, m.CompleteOutput, func() string {
				if hasPageMD {
					return in.CurrentMD
				}
				return extract.MainContentMarkdown(in.Body, htmlEvalURL)
			})
		}
		out.Doc = doc
		return true
	}

	switch mode {
	case "twin":
		_ = runTwin()
	case "html":
		_ = runHTML()
	default:
		preferHTML := len(m.HTMLRoutes) > 0 && (!twinMatched || ((isExplicitHTMLCT || looksLikeHTMLBody) && tm != nil && tm.Kind == classify.KindJSON))
		if preferHTML {
			if !runHTML() && twinMatched {
				_ = runTwin()
			}
		} else {
			if !runTwin() && len(m.HTMLRoutes) > 0 {
				_ = runHTML()
			}
		}
	}

	if status >= 200 && status < 300 {
		docMD := ""
		docTitle := ""
		if out.Doc != nil {
			docMD = out.Doc.Markdown
			docTitle = out.Doc.Title
		}
		cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
			Status:   status,
			URL:      reqURL,
			FinalURL: finalURL,
			Title:    docTitle,
			Markdown: docMD,
			RawHTML:  in.Body,
		})
		out.ContentState = cs.State
	}

	return out
}
