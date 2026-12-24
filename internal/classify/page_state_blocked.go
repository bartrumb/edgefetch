package classify

import (
	"strconv"
	"strings"
)

// maintenanceNotice needs both a present-tense maintenance notice about the site itself and a phrase that asks the reader
// to come back, so that articles about maintenance stay active.
func (p *page) maintenanceNotice() *ContentStateResult {
	if p.is2xx() && p.words < 250 {
		scan := p.title + "\n" + capStringBytesUTF8(p.prose, 8_000)
		if p.words < 40 && p.visibleHTML != "" {
			visibleText := plainTextOf(p.visibleHTML, 64_000)
			if countWordsFromText(visibleText) < 250 {
				scan += "\n" + visibleText
			}
		}
		if reMaintenanceStatus.MatchString(scan) && reMaintenanceRetry.MatchString(scan) && !p.hasRichSchema() {
			return pageState("temporarily_unavailable", "HTTP 2xx response is a temporary maintenance / unavailable notice; retry later.", 0.85)
		}
	}
	return nil
}

// browserCheck recognises proof-of-work pages that solve themselves in a browser.
func (p *page) browserCheck() *ContentStateResult {
	if (p.is2xx() || p.status == 403 || p.status == 429 || p.status == 445) && p.rawHTML != "" && p.words < 120 && !p.hasRichSchema() {
		if m := detectBrowserCheckPage(p.rawHTML, p.title, max(p.words, p.visibleWords())); m != nil {
			return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" response is a browser proof-of-work verification challenge.", 0.92)
		}
	}
	return nil
}

// cloudflareInterstitial recognises a Cloudflare challenge served with HTTP 2xx.
func (p *page) cloudflareInterstitial() *ContentStateResult {
	if p.is2xx() && p.rawHTML != "" && p.words < 40 &&
		reCloudflareTitleFull.MatchString(strings.TrimSpace(p.title)) && !p.hasRichSchema() {
		lowCF := strings.ToLower(stripWafDropBlocksLinear(capStringBytesUTF8(p.rawHTML, 65_536), false, false))
		if containsAny(lowCF,
			"enable javascript and cookies to continue", "challenges.cloudflare.com/turnstile", "cf-turnstile",
			"_cf_chl_opt", "challenge-platform", "checking your browser") {
			return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" response is a Cloudflare challenge interstitial.", 0.92)
		}
	}
	return nil
}

// softBlock recognises WAF and gateway block pages served with HTTP 2xx.
func (p *page) softBlock() *ContentStateResult {
	if p.is2xx() && p.rawHTML != "" && p.words < 80 && !p.hasRichSchema() {
		lowF5 := strings.ToLower(stripWafDropBlocksLinear(capStringBytesUTF8(p.rawHTML, 65_536), false, false))
		if strings.Contains(lowF5, "the requested url was rejected") &&
			strings.Contains(lowF5, "your support id is") {
			return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" response is an F5 BIG-IP ASM WAF block page.", 0.92)
		}
		if p.words < 40 && p.visibleWords() < 40 {
			lowBlockTitle := strings.ToLower(strings.TrimSpace(p.title))
			if lowBlockTitle == "blocked" ||
				strings.HasPrefix(lowBlockTitle, "warning: blocked") ||
				lowBlockTitle == "forbidden" ||
				strings.HasPrefix(lowBlockTitle, "forbidden - ") ||
				strings.HasPrefix(lowBlockTitle, "403 forbidden") ||
				lowBlockTitle == "access denied" ||
				strings.HasPrefix(lowBlockTitle, "access denied - ") ||
				strings.HasPrefix(lowBlockTitle, "access denied |") ||
				strings.HasPrefix(lowBlockTitle, "request blocked") {
				return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" response is a soft-block / access-denied page.", 0.90)
			}
		}
		if p.words < 25 && p.visibleWords() < 25 {
			lowVisibleCS := strings.ToLower(p.visibleHTML)
			if (strings.Contains(lowF5, "missing authentication token") || strings.Contains(lowVisibleCS, "missing authentication token") || strings.Contains(strings.ToLower(p.prose), "missing authentication token")) &&
				!strings.Contains(lowF5, "<article") &&
				!strings.Contains(lowF5, "<table") {
				return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" thin response is a Missing Authentication Token gateway error shell.", 0.90)
			}
		}
	}
	return nil
}

// blockedStatus explains a short page served with HTTP 402, 403, 406, 429 or 503.
func (p *page) blockedStatus() *ContentStateResult {
	if (p.status == 503 || p.status == 402 || p.status == 403 || p.status == 406 || p.status == 429) && p.rawHTML != "" && p.words < 120 && !p.hasRichSchema() {
		if (p.status == 403 || p.status == 429) && p.hasChallengeMarker() {
			return pageState("temporarily_unavailable", "HTTP "+strconv.Itoa(p.status)+" response is a WAF / anti-bot challenge interstitial.", 0.92)
		}
		if p.status == 406 && p.words < 40 {
			return pageState("temporarily_unavailable", "HTTP 406 Not Acceptable response without page content.", 0.90)
		}
		if p.status == 429 && p.words < 40 {
			return pageState("temporarily_unavailable", "HTTP 429 rate-limit or anti-bot challenge response without page content.", 0.90)
		}
		scan := p.title + "\n" + capStringBytesUTF8(p.prose, 8_000)
		if p.words < 40 && p.visibleHTML != "" {
			visibleText := plainTextOf(p.visibleHTML, 64_000)
			if countWordsFromText(visibleText) < 120 {
				scan += "\n" + visibleText
			}
		}
		if p.status == 503 && (reMaintenanceStatus.MatchString(scan) || reMaintenance503Markers.MatchString(scan)) {
			return pageState("temporarily_unavailable", "HTTP 503 response is a maintenance / service-unavailable notice.", 0.90)
		}
		if p.status == 402 && reAccessRestricted402.MatchString(scan) {
			return pageState("temporarily_unavailable", "HTTP 402 response is an access-restricted / payment-required notice.", 0.90)
		}
		if p.status == 403 {
			lowScan := strings.ToLower(scan)
			if containsAny(lowScan, "403", "forbidden", "access denied", "access restricted") {
				return pageState("temporarily_unavailable", "HTTP 403 response is a forbidden / access-denied block page.", 0.90)
			}
		}
	}
	return nil
}

// hasChallengeMarker reports whether the markup or the title belongs to a known anti-bot challenge.
func (p *page) hasChallengeMarker() bool {
	lowChallengeRaw := strings.ToLower(stripWafDropBlocksLinear(p.boundedHTML(), false, false))
	return containsAny(lowChallengeRaw,
		"_cf_chl_opt", "challenge-platform", "cf-turnstile",
		"challenges.cloudflare.com/turnstile", "window.kpsdk", "kp_uidz",
		"_incapsula_resource", "x-amzn-waf-action") ||
		reCloudflareTitleFull.MatchString(strings.TrimSpace(p.title))
}

// ssoLogin recognises single sign-on and court-records login pages, whatever their length.
func (p *page) ssoLogin() *ContentStateResult {
	if (p.status < 400 || p.status == 401) && p.rawHTML != "" && isSamlLoginWithPassword(p.finalURL, p.rawHTML, p.visibleHTML) {
		return pageState("login_wall", "SAML/IdP SSO login page with password authentication form.", 0.92)
	}
	if (p.status < 400 || p.status == 401) && isPacerLoginWall(p.finalURL, p.rawHTML, p.prose, p.title, p.words) {
		return pageState("login_wall", "PACER / PCL portal authentication wall.", 0.92)
	}
	return nil
}

// loginGate recognises a thin page that asks the reader to sign in.
func (p *page) loginGate() *ContentStateResult {
	if p.words < 110 {
		if p.rawHTML != "" && isProtectedWPJSONShell(p.rawHTML) {
			return pageState("login_wall", "WordPress REST post is password-protected with empty rendered content.", 0.90)
		}
		hasPasswordInput := hasPasswordInputLinear(p.visibleHTML)
		if hasPasswordInput && isPublicBidHeaderOnlyPassword(p.visibleHTML) {
			hasPasswordInput = false
		}
		trimmedTitle := strings.TrimSpace(p.title)
		hasLoginGateHeading := trimmedTitle != "" && reLoginGateHeading.MatchString(trimmedTitle)
		loginProse := p.prose
		if len(loginProse) > 4096 {
			loginProse = capStringBytesUTF8(loginProse, 4096)
		}
		hasLoginGateCopy := reLoginGateCopy.MatchString(p.title + "\n" + loginProse)
		if !hasLoginGateCopy && hasPasswordInput && p.visibleHTML != "" {
			visLoginText := plainTextOf(p.visibleHTML, 32_768)
			hasLoginGateCopy = reLoginGateCopy.MatchString(visLoginText)
		}
		hasBodyOrModalPassword := hasPasswordInput && (p.words < 65 || hasLoginGateHeading || (hasNonHeaderPasswordInput(p.visibleHTML) && (indexFoldASCII(p.visibleHTML, "mets-field") >= 0 || hasDivWithClassSubstr(p.visibleHTML, "loginwindow"))))
		if hasLoginGateCopy || hasBodyOrModalPassword ||
			(hasLoginGateHeading && p.words < 20 && (p.visibleHTML == "" || p.visibleWords() < 25) && !p.hasRichSchema()) {
			return pageState("login_wall", "Content is gated behind an authentication / sign-in wall.", 0.90)
		}
	}
	return nil
}

// loginOnlyGadget recognises a Wild Apricot page that holds nothing but the login gadget.
func (p *page) loginOnlyGadget() *ContentStateResult {
	if (p.status < 400 || p.status == 401) && p.rawHTML != "" && p.words < 40 &&
		!p.hasRichSchema() &&
		isWildApricotLoginOnlyShell(p.rawHTML) {
		return pageState("login_wall", "Wild Apricot login-only gadget shell without public member or event content.", 0.90)
	}
	return nil
}

// emptyForbidden recognises HTTP 403 without page content.
func (p *page) emptyForbidden() *ContentStateResult {
	if p.status == 403 && p.words < 40 &&
		!p.hasRichSchema() &&
		(p.visibleHTML == "" || p.visibleWords() < 40) {
		return pageState("temporarily_unavailable", "HTTP 403 response has an empty or WAF-only body without page content.", 0.90)
	}
	return nil
}
