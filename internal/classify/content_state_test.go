package classify

import (
	"strings"
	"testing"
)

func TestClassifyContentStateWave3B1Remediations(t *testing.T) {
	// 1. #212 public-bid-portals: concise (<65w) public BidNet solicitation with header .loginWindow password input stays "active"
	conciseBidNetHTML := `<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/><a href="/login">Login</a></div></header><main><h1>RFP-2026-101 - Snow Plowing</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div><div class="mets-field"><div class="mets-field-label">Closing Date</div><div class="mets-field-body">2026-12-20</div></div><div class="mets-field"><div class="mets-field-label">Location</div><div class="mets-field-body">Denver, CO</div></div></main></body></html>`
	conciseBidNetMD := "# RFP-2026-101 - Snow Plowing\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443657\n- **Closing Date**: 2026-12-20\n- **Location**: Denver, CO\n"
	resBidPublic := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		Title:    "RFP-2026-101 - Snow Plowing",
		RawHTML:  conciseBidNetHTML,
		Markdown: conciseBidNetMD,
	})
	if resBidPublic.State != "active" {
		t.Fatalf("#212 concise public BidNet solicitation got %q (%s), want active", resBidPublic.State, resBidPublic.Reason)
	}

	// Genuinely login-gated BidNet detail (password input in main, or login-gate copy, or no .mets-field) MUST still be login_wall
	gatedBidNetMainPwd := `<!doctype html><html><head><title>Bid Documents</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>RFP-2026-101</h1><form><input type="password" name="docpass"/></form></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		RawHTML:  gatedBidNetMainPwd,
		Markdown: "# RFP-2026-101",
	}); got.State != "login_wall" {
		t.Fatalf("#212 gated bid with main password input got %q, want login_wall", got.State)
	}

	gatedBidNetCopy := `<!doctype html><html><head><title>Bid Documents</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>RFP-2026-101</h1><p>Please sign in to view solicitation attachments and register to download bid documents.</p></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		RawHTML:  gatedBidNetCopy,
		Markdown: "# RFP-2026-101\n\nPlease sign in to view solicitation attachments and register to download bid documents.",
	}); got.State != "login_wall" {
		t.Fatalf("#212 gated bid with sign-in copy got %q, want login_wall", got.State)
	}

	// General site with <header><input type="password"> and <65 words (no .mets-field) MUST NOT be weakened -> login_wall
	genericHeaderLogin := `<!doctype html><html><head><title>Member Portal</title></head><body><header><input type="password" name="pw"/></header><main><h1>Welcome</h1><p>Short portal stub.</p></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://portal.example.org/home",
		RawHTML:  genericHeaderLogin,
		Markdown: "# Welcome\n\nShort portal stub.",
	}); got.State != "login_wall" {
		t.Fatalf("generic header password site got %q, want login_wall", got.State)
	}

	// 2. #208 laserfiche-weblink: STR_ERROR_PAGE_TITLE alone, INDEX_COOKIE_WARNING alone, and ?cr=1 / CookieCheck.aspx >=60w
	lfCases := []struct {
		name string
		url  string
		html string
		md   string
	}{
		{
			name: "STR_ERROR_PAGE_TITLE only",
			url:  "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1",
			html: `<!doctype html><html><head><title>STR_ERROR_PAGE_TITLE</title></head><body><p>Cookies are disabled.</p></body></html>`,
			md:   "Cookies are disabled.",
		},
		{
			name: "INDEX_COOKIE_WARNING only",
			url:  "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1",
			html: `<!doctype html><html><head><title>WebLink</title></head><body><p id="ErrorMsg">INDEX_COOKIE_WARNING</p></body></html>`,
			md:   "INDEX_COOKIE_WARNING",
		},
		{
			name: "cr=1 with >=60 words cookie help text",
			url:  "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1",
			html: `<!doctype html><html><head><title>WebLink Cookie Check</title></head><body><h1>Browser Cookies Required</h1><p>` + strings.Repeat("Please enable browser cookies in your settings and refresh this WebLink session to view repository folders. ", 6) + `</p></body></html>`,
			md:   "# Browser Cookies Required\n\n" + strings.Repeat("Please enable browser cookies in your settings and refresh this WebLink session to view repository folders. ", 6),
		},
		{
			name: "CookieCheck.aspx without document rows",
			url:  "https://records.hawaiicounty.gov/WebLink/CookieCheck.aspx",
			html: `<!doctype html><html><head><title>Cookie Check</title></head><body><p>Checking session cookies.</p></body></html>`,
			md:   "Checking session cookies.",
		},
	}
	for _, tc := range lfCases {
		got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      tc.url,
			FinalURL: tc.url,
			RawHTML:  tc.html,
			Markdown: tc.md,
		})
		if got.State != "empty_shell" {
			t.Fatalf("#208 Laserfiche %s: got %q (%s), want empty_shell", tc.name, got.State, got.Reason)
		}
	}

	// Valid Laserfiche document page MUST stay active
	lfValidHTML := `<!doctype html><html><head><title>Ordinance 26-14 - Laserfiche WebLink</title></head><body><h1>Ordinance 26-14</h1><div id="ocrText"><p>County of Hawaii ordinance amending zoning code sections.</p><a href="/WebLink/DocView.aspx?id=991357&dbid=1">View Document PDF</a></div></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://records.hawaiicounty.gov/WebLink/DocView.aspx?id=991357&dbid=1",
		RawHTML:  lfValidHTML,
		Markdown: "# Ordinance 26-14\n\nCounty of Hawaii ordinance amending zoning code sections.",
	}); got.State != "active" {
		t.Fatalf("#208 valid Laserfiche DocView got %q (%s), want active", got.State, got.Reason)
	}

	// 3. #209 accela-citizen-access: Default.aspx "Message Bar" / aspnetForm shells (short & welcome-copy) -> empty_shell
	accelaShort := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><input name="txtSearch"/></form></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		FinalURL: "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		Title:    "Accela Citizen Access",
		RawHTML:  accelaShort,
		Markdown: "# Message Bar",
	}); got.State != "empty_shell" {
		t.Fatalf("#209 Accela Default.aspx short shell got %q (%s), want empty_shell", got.State, got.Reason)
	}
	accelaWelcomeCopy := strings.Repeat("Welcome to the municipal Accela Citizen Access online permitting portal where residents can search records and inspect applications. ", 5)
	accelaWelcome := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><p>` + accelaWelcomeCopy + `</p><input name="txtSearch"/></form></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		FinalURL: "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		Title:    "Accela Citizen Access",
		RawHTML:  accelaWelcome,
		Markdown: "# Message Bar\n\n" + accelaWelcomeCopy,
	}); got.State != "empty_shell" {
		t.Fatalf("#209 Accela Default.aspx welcome-copy shell got %q (%s), want empty_shell", got.State, got.Reason)
	}

	// Valid Accela CapDetail with permit spans MUST stay active
	accelaValid := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><span id="ctl00_PlaceHolderMain_lblPermitNumber">PMT-3398658</span><span id="ctl00_PlaceHolderMain_lblPermitType">Combination Building Permit</span></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://aca-prod.accela.com/SANDIEGO/Cap/CapDetail.aspx?capID1=REC26",
		Title:    "PMT-3398658 - Combination Building Permit",
		RawHTML:  accelaValid,
		Markdown: "# PMT-3398658 - Combination Building Permit\n\n- **Platform**: Accela Citizen Access (Read-Only)",
	}); got.State != "active" {
		t.Fatalf("#209 valid Accela CapDetail got %q (%s), want active", got.State, got.Reason)
	}

	// 4. #223 canvas-public-courses: SAML/IdP SSO redirect with >110 words of instructions -> login_wall
	longSSOInstructions := strings.Repeat("Use your university single sign-on credentials and multi-factor authentication token to access campus courses and library resources. ", 12)
	samlLongHTML := `<!doctype html><html><head><title>University Web Login</title></head><body><h1>University Web Login</h1><form action="/idp/profile/SAML2/Redirect/SSO" method="post"><input type="hidden" name="SAMLRequest" value="PHNhbWw"/><input type="password" name="j_password"/></form><p>` + longSSOInstructions + `</p></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://canvas.univ.edu/courses/101",
		FinalURL: "https://idp.univ.edu/idp/profile/SAML2/Redirect/SSO",
		Title:    "University Web Login",
		RawHTML:  samlLongHTML,
		Markdown: "# University Web Login\n\n" + longSSOInstructions,
	}); got.State != "login_wall" {
		t.Fatalf("#223 SAML >110 words got %q (%s), want login_wall", got.State, got.Reason)
	}

	// Technical article discussing SAML with Article JSON-LD and no password form MUST stay active
	samlDocsHTML := `<!doctype html><html><head><title>Configuring SAML2 SSO</title><script type="application/ld+json">{"@type":"TechArticle","headline":"Configuring SAML2 SSO"}</script></head><body><h1>Configuring SAML2 SSO</h1><p>` + longSSOInstructions + `</p><pre><code>/idp/profile/SAML2/Redirect/SSO?SAMLRequest=abc</code></pre></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/saml2-guide",
		Title:    "Configuring SAML2 SSO",
		RawHTML:  samlDocsHTML,
		Markdown: "# Configuring SAML2 SSO\n\n" + longSSOInstructions,
	}); got.State != "active" {
		t.Fatalf("SAML tech doc got %q (%s), want active", got.State, got.Reason)
	}

	// 5. Iteration 3 Challenger bypass regressions:
	// 5a. #212 public-bid-portals: header .loginWindow + "sign in to download" (and log in to download / sign in to bid / login required) -> login_wall
	for _, phrase := range []string{
		"Please sign in to download the RFP package.",
		"Please log in to download solicitation files.",
		"Login to download bid package.",
		"You must sign in to bid on this opportunity.",
		"Login required to view attachments.",
	} {
		bidPhraseHTML := `<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>RFP-2026-101 - Snow Plowing</h1><p>` + phrase + `</p><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div></main></body></html>`
		if got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
			FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
			Title:    "RFP-2026-101 - Snow Plowing",
			RawHTML:  bidPhraseHTML,
			Markdown: "# RFP-2026-101 - Snow Plowing\n\n" + phrase + "\n\nReference Number: 0000443657",
		}); got.State != "login_wall" {
			t.Fatalf("#212 BidNet header password + %q got %q (%s), want login_wall", phrase, got.State, got.Reason)
		}
	}

	// 5b. #212 public-bid-portals: <div class="loginWindow"> inside <main> with .mets-field -> login_wall
	bidMainLoginWindow := `<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body><main><h1>RFP-2026-101 - Snow Plowing</h1><div class="loginWindow"><form action="/login"><input type="text" name="user"/><input type="password" name="pwd"/></form></div><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657",
		Title:    "RFP-2026-101 - Snow Plowing",
		RawHTML:  bidMainLoginWindow,
		Markdown: "# RFP-2026-101 - Snow Plowing\n\nReference Number: 0000443657",
	}); got.State != "login_wall" {
		t.Fatalf("#212 BidNet .loginWindow inside <main> got %q (%s), want login_wall", got.State, got.Reason)
	}

	// 5c. #208 laserfiche-weblink: ?cr=1 with empty <div id="MetadataPanel"></div> or whitespace <div id="ocrText"> -> empty_shell
	for _, emptyContainer := range []string{
		`<div id="MetadataPanel"></div>`,
		`<div id="ocrText">   <span>&nbsp;</span>  </div>`,
		`<div class="docText">   </div>`,
	} {
		lfEmptyHTML := `<!doctype html><html><head><title>WebLink</title></head><body><h1>Cookies Required</h1>` + emptyContainer + `<p>` + strings.Repeat("Please enable browser cookies in your settings and refresh this WebLink session to view repository folders. ", 6) + `</p></body></html>`
		if got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1",
			FinalURL: "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1",
			RawHTML:  lfEmptyHTML,
			Markdown: "# Cookies Required\n\n" + strings.Repeat("Please enable browser cookies in your settings and refresh this WebLink session to view repository folders. ", 6),
		}); got.State != "empty_shell" {
			t.Fatalf("#208 Laserfiche ?cr=1 with %s got %q (%s), want empty_shell", emptyContainer, got.State, got.Reason)
		}
	}

	// 5d. #209 accela-citizen-access: Default.aspx with <label for="lblPermitNumber"> / <input id="lblPermitNumber"> -> empty_shell
	accelaLabelHTML := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><label for="lblPermitNumber">Permit Number</label><input id="lblPermitNumber" name="txtSearch"/><span id="ctl00_PlaceHolderMain_lblPermitNumber">&nbsp;</span></form></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		FinalURL: "https://aca-prod.accela.com/SANDIEGO/Default.aspx",
		Title:    "Accela Citizen Access",
		RawHTML:  accelaLabelHTML,
		Markdown: "# Message Bar\n\nPermit Number",
	}); got.State != "empty_shell" {
		t.Fatalf("#209 Accela Default.aspx with <label for=lblPermitNumber> got %q (%s), want empty_shell", got.State, got.Reason)
	}

	// Nested span inside divWorkLocation on valid CapDetail MUST stay active; non-Accela /Default.aspx MUST NOT be flagged as Accela shell
	accelaNestedHTML := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><div id="ctl00_PlaceHolderMain_divWorkLocation"><span>1200 Third Ave, San Diego, CA</span></div></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://aca-prod.accela.com/SANDIEGO/Cap/CapDetail.aspx?capID1=REC26",
		FinalURL: "https://aca-prod.accela.com/SANDIEGO/Cap/CapDetail.aspx?capID1=REC26",
		Title:    "Accela Citizen Access",
		RawHTML:  accelaNestedHTML,
		Markdown: "# CapDetail\n\n1200 Third Ave, San Diego, CA",
	}); got.State != "active" {
		t.Fatalf("#209 Accela CapDetail nested span in divWorkLocation got %q (%s), want active", got.State, got.Reason)
	}
	nonAccelaAspx := `<!doctype html><html><head><title>City Utility Notice</title></head><body><h1>Message Bar</h1><p>Read the latest municipal water service updates and billing schedule notices for residents this quarter.</p></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://utilities.example.gov/Default.aspx",
		FinalURL: "https://utilities.example.gov/Default.aspx",
		Title:    "City Utility Notice",
		RawHTML:  nonAccelaAspx,
		Markdown: "# Message Bar\n\nRead the latest municipal water service updates and billing schedule notices for residents this quarter.",
	}); got.State != "active" {
		t.Fatalf("non-Accela /Default.aspx got %q (%s), want active", got.State, got.Reason)
	}

	// 6. Iteration 4 Challenger regressions: 65-109w (75w) BidNet login walls & post-</main> .loginWindow vs 82w positive BidNet
	summary75w := strings.Repeat("Qualified civil engineering consulting firms provide roadway design, drainage analysis, signal timing, utility coordination, and public outreach support. ", 4)
	for _, tc := range []struct {
		name   string
		phrase string
	}{
		{"75w login required", "Login required to download solicitation attachments."},
		{"75w register to download", "Please register to download the complete RFP package."},
		{"75w must be logged in", "You must be logged in to view bid documents."},
		{"75w login to download", "Login to download bid package and addenda."},
	} {
		bid75wHTML := `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>202686685 - Roadway Improvements</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>` + summary75w + tc.phrase + `</p></main></body></html>`
		bid75wMD := "# 202686685 - Roadway Improvements\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443656\n\n## Details\n\n" + summary75w + tc.phrase
		if got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
			FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
			Title:    "202686685 - Roadway Improvements",
			RawHTML:  bid75wHTML,
			Markdown: bid75wMD,
		}); got.State != "login_wall" {
			t.Fatalf("#212 %s got %q (%s), want login_wall", tc.name, got.State, got.Reason)
		}
	}

	// 75w .loginWindow inside <main> (no gate phrase) -> login_wall
	bid75wMainLogin := `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><main><h1>202686685 - Roadway Improvements</h1><div class="loginWindow"><form action="/login"><input type="text" name="user"/><input type="password" name="pwd"/></form></div><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>` + summary75w + `</p></main></body></html>`
	bid75wMainLoginMD := "# 202686685 - Roadway Improvements\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443656\n\n## Details\n\n" + summary75w
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		Title:    "202686685 - Roadway Improvements",
		RawHTML:  bid75wMainLogin,
		Markdown: bid75wMainLoginMD,
	}); got.State != "login_wall" {
		t.Fatalf("#212 75w .loginWindow inside <main> got %q (%s), want login_wall", got.State, got.Reason)
	}

	// Post-</main> .loginWindow modal (both concise and 75w) -> login_wall
	for _, tc := range []struct {
		name string
		body string
		md   string
	}{
		{
			name: "concise post-</main> .loginWindow",
			body: `<main><h1>RFP-2026-101</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div></main><div class="loginWindow"><form><input type="password" name="pwd"/></form></div>`,
			md:   "# RFP-2026-101\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443656",
		},
		{
			name: "75w post-</main> .loginWindow",
			body: `<main><h1>RFP-2026-101</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>` + summary75w + `</p></main><div class="loginWindow"><form><input type="password" name="pwd"/></form></div>`,
			md:   "# RFP-2026-101\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443656\n\n## Details\n\n" + summary75w,
		},
	} {
		htmlDoc := `<!doctype html><html><head><title>RFP-2026-101</title></head><body>` + tc.body + `</body></html>`
		if got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
			FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
			Title:    "RFP-2026-101",
			RawHTML:  htmlDoc,
			Markdown: tc.md,
		}); got.State != "login_wall" {
			t.Fatalf("#212 %s got %q (%s), want login_wall", tc.name, got.State, got.Reason)
		}
	}

	// Positive controls: 82w BidNet with header .loginWindow AND pre-<main> .loginWindow stay active; 80w generic page with header password stays active
	pos82wHTML := `<!doctype html><html><head><title>202686685 - W. 38th Ave. Multimodal Improvements Design Services</title></head><body><header><div class="loginWindow"><input type="password" name="pwd" /><a href="/login">Login</a></div></header><main><h1>202686685 - W. 38th Ave. Multimodal Improvements Design Services</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><div class="mets-field"><div class="mets-field-label">Closing Date</div><div class="mets-field-body">2026-12-15 14:00 MST</div></div><div class="mets-field"><div class="mets-field-label">Location</div><div class="mets-field-body">Denver, Colorado</div></div><p>The City and County of Denver Department of Transportation and Infrastructure seeks qualified civil engineering consulting firms to provide preliminary and final roadway design, multimodal pedestrian safety engineering, storm drainage analysis, signal timing design, utility coordination, public outreach support, environmental clearance documentation, and construction phase engineering support services along the West 38th Avenue corridor.</p></main></body></html>`
	pos82wMD := "# 202686685 - W. 38th Ave. Multimodal Improvements Design Services\n\n- **Platform**: bidnet\n- **Agency**: City and County of Denver DOTI\n- **Reference Number**: 0000443656\n- **Closing Date**: 2026-12-15 14:00 MST\n- **Location**: Denver, Colorado\n\n## Details\n\nThe City and County of Denver Department of Transportation and Infrastructure seeks qualified civil engineering consulting firms to provide preliminary and final roadway design, multimodal pedestrian safety engineering, storm drainage analysis, signal timing design, utility coordination, public outreach support, environmental clearance documentation, and construction phase engineering support services along the West 38th Avenue corridor."
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		Title:    "202686685 - W. 38th Ave. Multimodal Improvements Design Services",
		RawHTML:  pos82wHTML,
		Markdown: pos82wMD,
	}); got.State != "active" {
		t.Fatalf("#212 82w positive BidNet solicitation got %q (%s), want active", got.State, got.Reason)
	}
	preMainBidHTML := `<!doctype html><html><head><title>RFP-2026-101</title></head><body><div class="loginWindow"><input type="password" name="pwd" /></div><main><h1>RFP-2026-101</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>` + summary75w + `</p></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		FinalURL: "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656",
		Title:    "RFP-2026-101",
		RawHTML:  preMainBidHTML,
		Markdown: "# RFP-2026-101\n\n- **Platform**: bidnet\n- **Reference Number**: 0000443656\n\n## Details\n\n" + summary75w,
	}); got.State != "active" {
		t.Fatalf("#212 pre-<main> .loginWindow positive BidNet got %q (%s), want active", got.State, got.Reason)
	}
	generic80wHTML := `<!doctype html><html><head><title>City Transit Update</title></head><body><header><form><input type="password" name="pw"/></form></header><main><h1>City Transit Update</h1><p>` + summary75w + `</p></main></body></html>`
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://transit.example.gov/updates/1",
		FinalURL: "https://transit.example.gov/updates/1",
		Title:    "City Transit Update",
		RawHTML:  generic80wHTML,
		Markdown: "# City Transit Update\n\n" + summary75w,
	}); got.State != "active" {
		t.Fatalf("generic 80w header-only password page got %q (%s), want active", got.State, got.Reason)
	}
}
