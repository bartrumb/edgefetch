package classify

import (
	"html"
	"net/url"
	"strconv"
	"strings"
)

// page is one response under classification. Every check reads the same few derived views of it, and each scan can cost a
// pass over two megabytes, so the costly ones run once, on first use.
type page struct {
	status   int
	rawHTML  string
	markdown string
	finalURL string
	title    string

	prose            string // markdown without code fences and leaked script blocks
	words            int    // word count of prose, at most 350
	visibleHTML      string // rawHTML without script, style and similar blocks; computed lazily via ensureVisibleHTML
	visibleHTMLReady bool

	lowered          string
	richSchema       answer
	visibleH1        answer
	visibleWordCount int // -1 until counted
}

// answer caches a yes/no question; the zero value means that nobody asked yet.
type answer uint8

const (
	unasked answer = iota
	no
	yes
)

func (a *answer) ask(question func(string) bool, text string) bool {
	if *a == unasked {
		*a = no
		if question(text) {
			*a = yes
		}
	}
	return *a == yes
}

// pageState is the verdict of one check.
func pageState(state, reason string, confidence float64) *ContentStateResult {
	return &ContentStateResult{State: state, Reason: reason, Confidence: confidence}
}

// readText derives the prose, its word count and, for a short page, the visible HTML and a missing title.
func (p *page) readText() {
	withoutFences := stripMarkdownFencesOnly(capStringBytesUTF8(p.markdown, maxHTMLScanChars))
	if strings.Contains(withoutFences, "</") {
		withoutFences = reProseLeakBlocks.ReplaceAllString(withoutFences, " ")
	}
	p.prose = strings.TrimSpace(withoutFences)
	p.words = countWordsUpToFromText(p.prose, 350)
	if p.rawHTML == "" {
		return
	}
	titleSource := ""
	if p.words < 110 {
		titleSource = p.ensureVisibleHTML()
	} else {
		titleSource = capStringBytesUTF8(p.rawHTML, 32_768)
	}
	if strings.TrimSpace(p.title) == "" && titleSource != "" {
		p.title = extractRawTitle(titleSource)
	}
}

func (p *page) is2xx() bool { return p.status >= 200 && p.status < 300 }

// isThinHTML reports a successful HTML response with almost no prose, where only the markup can tell a shell from a page.
func (p *page) isThinHTML() bool { return p.is2xx() && p.words < 20 && p.rawHTML != "" }

func (p *page) boundedHTML() string { return capStringBytesUTF8(p.rawHTML, maxHTMLScanChars) }

func (p *page) lowerHTML() string {
	if p.lowered == "" {
		p.lowered = strings.ToLower(p.boundedHTML())
	}
	return p.lowered
}

// hasRichSchema reports Article, Product or JobPosting class JSON-LD: such a page holds real content.
func (p *page) hasRichSchema() bool {
	return p.richSchema.ask(hasRichSchemaJSONLD, p.boundedHTML())
}

func (p *page) ensureVisibleHTML() string {
	if !p.visibleHTMLReady {
		p.visibleHTMLReady = true
		if p.rawHTML != "" {
			p.visibleHTML = stripVisibleHTMLDropBlocksLinear(p.boundedHTML())
		}
	}
	return p.visibleHTML
}

func (p *page) hasH1() bool { return p.visibleH1.ask(hasNonEmptyH1, p.ensureVisibleHTML()) }

func (p *page) visibleWords() int {
	if p.visibleWordCount < 0 {
		p.visibleWordCount = countWordsFromHTML(p.ensureVisibleHTML())
	}
	return p.visibleWordCount
}

// plainTextOf returns the text of the first maxBytes of an HTML fragment.
func plainTextOf(fragment string, maxBytes int) string {
	return html.UnescapeString(stripTagsQuoteAware(fragment, maxBytes))
}

func containsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// textChecks run in order and the first verdict wins. A closed job or a missing page is named before a block page, a
// block page before a login wall, and any of them before an empty shell.
var textChecks = []func(*page) *ContentStateResult{
	(*page).closedPosting,
	(*page).notFoundTitle,
	(*page).apiErrorEnvelope,
	(*page).notFoundBody,
	(*page).maintenanceNotice,
	(*page).browserCheck,
	(*page).cloudflareInterstitial,
	(*page).softBlock,
	(*page).blockedStatus,
	(*page).ssoLogin,
	(*page).loginGate,
	(*page).loginOnlyGadget,
	(*page).emptyForbidden,
	(*page).emptyResponse,
	(*page).emptyFeed,
	(*page).emptyLookup,
	(*page).emptyPortal,
	(*page).securityTxtWithoutContact,
	(*page).emptyAngularRoot,
	(*page).emptyLayout,
	(*page).iframeShell,
	(*page).auraShell,
	(*page).routeTrackingShell,
	(*page).thinChallenge,
	(*page).emptyAppContainer,
	(*page).scriptRedirect,
	(*page).placeholderTitle,
	(*page).blankSearchForm,
}

// IsPage reports whether an answer with this content state is the page itself, which is worth indexing.
func IsPage(state string) bool {
	return state != "soft_404" && state != "login_wall" && state != "temporarily_unavailable"
}

// ClassifyContentState classifies a response into `"active"`, `"closed_posting"`, `"soft_404"`, `"temporarily_unavailable"`,
// `"login_wall"`, or `"empty_shell"`
// while applying word-count and structural vetoes so technical articles discussing HTTP 404 or authentication stay `"active"`.
func ClassifyContentState(status int, rawHTML, markdown, finalURL, title string) ContentStateResult {
	if status == 0 {
		status = 200
	}
	p := &page{status: status, rawHTML: rawHTML, markdown: markdown, finalURL: finalURL, title: title, visibleWordCount: -1}
	// The URL and the route state answer without a scan of the text.
	if found := p.deadEndURL(); found != nil {
		return *found
	}
	if found := p.clientRouteRedirect(); found != nil {
		return *found
	}
	p.readText()
	for _, check := range textChecks {
		if found := check(p); found != nil {
			return *found
		}
	}
	return ContentStateResult{State: "active", Confidence: 1.0}
}

// deadEndURL recognises final URLs that a site only serves in place of the requested page.
func (p *page) deadEndURL() *ContentStateResult {
	if strings.TrimSpace(p.finalURL) == "" {
		return nil
	}
	finU, err := url.Parse(strings.TrimSpace(p.finalURL))
	if err != nil {
		return nil
	}
	finHost := strings.ToLower(finU.Hostname())
	isGhFinHost := finHost == "boards.greenhouse.io" ||
		finHost == "job-boards.greenhouse.io" ||
		finHost == "eu-boards.greenhouse.io" ||
		finHost == "job-boards.eu.greenhouse.io"
	if isGhFinHost && finU.Query().Get("error") == "true" {
		return pageState("closed_posting", "Greenhouse redirected closed posting to ?error=true.", 0.98)
	}
	if strings.HasSuffix(strings.ToLower(finU.Path), "/notset.php") && finU.Query().Get("disabled") == "1" {
		return pageState("closed_posting", "ApplicantPro job board is disabled (notset.php?disabled=1).", 0.96)
	}
	if (finHost == "strava.com" || finHost == "www.strava.com") &&
		strings.EqualFold(strings.TrimRight(finU.Path, "/"), "/register/free") {
		return pageState("login_wall", "Strava /register/free is an authentication/registration redirect shell.", 0.95)
	}
	if (finHost == "typeform.com" || finHost == "www.typeform.com") &&
		strings.EqualFold(strings.TrimRight(finU.Path, "/"), "/explore") &&
		strings.Contains(strings.ToLower(finU.RawQuery), "typeform-incorrecturl") {
		return pageState("soft_404", "Typeform /explore?typeform-incorrectURL is a soft-404 redirect shell.", 0.95)
	}
	lowPath := strings.ToLower(finU.Path)
	if strings.Contains(lowPath, "/page-not-found-sub") && !p.hasRichSchema() {
		return pageState("soft_404", "AppFolio /page-not-found-sub redirect target is a soft-404 page.", 0.95)
	}
	if strings.HasSuffix(strings.TrimRight(lowPath, "/"), "/sys/login") && !p.hasRichSchema() {
		return pageState("login_wall", "Wild Apricot /sys/login authentication wall.", 0.92)
	}
	return p.parcelSearchShell(finU)
}

// parcelSearchShell recognises Tyler iasWorld property-search pages that carry no parcel rows.
func (p *page) parcelSearchShell(finU *url.URL) *ContentStateResult {
	lowPath := strings.ToLower(finU.Path)
	if !strings.Contains(lowPath, "/datalet.aspx") && !strings.Contains(lowPath, "/commonsearch.aspx") {
		return nil
	}
	lowRawShell := strings.ToLower(p.rawHTML)
	if strings.Contains(lowPath, "/datalet.aspx") &&
		strings.EqualFold(finU.Query().Get("UseSearch"), "no") &&
		!strings.Contains(lowRawShell, "dataletdata") &&
		countWordsFromText(p.markdown) < 50 {
		return pageState("empty_shell", "Tyler iasWorld Datalet.aspx?UseSearch=no shell without parcel rows.", 0.90)
	}
	if strings.Contains(lowPath, "/commonsearch.aspx") &&
		(strings.Contains(lowRawShell, "iasworld") || strings.Contains(lowRawShell, "frmsearch")) &&
		!strings.Contains(lowRawShell, "dataletdata") &&
		countWordsFromText(p.markdown) < 50 &&
		countWordsFromHTML(p.rawHTML) < 40 {
		return pageState("empty_shell", "Tyler iasWorld commonsearch.aspx search form shell without parcel rows.", 0.90)
	}
	return nil
}

// clientRouteRedirect recognises an Apollo / Magento PWA Studio shell: HTTP 200 site chrome whose `__APOLLO_STATE__`
// route entity carries a 3xx `redirect_code` to a different product URL. A page that still carries its own Product or
// Article JSON-LD is real content.
func (p *page) clientRouteRedirect() *ContentStateResult {
	if p.is2xx() && p.rawHTML != "" {
		if from, to, ok := ApolloRouteSoftRedirect(p.rawHTML); ok && !p.hasRichSchema() {
			target := to
			if finU, err := url.Parse(strings.TrimSpace(p.finalURL)); err == nil && finU.Host != "" && finU.Scheme != "" {
				target = finU.Scheme + "://" + finU.Host + to
			}
			return pageState("soft_404", "Client-side route redirect shell: "+from+" now redirects to "+target+" (no page content served at the requested URL).", 0.93)
		}
	}
	return nil
}

// closedPosting recognises a job posting that is closed or expired, in the prose or, without prose, in the visible HTML.
func (p *page) closedPosting() *ContentStateResult {
	topSlice := p.title + "\n" + capStringBytesUTF8(p.prose, 900)
	if p.words < 350 && reClosedPosting.MatchString(topSlice) {
		return pageState("closed_posting", "Page indicates the job posting is closed or no longer accepting applications.", 0.92)
	}
	if p.words == 0 && p.visibleHTML != "" && !p.hasRichSchema() {
		visibleClosed := strings.TrimSpace(plainTextOf(p.visibleHTML, 32_768))
		if countWordsFromText(visibleClosed) < 120 && reClosedPosting.MatchString(p.title+"\n"+visibleClosed) {
			return pageState("closed_posting", "Page indicates the job posting or job board is closed or disabled.", 0.92)
		}
	}
	return nil
}

// notFoundTitle accepts an unambiguous 404 <title> at any length: site navigation alone can exceed 120 words.
func (p *page) notFoundTitle() *ContentStateResult {
	if p.is2xx() || p.status == 404 || p.status == 410 {
		trimmedTitle := strings.TrimSpace(p.title)
		if trimmedTitle != "" && (reUnambiguousErrorTitle.MatchString(trimmedTitle) || strings.EqualFold(trimmedTitle, "Page not found | AppFolio")) {
			return pageState("soft_404", "HTTP "+strconv.Itoa(p.status)+" response has an unambiguous 404/Not Found <title>.", 0.91)
		}
	}
	return nil
}

// apiErrorEnvelope recognises a JSON or XML error object without data.
func (p *page) apiErrorEnvelope() *ContentStateResult {
	if (p.is2xx() || p.status == 400 || p.status == 401 || p.status == 403 || p.status == 404 || p.status == 410 || (p.status >= 500 && p.status <= 599)) && p.words < 120 {
		if p.rawHTML != "" && (isAPIErrorJSONShell(p.rawHTML) || isXMLShortErrorShell(p.rawHTML) || isStatusIOErrorJSONBody(p.rawHTML)) {
			errState := "soft_404"
			if p.status >= 500 || p.status == 403 {
				errState = "temporarily_unavailable"
			}
			return pageState(errState, "HTTP "+strconv.Itoa(p.status)+" API response contains an error envelope without data.", 0.90)
		}
	}
	return nil
}

// notFoundBody recognises a short page whose heading or text says that the page does not exist.
func (p *page) notFoundBody() *ContentStateResult {
	if (p.is2xx() || p.status == 404 || p.status == 410) && p.words < 120 {
		h1Text := ""
		if m := reSoft404H1.FindStringSubmatch(p.prose); len(m) == 2 {
			h1Text = m[1]
		}
		headingText := strings.TrimSpace(p.title + " " + h1Text)
		isNotFoundHeading := headingText != "" && (reNotFoundHeading.MatchString(headingText) || ((p.status == 404 || p.status == 410) && reNotFound404StatusHeading.MatchString(headingText)))
		isNotFoundBody := p.prose != "" && (reNotFoundBody.MatchString(p.prose) || reForumStatusSoft404.MatchString(p.prose) || isStatusIOErrorJSONBody(p.prose))
		if !isNotFoundBody && p.words < 40 && p.visibleHTML != "" && !p.hasRichSchema() {
			visibleWindow := capStringBytesUTF8(stripVisibleSoft404Noise(p.visibleHTML), 98_304)
			visibleBody := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAware(visibleWindow, 98_304)))
			if countWordsFromText(visibleBody) < 60 &&
				(reNotFoundBody.MatchString(visibleBody) ||
					reForumStatusSoft404.MatchString(visibleBody) ||
					isStatusIOErrorJSONBody(p.visibleHTML) ||
					isAPIErrorJSONShell(p.rawHTML) ||
					isXMLShortErrorShell(p.rawHTML) ||
					(countWordsFromText(visibleBody) < 20 &&
						reMetaErrorPageDesc.MatchString(capStringBytesUTF8(p.visibleHTML, 16_384)) &&
						reGenericErrorHeading.MatchString(visibleBody)) ||
					(countWordsFromText(visibleBody) < 30 &&
						strings.EqualFold(strings.TrimSpace(p.title), "Application Error") &&
						(strings.Contains(strings.ToLower(visibleBody), "system error") ||
							strings.Contains(strings.ToLower(visibleBody), "unexpected error")))) {
				isNotFoundBody = true
			}
		}
		if isNotFoundHeading || (p.words < 60 && isNotFoundBody) {
			return pageState("soft_404", "HTTP 200 response contains a Page Not Found (soft-404) body.", 0.90)
		}
	}
	return nil
}
