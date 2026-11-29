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

func TestClassifyContentStateWave3B2NegativeShells(t *testing.T) {
	// 1. Anubis PoW: encoded apostrophe &#39; / &#x27; + id="anubis_version" / id="anubis_challenge" / /.within.website/x/xess/
	anubisRaw := `<!doctype html><html><head><title>Making sure you&#39;re not a bot!</title><link rel="stylesheet" href="/.within.website/x/xess/xess.min.css"><script id="anubis_version" type="application/json">"v1.27.0"</script><script id="anubis_challenge" type="application/json">{"challenge":"abc"}</script></head><body><p>Making sure you&#39;re not a bot!</p></body></html>`
	if wm := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 445, RawHTML: anubisRaw}); wm == nil || wm.Category != "challenge" {
		t.Fatalf("Anubis PoW encoded &#39; WAF check got %+v, want challenge", wm)
	}
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 445, URL: "https://gehirneimer.de/", RawHTML: anubisRaw, Markdown: ""}); cs.State != "temporarily_unavailable" {
		t.Fatalf("Anubis PoW 445 ContentState got %q (%s), want temporarily_unavailable", cs.State, cs.Reason)
	}
	anubisHex := `<!doctype html><html><head><title>Making sure you&#x27;re not a bot!</title><script id="anubis_challenge" type="application/json">{}</script></head><body><p>Making sure you&#x27;re not a bot!</p></body></html>`
	if wm := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 200, RawHTML: anubisHex}); wm == nil || wm.Category != "challenge" {
		t.Fatalf("Anubis PoW &#x27; 200 WAF check got %+v, want challenge", wm)
	}

	// 2. CSR SPA shells: <meta name="fragment" content="!"> / isNotPrerender=!1 + thin body, and Route Tracking 1KB shell
	athlinksShell := `<!doctype html><html lang="en"><head><meta name="fragment" content="!"/><title>Athlinks</title><script>isNotPrerender=!1</script></head><body><div id="mount"></div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: "https://www.athlinks.com/event/382820", RawHTML: athlinksShell, Markdown: ""}); cs.State != "empty_shell" {
		t.Fatalf("Athlinks CSR meta fragment shell got %q (%s), want empty_shell", cs.State, cs.Reason)
	}
	routeShell := `<!doctype html><html><head><title>Route Tracking</title><script defer src="https://tracking.route.com/static/js/main.js"></script></head><body><noscript>You need to enable JavaScript to run this app.</noscript><div id="root"></div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: "https://tracking.route.com/", Title: "Route Tracking", RawHTML: routeShell, Markdown: ""}); cs.State != "empty_shell" {
		t.Fatalf("Route Tracking 1KB empty CSR shell got %q (%s), want empty_shell", cs.State, cs.Reason)
	}

	// 3. AppFolio /page-not-found-sub soft 404 (both redirect and title)
	appFolio404HTML := `<!doctype html><html><head><title>Page not found | AppFolio</title></head><body><h1>Page not found</h1><p>The page you requested could not be found.</p></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://lapmg.appfolio.com/listings/detail/missing",
		FinalURL: "https://www.appfolio.com/page-not-found-sub",
		RawHTML:  appFolio404HTML,
		Markdown: "Page not found",
	}); cs.State != "soft_404" {
		t.Fatalf("AppFolio /page-not-found-sub got %q (%s), want soft_404", cs.State, cs.Reason)
	}

	// 4. Empty JSON containers & error JSON shells: Q4 GetPressReleaseListResult / GetEventListResult, Boost 403, GraphQL errors, Searchanise invalid key
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"q4-press-empty", 200, `{"GetPressReleaseListResult":[]}`},
		{"q4-event-empty", 200, `{"GetEventListResult":[]}`},
		{"boost-403", 403, `{"message":"403 Forbidden: "}`},
		{"graphql-error", 401, `{"errors":[{"message":"Unauthorized storefront access token"}],"data":{}}`},
		{"searchanise-error", 400, `{"error":"Invalid API key"}`},
	} {
		if cs := ClassifyContentStateFull(ContentStateInput{Status: tc.status, URL: "https://api.example.com/feed", RawHTML: tc.body, Markdown: ""}); cs.State == "active" {
			t.Fatalf("%s must not classify as active (got %q)", tc.name, cs.State)
		}
	}

	// 5. ChamberMaster empty mn-content & Wild Apricot /sys/login / WaGadgetLoginButton-only shells
	cmEmpty := `<!doctype html><html><head><title>Directory</title></head><body><div class="mn-content">  </div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: "https://chamber.example.org/list/", RawHTML: cmEmpty, Markdown: ""}); cs.State != "empty_shell" {
		t.Fatalf("ChamberMaster empty mn-content got %q (%s), want empty_shell", cs.State, cs.Reason)
	}
	waLoginOnly := `<!doctype html><html><head><title>Members</title></head><body><div class="WaGadgetLoginButton"><a href="/sys/login">Member Login</a></div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: "https://club.wildapricot.org/sys/login", FinalURL: "https://club.wildapricot.org/sys/login", RawHTML: waLoginOnly, Markdown: "Member Login"}); cs.State != "login_wall" {
		t.Fatalf("Wild Apricot /sys/login got %q (%s), want login_wall", cs.State, cs.Reason)
	}
	// Positive control: Wild Apricot with public WaGadgetEvents stays active
	waPublic := `<!doctype html><html><head><title>Annual Conference</title></head><body><div class="WaGadgetLoginButton"><a href="/sys/login">Log in</a></div><div class="WaGadgetEvents"><h1>Annual Conference</h1><p>Full agenda and speaker lineup for the statewide association conference in June.</p></div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.ndshp.org/event-6925405",
		FinalURL: "https://www.ndshp.org/event-6925405",
		Title:    "Annual Conference",
		RawHTML:  waPublic,
		Markdown: "# Annual Conference\n\nFull agenda and speaker lineup for the statewide association conference in June.",
	}); cs.State != "active" {
		t.Fatalf("Wild Apricot public WaGadgetEvents got %q (%s), want active", cs.State, cs.Reason)
	}

	// 6. Finding 10: HTTP 200 Cloudflare "Just a moment..." + challenge copy (<40w) and Anubis PoW (45w, <120w) -> temporarily_unavailable
	cf200 := `<!doctype html><html><head><title>Just a moment...</title></head><body><p>Enable JavaScript and cookies to continue</p></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://protected.example.com/",
		FinalURL: "https://protected.example.com/",
		Title:    "Just a moment...",
		RawHTML:  cf200,
		Markdown: "Enable JavaScript and cookies to continue",
	}); cs.State != "temporarily_unavailable" {
		t.Fatalf("HTTP 200 Cloudflare Just a moment... got %q (%s), want temporarily_unavailable", cs.State, cs.Reason)
	}

	anubis45wBody := "Making sure you&#39;re not a bot! Please wait while your browser solves a brief proof-of-work verification challenge before accessing this site. JavaScript is required to complete Anubis verification and proceed to the requested community repository page automatically."
	anubis45wHTML := `<!doctype html><html><head><title>Making sure you&#39;re not a bot!</title><link rel="stylesheet" href="/.within.website/x/xess/xess.min.css"><script id="anubis_version" type="application/json">"v1.27.0"</script></head><body><p>` + anubis45wBody + `</p></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://git.example.org/",
		FinalURL: "https://git.example.org/",
		Title:    "Making sure you're not a bot!",
		RawHTML:  anubis45wHTML,
		Markdown: anubis45wBody,
	}); cs.State != "temporarily_unavailable" {
		t.Fatalf("HTTP 200 Anubis PoW (45w) got %q (%s), want temporarily_unavailable", cs.State, cs.Reason)
	}
}

func TestClassifyContentStateWave3B5HardenedShells(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		url       string
		title     string
		rawHTML   string
		markdown  string
		wantNot   string
		wantExact string
	}{
		{
			name:      "facebook-bare-mount_0_0-without-noscript",
			status:    200,
			url:       "https://www.facebook.com/marketplace/item/123",
			title:     "Facebook Marketplace",
			rawHTML:   `<!doctype html><html><head><title>Facebook Marketplace</title></head><body><div id="mount_0_0"></div></body></html>`,
			markdown:  "",
			wantExact: "empty_shell",
		},
		{
			name:      "egain-loading_container-without-app",
			status:    200,
			url:       "https://support.specialized.com/kb/sp_en-us/home",
			title:     "",
			rawHTML:   `<!doctype html><html><head><title></title><script>function parseLaunchParams(){}</script></head><body><p class="loading_container">Loading...</p></body></html>`,
			markdown:  "Loading...",
			wantExact: "empty_shell",
		},
		{
			name:      "craigslist-deleted-posting-200",
			status:    200,
			url:       "https://sfbay.craigslist.org/sfc/bik/d/123.html",
			title:     "craigslist | deleted",
			rawHTML:   `<!doctype html><html><head><title>craigslist | deleted</title></head><body><h2>This posting has been deleted by its author.</h2></body></html>`,
			markdown:  "This posting has been deleted by its author.",
			wantExact: "soft_404",
		},
		{
			name:      "craigslist-blocked-title-200",
			status:    200,
			url:       "https://sfbay.craigslist.org/sfc/bik/d/123.html",
			title:     "blocked",
			rawHTML:   `<!doctype html><html><head><title>blocked</title></head><body><p>Your request has been blocked.</p></body></html>`,
			markdown:  "Your request has been blocked.",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "ul-prospector-warning-blocked-200",
			status:    200,
			url:       "https://productiq.ulprospector.com/",
			title:     "Warning: Blocked - UL Prospector",
			rawHTML:   `<!doctype html><html><head><title>Warning: Blocked - UL Prospector</title></head><body><h1>Access Denied</h1><p>Warning: Blocked - UL Prospector</p></body></html>`,
			markdown:  "Access Denied",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "depop-forbidden-title-200",
			status:    200,
			url:       "https://www.depop.com/category/mens/",
			title:     "Forbidden - Depop",
			rawHTML:   `<!doctype html><html><head><title>Forbidden - Depop</title></head><body><h1>403 Forbidden</h1></body></html>`,
			markdown:  "403 Forbidden",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "bot-need-challenge-html-200",
			status:    200,
			url:       "https://www.backmarket.com/en-us/p/item/123",
			title:     "Challenge",
			rawHTML:   `<!doctype html><html><head><title>Challenge</title></head><body><div>bot-need-challenge</div></body></html>`,
			markdown:  "bot-need-challenge",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "missing-authentication-token-html-200",
			status:    200,
			url:       "https://support.specialized.com/api/item",
			title:     "",
			rawHTML:   `<!doctype html><html><body><pre>{"message":"Missing Authentication Token"}</pre></body></html>`,
			markdown:  "```\n{\"message\":\"Missing Authentication Token\"}\n```",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "missing-authentication-token-json-403",
			status:    403,
			url:       "https://api.example.com/v1/item",
			title:     "",
			rawHTML:   `{"message":"Missing Authentication Token"}`,
			markdown:  "",
			wantExact: "temporarily_unavailable",
		},
		{
			name:      "positive-article-discussing-deleted-and-blocks-stays-active",
			status:    200,
			url:       "https://docs.example.com/troubleshooting",
			title:     "Troubleshooting HTTP Error Responses in API Gateways",
			rawHTML:   `<!doctype html><html><head><title>Troubleshooting HTTP Error Responses in API Gateways</title></head><body><article><h1>Troubleshooting HTTP Error Responses in API Gateways</h1><p>When building resilient web scrapers and API clients, engineers frequently encounter responses such as Missing Authentication Token from AWS API Gateway, bot-need-challenge anti-bot signals, loading_container placeholders in eGain support portals, and phrases like this posting has been deleted on classifieds sites. Understanding the difference between a real technical article and a thin negative shell requires checking word counts, structured JSON-LD metadata, and DOM density carefully so documentation pages remain active while genuine error shells are filtered cleanly across production pipelines. Furthermore, monitoring status codes alongside semantic content signals ensures high precision and zero false rejections across diverse web platforms and developer documentation portals.</p></article></body></html>`,
			markdown:  "Troubleshooting HTTP Error Responses in API Gateways. When building resilient web scrapers and API clients, engineers frequently encounter responses such as Missing Authentication Token from AWS API Gateway, bot-need-challenge anti-bot signals, loading_container placeholders in eGain support portals, and phrases like this posting has been deleted on classifieds sites. Understanding the difference between a real technical article and a thin negative shell requires checking word counts, structured JSON-LD metadata, and DOM density carefully so documentation pages remain active while genuine error shells are filtered cleanly across production pipelines. Furthermore, monitoring status codes alongside semantic content signals ensures high precision and zero false rejections across diverse web platforms and developer documentation portals.",
			wantExact: "active",
		},
	}

	for _, tc := range cases {
		res := ClassifyContentStateFull(ContentStateInput{
			Status:   tc.status,
			URL:      tc.url,
			FinalURL: tc.url,
			Title:    tc.title,
			RawHTML:  tc.rawHTML,
			Markdown: tc.markdown,
		})
		if tc.wantExact != "" && res.State != tc.wantExact {
			t.Fatalf("%s: got state=%q (%s), want %q", tc.name, res.State, res.Reason, tc.wantExact)
		}
		if tc.wantNot != "" && res.State == tc.wantNot {
			t.Fatalf("%s: got state=%q (%s), must not be %q", tc.name, res.State, res.Reason, tc.wantNot)
		}
	}
}

func TestClassifyContentStateWave3B6Remediations(t *testing.T) {
	// 1. HASHCASH_CONFIG PoW interstitials (HTTP 200 / 403 / 429) must classify as challenge / temporarily_unavailable
	powCases := []struct {
		name     string
		status   int
		url      string
		title    string
		rawHTML  string
		markdown string
	}{
		{
			name:     "patreon-hashcash-200",
			status:   200,
			url:      "https://www.patreon.com/creators/example",
			title:    "Patreon",
			rawHTML:  `<!doctype html><html><head><title>Patreon</title><script>window.HASHCASH_CONFIG = { difficulty: 4 };</script></head><body><p>Verifying your browser before redirecting...</p></body></html>`,
			markdown: "Verifying your browser before redirecting...",
		},
		{
			name:     "genius-hashcash-challenge-js-200",
			status:   200,
			url:      "https://genius.com/Example-lyrics",
			title:    "Genius",
			rawHTML:  `<!doctype html><html><head><title>Genius</title><script>var HASHCASH_CONFIG = {"difficulty":20};</script><script src="/__challenge/challenge.js"></script></head><body><p>Please wait while we verify your session.</p></body></html>`,
			markdown: "Please wait while we verify your session.",
		},
		{
			name:     "nos-lol-hashcash-403-45w",
			status:   403,
			url:      "https://nos.lol/",
			title:    "Verification",
			rawHTML:  `<!doctype html><html><head><title>Verification</title><script>const HASHCASH_CONFIG = {"difficulty":16};</script><script src="/__challenge/challenge.js"></script></head><body><p>` + strings.Repeat("Browser proof of work verification step required. ", 7) + `</p></body></html>`,
			markdown: strings.Repeat("Browser proof of work verification step required. ", 7),
		},
		{
			name:     "hashcash-429-45w",
			status:   429,
			url:      "https://example.org/protected",
			title:    "Rate Limit Challenge",
			rawHTML:  `<!doctype html><html><head><title>Rate Limit Challenge</title><script>window.HASHCASH_CONFIG = {"difficulty":12};</script></head><body><p>` + strings.Repeat("Please wait while proof of work completes. ", 7) + `</p></body></html>`,
			markdown: strings.Repeat("Please wait while proof of work completes. ", 7),
		},
	}

	for _, tc := range powCases {
		waf := ClassifyWAFAndChallengeFull(WAFChallengeInput{
			Status:   tc.status,
			URL:      tc.url,
			Title:    tc.title,
			RawHTML:  tc.rawHTML,
			Markdown: tc.markdown,
		})
		if waf == nil || waf.Category != "challenge" || waf.Vendor != "generic" {
			t.Fatalf("%s: ClassifyWAFAndChallengeFull got %+v, want vendor=generic category=challenge", tc.name, waf)
		}
		cs := ClassifyContentStateFull(ContentStateInput{
			Status:   tc.status,
			URL:      tc.url,
			FinalURL: tc.url,
			Title:    tc.title,
			RawHTML:  tc.rawHTML,
			Markdown: tc.markdown,
		})
		if cs.State != "temporarily_unavailable" {
			t.Fatalf("%s: ClassifyContentStateFull got %q (%s), want temporarily_unavailable", tc.name, cs.State, cs.Reason)
		}
	}

	// 2. Negative anti-FP controls for HASHCASH_CONFIG: short prose mention (no JS assignment) and >=120-word blog with <pre><code>
	shortProseHTML := `<!doctype html><html><head><title>PoW Note</title></head><body><p>Tumblr uses HASHCASH_CONFIG for rate limiting.</p><script src="/app.js"></script></body></html>`
	shortProseMD := "Tumblr uses HASHCASH_CONFIG for rate limiting."
	if got := ClassifyWAFAndChallengeFull(WAFChallengeInput{
		Status:   200,
		URL:      "https://blog.example.com/pow-note",
		Title:    "PoW Note",
		RawHTML:  shortProseHTML,
		Markdown: shortProseMD,
	}); got != nil {
		t.Fatalf("short prose HASHCASH_CONFIG mention must NOT false-positive in ClassifyWAFAndChallengeFull, got %+v", got)
	}
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://blog.example.com/pow-note",
		FinalURL: "https://blog.example.com/pow-note",
		Title:    "PoW Note",
		RawHTML:  shortProseHTML,
		Markdown: shortProseMD,
	}); cs.State != "active" {
		t.Fatalf("short prose HASHCASH_CONFIG mention got state=%q (%s), want active", cs.State, cs.Reason)
	}

	longBlogBody := strings.Repeat("Hashcash proof-of-work challenges protect public web endpoints from automated abuse without relying on invasive third-party tracking cookies or visual puzzles. ", 16)
	longBlogHTML := `<!doctype html><html><head><title>Hashcash Proof of Work Guide</title></head><body><article><h1>Hashcash Proof of Work Guide</h1><p>` + longBlogBody + `</p><pre><code>window.HASHCASH_CONFIG = { difficulty: 4 };</code></pre></article></body></html>`
	longBlogMD := "# Hashcash Proof of Work Guide\n\n" + longBlogBody + "\n\n```\nwindow.HASHCASH_CONFIG = { difficulty: 4 };\n```\n"
	if got := ClassifyWAFAndChallengeFull(WAFChallengeInput{
		Status:   200,
		URL:      "https://docs.example.com/hashcash",
		Title:    "Hashcash Proof of Work Guide",
		RawHTML:  longBlogHTML,
		Markdown: longBlogMD,
	}); got != nil {
		t.Fatalf(">=120-word blog with <pre><code> HASHCASH_CONFIG must NOT false-positive in ClassifyWAFAndChallengeFull, got %+v", got)
	}
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/hashcash",
		FinalURL: "https://docs.example.com/hashcash",
		Title:    "Hashcash Proof of Work Guide",
		RawHTML:  longBlogHTML,
		Markdown: longBlogMD,
	}); cs.State != "active" {
		t.Fatalf(">=120-word blog with <pre><code> HASHCASH_CONFIG got state=%q (%s), want active", cs.State, cs.Reason)
	}

	// 3. energystar #main[data-basepath] empty shell WITH >= 15 words in <header><nav> chrome -> empty_shell
	energyStarEmptyHTML := `<!doctype html><html><head><title>ENERGY STAR Certified Products</title></head><body>` +
		`<header><nav><a href="/products">Products</a> <a href="/about">About ENERGY STAR</a> <a href="/buildings">Buildings &amp; Plants</a> <a href="/partner">Partner Resources</a> <a href="/rebates">Rebates &amp; Tax Credits</a> <a href="/support">Help Center &amp; Contact Us</a></nav></header>` +
		`<div id="main" data-basepath="/productfinder"></div>` +
		`<script src="/productfinder/bundle.js"></script></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.energystar.gov/productfinder/product/certified-appliances/",
		FinalURL: "https://www.energystar.gov/productfinder/product/certified-appliances/",
		Title:    "ENERGY STAR Certified Products",
		RawHTML:  energyStarEmptyHTML,
		Markdown: "",
	}); cs.State != "empty_shell" {
		t.Fatalf("energystar empty #main[data-basepath] with >=15 nav words got state=%q (%s), want empty_shell", cs.State, cs.Reason)
	}

	// 4. energystar hydrated #main[data-basepath] -> active
	energyStarHydratedHTML := `<!doctype html><html><head><title>Model ABC - ENERGY STAR</title></head><body>` +
		`<header><nav><a href="/products">Products</a> <a href="/about">About ENERGY STAR</a> <a href="/buildings">Buildings &amp; Plants</a></nav></header>` +
		`<div id="main" data-basepath="/productfinder"><h1>Model ABC</h1><p>Certified appliance details and annual energy consumption specifications.</p></div></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.energystar.gov/productfinder/product/certified-appliances/details/123",
		FinalURL: "https://www.energystar.gov/productfinder/product/certified-appliances/details/123",
		Title:    "Model ABC - ENERGY STAR",
		RawHTML:  energyStarHydratedHTML,
		Markdown: "# Model ABC\n\nCertified appliance details and annual energy consumption specifications.",
	}); cs.State != "active" {
		t.Fatalf("energystar hydrated #main[data-basepath] got state=%q (%s), want active", cs.State, cs.Reason)
	}
}

func TestClassifyContentStateWave3M7Remediations(t *testing.T) {
	// 1. PCL login portal (> 150 words) -> login_wall
	pclLongHelp := strings.Repeat("Public access to federal court electronic records via PACER Case Locator requires registration and account credentials. ", 14)
	pclHTML := `<!doctype html><html><head><title>PACER Case Locator</title></head><body><h1>Log in to PACER Systems</h1><p>Log in to PCL to search national federal court records.</p><form><input type="text" name="login"/><input type="password" name="pw"/></form><p>` + pclLongHelp + `</p></body></html>`
	if cs := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://pcl.uscourts.gov/pcl/index.jsf",
		FinalURL: "https://pcl.uscourts.gov/pcl/index.jsf",
		Title:    "PACER Case Locator",
		RawHTML:  pclHTML,
		Markdown: "# Log in to PACER Systems\n\nLog in to PCL.\n\n" + pclLongHelp,
	}); cs.State != "login_wall" {
		t.Fatalf("pcl.uscourts.gov login gate got %q (%s), want login_wall", cs.State, cs.Reason)
	}

	// 2. Unhydrated CSR & JS-redirect shells -> empty_shell / login_wall
	footer90w := strings.Repeat("Privacy Policy Contact Us FOIA Accessibility Terms Links ", 14)
	shellCases := []struct {
		name      string
		url       string
		title     string
		rawHTML   string
		markdown  string
		wantState string
	}{
		{
			name:      "unhydrated app-root with static footer links",
			url:       "https://rulings.cbp.gov/search?term=bicycle",
			title:     "CROSS Rulings",
			rawHTML:   `<!doctype html><html><head><title>CROSS Rulings</title></head><body><app-root></app-root><footer>` + footer90w + `</footer></body></html>`,
			markdown:  footer90w,
			wantState: "empty_shell",
		},
		{
			name:      "canvas commons empty div#application",
			url:       "https://lor.instructure.com/",
			title:     "Canvas Commons",
			rawHTML:   `<!doctype html><html><head><title>Canvas Commons</title></head><body><div id="application"></div><script src="/bundle.js"></script></body></html>`,
			markdown:  "",
			wantState: "empty_shell",
		},
		{
			name:      "vue empty title#cr-portal-title",
			url:       "https://jobs.crelate.com/portal/promotive",
			title:     "",
			rawHTML:   `<!doctype html><html><head><title id="cr-portal-title"></title></head><body><div id="portal-app"></div><script src="/app.js"></script></body></html>`,
			markdown:  "",
			wantState: "empty_shell",
		},
		{
			name:      "angular data-ng-app=app.main empty shell",
			url:       "https://energovweb.capecoral.gov/EnerGovProd/selfservice",
			title:     "SelfService Public Site",
			rawHTML:   `<!doctype html><html data-ng-app="app.main"><head><title>SelfService Public Site</title></head><body><div ui-view></div></body></html>`,
			markdown:  "SelfService Public Site",
			wantState: "empty_shell",
		},
		{
			name:      "va page-react.html unhydrated shell",
			url:       "https://www.va.gov/find-locations",
			title:     "Find VA Locations | Veterans Affairs",
			rawHTML:   `<!doctype html><html><head><title>Find VA Locations | Veterans Affairs</title></head><body><!-- layout: page-react.html --><nav>Find a VA location</nav><div id="react-root"></div></body></html>`,
			markdown:  "Find a VA location",
			wantState: "empty_shell",
		},
		{
			name:      "laserfiche STR_VIDEO_LINK_DESCRIPTION angular template shell (>100w md)",
			url:       "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1",
			title:     "WebLink",
			rawHTML:   `<!doctype html><html><head><title>WebLink</title></head><body><p>STR_ERROR_PAGE_TITLE STR_VIDEO_LINK_DESCRIPTION</p></body></html>`,
			markdown:  strings.Repeat("STR_VIDEO_LINK_DESCRIPTION template token placeholder label ", 20),
			wantState: "empty_shell",
		},
		{
			name:      "jobdiva js-redirect login shell",
			url:       "https://www1.jobdiva.com/",
			title:     "",
			rawHTML:   `<html><script>window.location = "https://www1.jobdiva.com/employers/indexfromlogin_ssl.jsp";</script></html>`,
			markdown:  "",
			wantState: "login_wall",
		},
		{
			name:      "generic js-redirect non-login shell",
			url:       "https://portal.example.org/",
			title:     "",
			rawHTML:   `<html><script>window.location = "https://portal.example.org/portal/home.html";</script></html>`,
			markdown:  "",
			wantState: "empty_shell",
		},
		{
			name:      "narvar unhydrated fallback_tracking_number shell",
			url:       "https://tracking.narvar.com/asics/tracking",
			title:     "",
			rawHTML:   `<!doctype html><html><head><script>(window[Symbol.for("ApolloSSRDataTransport")]??=[]).push({"rehydrate":{"_R_":{"data":undefined,"dataState":"empty"}}});</script></head><body><h1>Your package is Awaiting Carrier Pickup</h1><p>Estimated Delivery Your delivery status is temporarily unavailable. Please check back later or refer to the information in your email. Tracking Number: fallback_tracking_number</p><p>Powered by Narvar</p></body></html>`,
			markdown:  "Your package is Awaiting Carrier Pickup. Your delivery status is temporarily unavailable. Tracking Number: fallback_tracking_number. Powered by Narvar.",
			wantState: "empty_shell",
		},
		{
			name:      "cision unhydrated knockout listing shell",
			url:       "https://news.cision.com/tietoevry",
			title:     "Tietoevry",
			rawHTML:   `<!doctype html><html><head><title>Tietoevry</title><script>window.hoganEngine = new ko.hoganTemplateEngine();</script></head><body><aside>Filter releases by category language year all financial regulatory press releases</aside><div id="item-listing-container" class="container-card hover row emphasize-first"></div><p><i>There are no items matching the current filter</i></p></body></html>`,
			markdown:  "Filter releases by category language year all financial regulatory press releases. There are no items matching the current filter.",
			wantState: "empty_shell",
		},
		{
			name:      "tyler energov angular app.main with >=25 appHeader chrome words",
			url:       "https://energovweb.capecoral.gov/EnerGovProd/selfservice",
			title:     "SelfService Public Site",
			rawHTML:   `<!doctype html><html data-ng-app="app.main" lang="en"><head><title>SelfService Public Site</title></head><body><div class="row appHeader"><span>{{vm.userName}} My Account Dashboard Permits Plans Inspections Licenses Shopping Cart Checkout Help Logout Sign In Register Search Public Notices Calendar Map View Settings Profile Notifications Messages</span></div><h1>Welcome to portal home</h1></body></html>`,
			markdown:  "# Welcome to portal home",
			wantState: "empty_shell",
		},
	}
	for _, tc := range shellCases {
		got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      tc.url,
			FinalURL: tc.url,
			Title:    tc.title,
			RawHTML:  tc.rawHTML,
			Markdown: tc.markdown,
		})
		if got.State != tc.wantState {
			t.Fatalf("%s: got %q (%s), want %q", tc.name, got.State, got.Reason, tc.wantState)
		}
	}

	// Positive control: hydrated <app-root> and hydrated page-react.html stay active
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://rulings.cbp.gov/ruling/N310000",
		FinalURL: "https://rulings.cbp.gov/ruling/N310000",
		Title:    "Ruling N310000",
		RawHTML:  `<!doctype html><html><head><title>Ruling N310000</title></head><body><app-root><h1>Ruling N310000</h1><p>Tariff classification of bicycle components under HTSUS heading 8714.</p></app-root></body></html>`,
		Markdown: "# Ruling N310000\n\nTariff classification of bicycle components.",
	}); got.State != "active" {
		t.Fatalf("hydrated app-root got %q (%s), want active", got.State, got.Reason)
	}
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.va.gov/find-locations/facility/vha_501",
		FinalURL: "https://www.va.gov/find-locations/facility/vha_501",
		Title:    "Raymond G. Murphy VA Medical Center",
		RawHTML:  `<!doctype html><html><head><title>Raymond G. Murphy VA Medical Center</title></head><body><!-- layout: page-react.html --><h1>Raymond G. Murphy VA Medical Center</h1><p>1501 San Pedro Dr SE, Albuquerque, NM 87108.</p></body></html>`,
		Markdown: "# Raymond G. Murphy VA Medical Center\n\n1501 San Pedro Dr SE, Albuquerque, NM 87108.",
	}); got.State != "active" {
		t.Fatalf("hydrated page-react.html got %q (%s), want active", got.State, got.Reason)
	}
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://news.cision.com/tietoevry",
		FinalURL: "https://news.cision.com/tietoevry",
		Title:    "Tietoevry Newsroom",
		RawHTML:  `<!doctype html><html><head><title>Tietoevry Newsroom</title><script>window.hoganEngine = new ko.hoganTemplateEngine();</script></head><body><div id="item-listing-container" class="container-card"><article><h2>Tietoevry Reports Q4</h2><p>Strong cloud growth across Nordic enterprise clients.</p></article></div></body></html>`,
		Markdown: "# Tietoevry Newsroom\n\nTietoevry Reports Q4. Strong cloud growth across Nordic enterprise clients.",
	}); got.State != "active" {
		t.Fatalf("hydrated Cision #item-listing-container got %q (%s), want active", got.State, got.Reason)
	}

	// 3. <50 words + YouTube/Vimeo iframe on real product pages (r-m.de, pushindustries.com) -> active
	//    while ATS / #icims_content_iframe shells stay empty_shell
	rmBody := strings.Repeat("Cargo e-bike frame geometry battery range Bosch Cargo Line motor suspension fork carrier options. ", 12)
	rmHTML := `<!doctype html><html><head><title>Nevo5 | Riese &amp; Müller</title></head><body><h1>Nevo5</h1><p>` + rmBody + `</p><iframe src="https://www.youtube.com/embed/dQw4w9WgXcQ"></iframe></body></html>`
	rmConciseMD := "# Nevo5\n\n- **Brand**: Riese & Müller\n- **Motor**: Bosch Performance Line CX\n- **Price**: EUR 5499\n\nCargo e-bike with integrated battery."
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.r-m.de/en-en/bikes/nevo5/",
		FinalURL: "https://www.r-m.de/en-en/bikes/nevo5/",
		Title:    "Nevo5 | Riese & Müller",
		RawHTML:  rmHTML,
		Markdown: rmConciseMD,
	}); got.State != "active" {
		t.Fatalf("r-m.de concise product MD + YouTube iframe got %q (%s), want active", got.State, got.Reason)
	}

	pushHTML := `<!doctype html><html><head><title>ELEVENSIX Shock | PUSH Industries</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"ELEVENSIX Shock"}</script></head><body><h1>ELEVENSIX Shock</h1><iframe src="https://player.vimeo.com/video/123456"></iframe></body></html>`
	pushConciseMD := "# ELEVENSIX Shock\n\n- **Price**: USD 1495.00\n- **Availability**: InStock\n\nCustom tuned rear shock."
	if got := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.pushindustries.com/products/elevensix",
		FinalURL: "https://www.pushindustries.com/products/elevensix",
		Title:    "ELEVENSIX Shock | PUSH Industries",
		RawHTML:  pushHTML,
		Markdown: pushConciseMD,
	}); got.State != "active" {
		t.Fatalf("pushindustries.com Product JSON-LD + Vimeo iframe got %q (%s), want active", got.State, got.Reason)
	}

	// Negative iframe controls MUST remain empty_shell
	for _, tc := range []struct {
		name string
		html string
		md   string
	}{
		{"ats-iframe-shell", `<iframe src="https://ats.example.com/embed"></iframe>`, "Careers"},
		{"icims-iframe-shell", `<iframe id="icims_content_iframe" src="/jobs/search?in_iframe=1"></iframe>`, "Active posting"},
	} {
		if got := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://careers.example.com/jobs",
			RawHTML:  tc.html,
			Markdown: tc.md,
		}); got.State != "empty_shell" {
			t.Fatalf("%s got %q (%s), want empty_shell", tc.name, got.State, got.Reason)
		}
	}
}
