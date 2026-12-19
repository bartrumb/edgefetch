package classify

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// emptyResponse recognises an unfollowed redirect and an empty body.
func (p *page) emptyResponse() *ContentStateResult {
	if p.status >= 300 && p.status < 400 && p.status != 304 {
		return pageState("empty_shell", "HTTP "+strconv.Itoa(p.status)+" unresolved redirect response.", 0.90)
	}
	if p.is2xx() && p.status != 204 && p.words == 0 && strings.TrimSpace(p.rawHTML) == "" && strings.TrimSpace(p.title) == "" {
		return pageState("empty_shell", "HTTP 2xx response has an empty body.", 0.90)
	}
	return nil
}

// emptyFeed recognises feeds and JSON results without entries.
func (p *page) emptyFeed() *ContentStateResult {
	if (p.is2xx() || p.status == 404 || p.status == 410) && p.rawHTML != "" {
		if (p.words < 120 && (isEmptyJSONResponseShellCSGo(p.rawHTML) || isEmptyXMLFeedShellCSGo(p.rawHTML))) || isEmptySDNListShellCSGo(p.rawHTML) {
			return pageState("empty_shell", "HTTP 2xx feed/JSON response has an empty result set / empty object shell.", 0.90)
		}
		if p.words < 80 && !strings.Contains(p.prose, "| API Key |") && strings.Contains(strings.ToLower(p.finalURL), "apis.guru/v2/list.json") {
			trimmedPrefix := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.rawHTML), "\uFEFF"))
			if strings.HasPrefix(trimmedPrefix, "{") {
				var completeObj any
				if err := json.Unmarshal([]byte(trimmedPrefix), &completeObj); err != nil {
					return pageState("empty_shell", "Truncated APIs.guru list.json prefix contains 0 complete API entries.", 0.90)
				}
			}
		}
	}
	return nil
}

// emptyLookup recognises lookups that matched nothing.
func (p *page) emptyLookup() *ContentStateResult {
	if p.is2xx() && p.words < 10 {
		trimmedRaw := strings.TrimSpace(p.rawHTML)
		if trimmedRaw == "" {
			trimmedRaw = strings.TrimSpace(p.prose)
		}
		if trimmedRaw != "" &&
			strings.HasPrefix(trimmedRaw, "error=") &&
			!strings.HasPrefix(trimmedRaw, "error=0\n") &&
			!strings.HasPrefix(trimmedRaw, "error=0\r") &&
			trimmedRaw != "error=0" &&
			!strings.Contains(trimmedRaw, "<") {
			return pageState("empty_shell", "OpenGTINdb query returned a non-zero error status without product data.", 0.90)
		}
	}
	if p.is2xx() && p.words < 80 {
		if strings.Contains(p.prose, "No matching KEV entry found for ") {
			return pageState("empty_shell", "CISA KEV CVE filter matched 0 catalog entries.", 0.90)
		}
		if strings.Contains(p.prose, "No complete API entries fit within the bounded prefix.") {
			return pageState("empty_shell", "Truncated APIs.guru list.json prefix contains 0 complete API entries.", 0.90)
		}
	}
	return nil
}

// emptyPortal recognises portal templates (Laserfiche, Accela, Narvar) served without their data.
func (p *page) emptyPortal() *ContentStateResult {
	if p.is2xx() && p.rawHTML != "" {
		if isLaserficheEmptyShellCSGo(p.finalURL, p.rawHTML) {
			return pageState("empty_shell", "Laserfiche WebLink cookie-check / ?cr=1 error shell without substantive document rows.", 0.90)
		}
		if isAccelaEmptyShellCSGo(p.finalURL, p.rawHTML, p.title) {
			return pageState("empty_shell", "Accela Citizen Access Default.aspx / Message Bar shell without permit data.", 0.90)
		}
	}
	if p.is2xx() && p.words < 200 && p.rawHTML != "" &&
		indexFoldASCIICSGo(p.boundedHTML(), "fallback_tracking_number") >= 0 &&
		indexFoldASCIICSGo(p.boundedHTML(), "narvar") >= 0 {
		lowCleanNarvar := strings.ToLower(p.visibleHTML)
		if strings.Contains(lowCleanNarvar, "fallback_tracking_number") &&
			strings.Contains(lowCleanNarvar, "your delivery status is temporarily unavailable") {
			return pageState("empty_shell", "Unhydrated Narvar tracking template shell (fallback_tracking_number without tracking payload).", 0.90)
		}
	}
	return nil
}

// securityTxtWithoutContact recognises a security.txt without the Contact line that RFC 9116 requires.
func (p *page) securityTxtWithoutContact() *ContentStateResult {
	if p.is2xx() {
		if secU, err := url.Parse(strings.TrimSpace(p.finalURL)); err == nil &&
			strings.HasSuffix(strings.ToLower(secU.Path), "/security.txt") {
			secBody := p.rawHTML
			if secBody == "" {
				secBody = p.markdown
			}
			if secBody != "" &&
				!strings.Contains(strings.ToLower(secBody), "<html") &&
				!hasSecurityTxtContactCSGo(secBody) {
				return pageState("empty_shell", "RFC 9116 security.txt response lacks any required Contact: directive.", 0.90)
			}
		}
	}
	return nil
}

// emptyAngularRoot recognises an Angular page whose <app-root> was never filled.
func (p *page) emptyAngularRoot() *ContentStateResult {
	if p.is2xx() && p.words < 250 && p.rawHTML != "" &&
		indexFoldASCIICSGo(capStringBytesUTF8CSGo(p.rawHTML, 262_144), "<app-root") >= 0 {
		if !p.hasRichSchema() {
			visApp := p.visibleHTML
			if visApp == "" {
				visApp = stripVisibleHTMLDropBlocksLinearCSGo(capStringBytesUTF8CSGo(p.rawHTML, 262_144))
			}
			lowVisApp := strings.ToLower(visApp)
			hasArtOrTableApp := strings.Contains(lowVisApp, "<article") || strings.Contains(lowVisApp, "<table")
			if !hasArtOrTableApp && indexFoldASCIICSGo(visApp, "<app-root") >= 0 && !hasNonEmptyH1CSGo(visApp) && reEmptyAppRootCSGo.MatchString(capStringBytesUTF8CSGo(visApp, 262_144)) {
				return pageState("empty_shell", "Unhydrated Angular <app-root></app-root> CSR shell without rendered content.", 0.88)
			}
		}
	}
	return nil
}

// emptyLayout recognises React, Knockout and AngularJS layouts served before their script ran.
func (p *page) emptyLayout() *ContentStateResult {
	if p.is2xx() && p.words < 110 && p.rawHTML != "" {
		if !p.hasRichSchema() {
			lowClean110 := strings.ToLower(p.visibleHTML)
			hasArtOrTable := strings.Contains(lowClean110, "<article") || strings.Contains(lowClean110, "<table")
			hasH1 := p.hasH1()
			headSample64 := capStringBytesUTF8CSGo(p.rawHTML, 65_536)
			if p.words < 80 && !hasArtOrTable && !hasH1 && strings.Contains(headSample64, "<!-- layout: page-react.html -->") {
				return pageState("empty_shell", "Unhydrated React layout shell (page-react.html) without heading or article content.", 0.88)
			}
			if indexFoldASCIICSGo(p.visibleHTML, "item-listing-container") >= 0 &&
				reEmptyItemListingContainerCSGo.MatchString(capStringBytesUTF8CSGo(p.visibleHTML, 262_144)) &&
				(indexFoldASCIICSGo(p.boundedHTML(), "ko.hoganTemplateEngine") >= 0 ||
					strings.Contains(lowClean110, "there are no items matching the current filter")) {
				return pageState("empty_shell", "Unhydrated Cision KnockoutJS listing shell (#item-listing-container empty).", 0.88)
			}
			headSample8 := capStringBytesUTF8CSGo(p.rawHTML, 8_192)
			if p.words < 40 && (indexFoldASCIICSGo(headSample8, `data-ng-app="app.main"`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `data-ng-app='app.main'`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `ng-app="app.main"`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `ng-app='app.main'`) >= 0) {
				nonNavVis := stripBalancedTagBlocksCSGo(stripBalancedTagBlocksCSGo(p.visibleHTML, "header"), "nav")
				if (countWordsFromHTMLCSGo(nonNavVis) < 25 && !hasH1) ||
					strings.Contains(lowClean110, "welcome to portal home") ||
					strings.Contains(lowClean110, "{{vm.") {
					return pageState("empty_shell", "Unhydrated AngularJS (app.main) SPA shell.", 0.88)
				}
			}
		}
	}
	return nil
}

// iframeShell recognises a thin page whose content sits in an external or widget <iframe>.
func (p *page) iframeShell() *ContentStateResult {
	if !p.is2xx() || p.words >= 50 || p.rawHTML == "" {
		return nil
	}
	iframeShell, isIcims := scanIframesInternalCSGo(p.rawHTML, p.finalURL, true)
	if iframeShell.HasExternalIframe {
		skipIframeEmptyShell := false
		if !isIcims {
			if p.hasRichSchema() && (p.words >= 15 || p.visibleWords() >= 25) {
				skipIframeEmptyShell = true
			} else if isMediaOnlyIframeHostsCSGo(iframeShell.WidgetHosts) && (p.words >= 15 || p.visibleWords() >= 35 || p.hasH1()) {
				skipIframeEmptyShell = true
			} else if p.words >= 20 && p.visibleWords() >= 80 && p.hasH1() && !hasATSWidgetHostCSGo(iframeShell.WidgetHosts, iframeShell.IframeSrcs) {
				skipIframeEmptyShell = true
			}
		}
		if !skipIframeEmptyShell {
			reason := "Unrendered HTML shell (< 50 words) wrapping an external or widget <iframe>."
			if isIcims {
				reason = "Unrendered iCIMS ATS iframe shell (#icims_content_iframe) with < 50 words of outer chrome."
			}
			return pageState("empty_shell", reason, 0.88)
		}
	}
	return nil
}

// auraShell recognises a Salesforce Aura loading or error screen.
func (p *page) auraShell() *ContentStateResult {
	if !p.is2xx() || p.words >= 40 || p.rawHTML == "" {
		return nil
	}
	if indexFoldASCIICSGo(p.rawHTML, "aura") >= 0 || indexFoldASCIICSGo(p.rawHTML, "siteforce:communityapp") >= 0 {
		lowRawSF := p.lowerHTML()
		lowCleanVisibleSF := strings.ToLower(p.visibleHTML)
		isAuraErrorOrLoad := (strings.Contains(lowCleanVisibleSF, "sorry to interrupt") && strings.Contains(lowCleanVisibleSF, "css error")) ||
			(strings.Contains(lowRawSF, "auraloadingbox") && strings.Contains(lowRawSF, "auraerrormask"))
		isAuraPlatform := containsAny(lowRawSF, "siteforce:communityapp", "aura_prod.js", "auraerrormask", "auraloadingbox")
		hasHydratedSF := containsAny(lowRawSF, "forcecommunityrichtext", "lightning-formatted-rich-text", `"techarticle"`) ||
			p.hasRichSchema()
		if isAuraErrorOrLoad && isAuraPlatform && !hasHydratedSF && p.visibleWords() < 40 {
			return pageState("empty_shell", "Unhydrated Salesforce Aura CSR loading/error shell without article content.", 0.90)
		}
	}
	return nil
}

// routeTrackingShell checks the title first: lower-casing the whole document is only worth it for such a page.
func (p *page) routeTrackingShell() *ContentStateResult {
	if p.is2xx() && p.rawHTML != "" && p.words < 30 && strings.EqualFold(strings.TrimSpace(p.title), "Route Tracking") {
		lowRawRoute := p.lowerHTML()
		if (strings.Contains(lowRawRoute, `id="root"`) || strings.Contains(lowRawRoute, `id='root'`)) &&
			!strings.Contains(lowRawRoute, "trackingnumber") &&
			!strings.Contains(lowRawRoute, "tracking_number") &&
			!strings.Contains(lowRawRoute, "checkpoints") &&
			!strings.Contains(lowRawRoute, "trackingstatus") &&
			!strings.Contains(lowRawRoute, "deliverystatus") &&
			!strings.Contains(lowRawRoute, "ordernumber") &&
			!strings.Contains(lowRawRoute, "order_number") &&
			!strings.Contains(lowRawRoute, "courierslug") &&
			p.visibleWords() < 30 {
			return pageState("empty_shell", "Unrendered Route Tracking CSR shell without hydrated tracking or order payload.", 0.90)
		}
	}
	return nil
}

// thinChallenge recognises vendor challenge markers on a page with almost no text.
func (p *page) thinChallenge() *ContentStateResult {
	if !p.isThinHTML() {
		return nil
	}
	lowRaw := p.lowerHTML()
	if p.words == 0 && strings.Contains(lowRaw, "_incapsula_resource") &&
		(strings.Contains(lowRaw, "incapsula incident id") || p.visibleWords() == 0) {
		return pageState("temporarily_unavailable", "Imperva/Incapsula challenge interstitial.", 0.90)
	}
	if p.words == 0 && (strings.Contains(lowRaw, "challenges.cloudflare.com/turnstile") ||
		(strings.Contains(lowRaw, "cf-turnstile") && strings.Contains(strings.ToLower(p.title), "just a moment")) ||
		(strings.Contains(lowRaw, "_cf_chl_opt") && strings.Contains(lowRaw, "challenge-platform"))) {
		return pageState("temporarily_unavailable", "Cloudflare Turnstile challenge interstitial.", 0.90)
	}
	if p.words == 0 && (strings.Contains(lowRaw, "window.kpsdk") || strings.Contains(lowRaw, "kp_uidz")) {
		return pageState("temporarily_unavailable", "Kasada anti-bot challenge interstitial.", 0.90)
	}
	if p.visibleWords() <= 5 && strings.Contains(lowRaw, "x-amzn-waf-action") {
		return pageState("temporarily_unavailable", "AWS WAF challenge interstitial.", 0.90)
	}
	return nil
}

// emptyAppContainer recognises the empty container that a client-side framework fills after load.
func (p *page) emptyAppContainer() *ContentStateResult {
	if !p.isThinHTML() {
		return nil
	}
	if p.words < 15 && !p.hasRichSchema() && isEmptyMainDataBasepathShellCSGo(p.boundedHTML()) {
		return pageState("empty_shell", "Unrendered SPA container (#main[data-basepath]) with empty inner content.", 0.88)
	}
	if p.visibleWords() < 15 && p.hasAppMarker() {
		return pageState("empty_shell", "Unrendered SPA HTML shell with < 15 visible words.", 0.88)
	}
	return nil
}

// hasAppMarker reports whether the markup holds a mount point or a prerender hint of a client-side framework.
func (p *page) hasAppMarker() bool {
	lowRaw := p.lowerHTML()
	spaIDs := spaShellIDsCSGo(lowRaw)
	hasMetaFrag := (strings.Contains(lowRaw, `name="fragment"`) || strings.Contains(lowRaw, `name='fragment'`)) &&
		(strings.Contains(lowRaw, `content="!"`) || strings.Contains(lowRaw, `content='!'`))
	hasNotPrerender := strings.Contains(lowRaw, "isnotprerender=!1")
	return spaIDs&(spaIDRoot|spaIDApp|spaIDSiteContainer|spaIDRecapp|spaIDPortalSprawlLoader|spaIDNext|spaIDNuxt) != 0 ||
		(spaIDs&spaIDMain != 0 && (strings.Contains(lowRaw, `<div id="main"></div>`) || strings.Contains(lowRaw, `<div id='main'></div>`))) ||
		(spaIDs&spaIDApplication != 0 && (strings.Contains(lowRaw, `<div id="application"></div>`) || strings.Contains(lowRaw, `<div id='application'></div>`))) ||
		(strings.Contains(lowRaw, "application") && reEmptyDivAppIDCSGo.MatchString(capStringBytesUTF8CSGo(lowRaw, 65_536))) ||
		(strings.TrimSpace(p.title) == "" && spaIDs&spaIDCrPortalTitle != 0) ||
		(spaIDs&spaIDMount00 != 0 && !p.hasRichSchema()) ||
		(strings.Contains(lowRaw, "parselaunchparams") && strings.Contains(lowRaw, "loading_container") && !p.hasRichSchema()) ||
		(strings.Contains(lowRaw, `<app-root`) && (reEmptyAppRootCSGo.MatchString(capStringBytesUTF8CSGo(p.visibleHTML, 262_144)) || !p.hasH1())) ||
		containsAny(lowRaw,
			`<hts-root`, `<ui-view`, `<ng-view`,
			`<div class="layout"></div>`, `<div class='layout'></div>`) ||
		((strings.Contains(lowRaw, `class="layout"`) || strings.Contains(lowRaw, `class='layout'`)) && strings.Contains(lowRaw, `<script`)) ||
		(strings.Contains(lowRaw, `<noscript`) && strings.Contains(lowRaw, `javascript`)) ||
		((hasMetaFrag || hasNotPrerender) && !p.hasRichSchema() && !strings.Contains(lowRaw, "<table") && !strings.Contains(lowRaw, "<article")) ||
		isChamberMasterEmptyMnContentCSGo(p.boundedHTML())
}

// scriptRedirect recognises a page whose only content is a script that sends the browser elsewhere.
func (p *page) scriptRedirect() *ContentStateResult {
	if !p.isThinHTML() {
		return nil
	}
	lowRaw := p.lowerHTML()
	if p.words < 10 &&
		p.visibleWords() < 10 &&
		!p.hasRichSchema() &&
		!p.hasH1() &&
		!strings.Contains(lowRaw, "<article") &&
		!strings.Contains(lowRaw, "<table") &&
		strings.Contains(lowRaw, "<script") {
		// reJSRedirectShellCSGo requires the literal "location"; the fold-insensitive probe skips the submatch engine on
		// script-heavy shells with no redirect (adversarial unclosed <script> floods otherwise scan all 32 KiB).
		jsWindow := capStringBytesUTF8CSGo(p.rawHTML, 32_768)
		if jm := matchJSRedirectShellCSGo(jsWindow); len(jm) >= 3 {
			target := strings.ToLower(strings.TrimSpace(jm[1] + jm[2]))
			if containsAny(target, "login", "signin", "sign-in", "sso", "auth") {
				return pageState("login_wall", "JavaScript redirect shell targeting a login/authentication endpoint.", 0.90)
			}
			return pageState("empty_shell", "JavaScript redirect HTML shell without server-rendered content.", 0.88)
		}
	}
	return nil
}

// placeholderTitle recognises a bare portal heading such as "Careers" or "Loading...".
func (p *page) placeholderTitle() *ContentStateResult {
	if !p.isThinHTML() {
		return nil
	}
	lowTitleShell := strings.ToLower(strings.TrimSpace(p.title))
	if (lowTitleShell == "job details" || lowTitleShell == "careers" || lowTitleShell == "job posting" || lowTitleShell == "loading" || lowTitleShell == "loading...") &&
		p.words < 5 &&
		p.visibleWords() <= 6 && !p.hasRichSchema() {
		return pageState("empty_shell", "Generic unrendered ATS/portal shell heading with <= 6 visible words and no structured data.", 0.88)
	}
	return nil
}

// blankSearchForm recognises a search form that was never submitted.
func (p *page) blankSearchForm() *ContentStateResult {
	if !p.isThinHTML() {
		return nil
	}
	lowRaw := p.lowerHTML()
	lowTitleShell := strings.ToLower(strings.TrimSpace(p.title))
	if p.words < 5 &&
		p.visibleWords() <= 6 &&
		!p.hasRichSchema() &&
		strings.Contains(lowRaw, "<form") &&
		!strings.Contains(lowRaw, "<table") &&
		!strings.Contains(lowRaw, "<article") &&
		(strings.Contains(lowRaw, "genericsearch.cfm") || strings.Contains(lowTitleShell, "search")) {
		return pageState("empty_shell", "Empty unsubmitted search form shell with <= 6 visible words and no results.", 0.88)
	}
	return nil
}
