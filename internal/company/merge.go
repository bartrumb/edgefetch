package company

import (
	"net/url"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// merger holds the sources that passed their checks and the profile built from them so far.
type merger struct {
	p  *Profile
	in MergeInput

	domain    string // as given by the caller
	inputName string
	pages     []*HomepageInput // the homepage and the about page, if fetched
	baseURL   string

	org    map[string]any // JSON-LD organization
	ent    *wdEntity
	labels map[string]*wdEntity
	sub    *secSubmissions
	facts  *secCompanyFacts

	pageLinks socialCandidates
	socials   Socials
}

// Merge folds the fetched sources into a Profile. Precedence:
//   - legal & financial facts (legalName, cik, ticker/exchange, SIC industry, revenue): SEC first;
//   - founded, employees, headquarters: SEC address for HQ, then Wikidata, then homepage JSON-LD,
//     then Google Maps place address;
//   - description, logo, socials: homepage JSON-LD first, homepage meta / links next, Wikidata last;
//   - display name: Wikidata label, JSON-LD name, og:site_name, input name, SEC name, page title.
//
// Wikidata is used only when it is corroborated by the domain or no domain was given; SEC only when
// its CIK equals the accepted Wikidata P5531; GitHub only when its blog domain, a homepage/JSON-LD link, or
// Wikidata P2037 corroborates the login.
func Merge(in MergeInput) Profile {
	m := &merger{p: &Profile{FieldSources: map[string]string{}, Sources: []string{}}, in: in}
	m.readInput()
	m.readPages()
	m.readWikidata()
	m.readSEC()

	// Later fields build on earlier ones: the place match needs the names, GitHub fills what is still empty.
	m.mergeWebsite()
	m.mergeNames()
	m.mergeDescriptionAndLogo()
	m.mergeFounded()
	m.mergeHeadquarters()
	m.mergePlace()
	m.mergeIndustry()
	m.mergeEmployees()
	m.mergeCIK()
	m.mergeListings()
	m.mergeRevenue()
	m.mergeSocials()
	m.mergeGitHub()
	if socials := m.socials; !socials.empty() {
		m.p.Socials = &socials
	}
	m.mergeHiring()

	m.listSources()
	m.p.Markdown = renderMarkdown(m.p)
	return *m.p
}

func (m *merger) set(field, source string) {
	m.p.FieldSources[field] = source
}

func (m *merger) warn(w string) {
	for _, x := range m.p.Warnings {
		if x == w {
			return
		}
	}
	m.p.Warnings = append(m.p.Warnings, w)
}

// setStr assigns the first non-empty candidate to *dst and records its source.
func (m *merger) setStr(dst *string, field string, cands ...[2]string) {
	for _, c := range cands {
		if c[0] != "" {
			*dst = c[0]
			m.set(field, c[1])
			return
		}
	}
}

func cand(v, src string) [2]string { return [2]string{v, src} }

func (m *merger) readInput() {
	if strings.TrimSpace(m.in.Domain) != "" {
		if d, err := NormalizeDomain(m.in.Domain); err == nil {
			m.domain = d
		} else {
			m.warn("invalid_domain")
		}
	}
	m.inputName = cleanText(m.in.Name, maxNameLen)
}

func (m *merger) readPages() {
	for _, page := range []*HomepageInput{m.in.Homepage, m.in.About} {
		if page == nil {
			continue
		}
		if m.domain != "" && page.FinalURL != "" && !urlMatchesDomain(page.FinalURL, m.domain) {
			m.warn("homepage_redirected_offsite")
			continue
		}
		m.pages = append(m.pages, page)
		if page.HTML != "" {
			m.org = fillMissingOrgFields(m.org, findOrganization(page.HTML, m.domain))
		}
	}
	if len(m.pages) > 0 {
		m.baseURL = firstNonEmpty(m.pages[0].FinalURL, m.pages[0].URL)
	}
	if m.baseURL == "" && m.domain != "" {
		m.baseURL = "https://" + m.domain + "/"
	}
}

// fillMissingOrgFields adds to org the fields that only a later page's Organization object states. A homepage often
// names the company and leaves its founding date, address and profiles to the about page.
func fillMissingOrgFields(org, later map[string]any) map[string]any {
	if org == nil || later == nil {
		if org == nil {
			return later
		}
		return org
	}
	for k, v := range later {
		switch have := org[k].(type) {
		case nil:
			org[k] = v
		case string:
			if strings.TrimSpace(have) == "" {
				org[k] = v
			}
		case []any:
			if len(have) == 0 {
				org[k] = v
			}
		case map[string]any:
			if len(have) == 0 {
				org[k] = v
			}
		}
	}
	return org
}

func (m *merger) readWikidata() {
	if m.in.WikidataEntityJSON == "" {
		return
	}
	var ent *wdEntity
	ents := parseWikidataEntities(m.in.WikidataEntityJSON)
	if m.in.WikidataID != "" {
		ent = ents[m.in.WikidataID]
	} else if len(ents) == 1 {
		for _, only := range ents {
			ent = only
		}
	}
	if ent == nil {
		m.warn("wikidata_entity_unparsed")
		return
	}
	if m.domain != "" {
		if _, ok := ent.matchesDomain(m.domain); !ok {
			m.warn("wikidata_uncorroborated")
			return
		}
	}
	m.ent = ent
	m.labels = parseWikidataEntities(m.in.WikidataLabelsJSON)
	m.p.WikidataID = ent.ID
	m.set("wikidataId", SourceWikidata)
}

// labelOf returns the name of an entity that a claim points to.
func (m *merger) labelOf(qid string) string {
	if qid == "" {
		return ""
	}
	return cleanText(m.labels[qid].label(), maxShortLen)
}

func (m *merger) readSEC() {
	m.sub = parseSECSubmissions(m.in.SECSubmissionsJSON)
	if m.in.SECSubmissionsJSON != "" && m.sub == nil {
		m.warn("sec_submissions_unparsed")
	}
	m.facts = parseCompanyFacts(m.in.SECCompanyFactsJSON)
	if m.in.SECCompanyFactsJSON != "" && m.facts == nil {
		m.warn("sec_companyfacts_unparsed")
	}
	cik := m.ent.cik()
	if m.sub != nil && (cik == "" || rawCIK(m.sub.CIK) != cik) {
		m.warn("sec_uncorroborated")
		m.sub = nil
	}
	if m.facts != nil && (cik == "" || rawCIK(m.facts.CIK) != cik) {
		m.warn("sec_uncorroborated")
		m.facts = nil
	}
	if cik != "" && m.sub == nil && m.facts == nil && (m.in.SECSkippedReason != "" || m.in.SECSubmissionsJSON != "" || m.in.SECCompanyFactsJSON != "") {
		reason := m.in.SECSkippedReason
		if reason == "" {
			reason = "invalid_response"
		}
		m.p.SkippedSources = append(m.p.SkippedSources, SkippedSource{Source: "sec_edgar", Reason: reason})
		m.warn("sec_edgar_skipped:" + reason)
	}
}

func (m *merger) mergeWebsite() {
	if m.domain != "" {
		m.p.Domain = m.domain
		m.set("domain", SourceInput)
		m.p.Website = "https://" + m.domain + "/"
		m.set("website", SourceInput)
		return
	}
	for _, raw := range m.ent.websites() {
		website := extract.SanitizeSchemaHTTPSURL(raw, "")
		if website == "" {
			continue
		}
		u, err := url.Parse(website)
		if err != nil {
			continue
		}
		d, err := NormalizeDomain(u.Hostname())
		if err != nil {
			continue
		}
		m.p.Website = website
		m.set("website", SourceWikidata)
		m.p.Domain = d
		m.set("domain", SourceWikidata)
		return
	}
}

func (m *merger) mergeNames() {
	site, title := "", ""
	for _, page := range m.pages {
		site = firstNonEmpty(site, cleanText(page.SiteName, maxNameLen))
		title = firstNonEmpty(title, titleBrand(cleanText(page.Title, maxNameLen)))
	}
	secName := ""
	if m.sub != nil {
		secName = cleanText(m.sub.Name, maxNameLen)
	}
	m.setStr(&m.p.Name, "name",
		cand(cleanText(m.ent.label(), maxNameLen), SourceWikidata),
		cand(jsonldStr(m.org, "name", maxNameLen), SourceHomepageJSONLD),
		cand(site, SourceHomepageMeta),
		cand(m.inputName, SourceInput),
		cand(secName, SourceSECSubmissions),
		cand(title, SourceHomepageMeta),
	)
	m.setStr(&m.p.LegalName, "legalName",
		cand(secName, SourceSECSubmissions),
		cand(jsonldStr(m.org, "legalName", maxNameLen), SourceHomepageJSONLD),
		cand(cleanText(wdMonolingual(m.ent, "P1448"), maxNameLen), SourceWikidata),
	)
}

func (m *merger) mergeDescriptionAndLogo() {
	pageDescription := ""
	for _, page := range m.pages {
		pageDescription = firstNonEmpty(pageDescription, cleanText(page.Description, maxDescLen))
	}
	m.setStr(&m.p.Description, "description",
		cand(jsonldStr(m.org, "description", maxDescLen), SourceHomepageJSONLD),
		cand(pageDescription, SourceHomepageMeta),
		cand(cleanText(m.ent.description(), maxDescLen), SourceWikidata),
	)
	m.setStr(&m.p.Logo, "logo",
		cand(jsonldURL(m.org, "logo", m.baseURL), SourceHomepageJSONLD),
		cand(commonsFileURL(m.ent.claimString("P154")), SourceWikidata),
	)
}

func (m *merger) mergeFounded() {
	if m.ent != nil {
		if c := selectClaim(m.ent.Claims["P571"]); c != nil {
			if y, _, ok := snakTime(c.Mainsnak); ok && plausibleYear(y) {
				m.p.Founded = y
				m.set("founded", SourceWikidata)
				return
			}
		}
	}
	if y := leadingYear(jsonldStr(m.org, "foundingDate", 40)); plausibleYear(y) {
		m.p.Founded = y
		m.set("founded", SourceHomepageJSONLD)
	}
}

func (m *merger) mergeHeadquarters() {
	if m.sub != nil {
		if loc := secLocation(m.sub.Addresses.Business); loc != nil {
			m.setHeadquarters(loc, SourceSECSubmissions)
			return
		}
	}
	loc := &Location{City: m.labelOf(m.ent.claimEntityID("P159")), Country: m.labelOf(m.ent.claimEntityID("P17"))}
	if loc.City != "" || loc.Country != "" {
		m.setHeadquarters(loc, SourceWikidata)
		return
	}
	if loc := jsonldLocation(m.org); loc != nil {
		m.setHeadquarters(loc, SourceHomepageJSONLD)
	}
}

func (m *merger) setHeadquarters(loc *Location, source string) {
	m.p.Headquarters = loc
	m.set("headquarters", source)
}

func (m *merger) mergePlace() {
	if m.in.PlacesJSON == "" {
		return
	}
	place := PickPlace(m.in.PlacesJSON, m.p.Domain, []string{m.p.Name, m.inputName, m.p.LegalName})
	if place == nil {
		m.warn("places_no_match")
		return
	}
	m.p.Place = place
	m.set("place", SourceGoogleMaps)
	if m.p.Headquarters == nil && (place.Address != "" || place.Latitude != nil) {
		m.setHeadquarters(&Location{Address: place.Address, Latitude: place.Latitude, Longitude: place.Longitude}, SourceGoogleMaps)
	}
}

func (m *merger) mergeIndustry() {
	ind := &Industry{}
	if m.sub != nil {
		if code := cleanText(m.sub.SIC, 8); allDigits(code) {
			ind.SICCode = code
		}
		ind.SICDescription = cleanText(m.sub.SICDescription, maxShortLen)
		if ind.SICCode != "" || ind.SICDescription != "" {
			m.p.Industry = ind
			m.set("industry.sic", SourceSECSubmissions)
		}
	}
	if m.ent == nil {
		return
	}
	for _, c := range orderedClaims(m.ent.Claims["P452"]) {
		if l := m.labelOf(snakEntityID(c.Mainsnak)); l != "" && !containsFold(ind.Labels, l) && len(ind.Labels) < 5 {
			ind.Labels = append(ind.Labels, l)
		}
	}
	if len(ind.Labels) > 0 {
		m.p.Industry = ind
		m.set("industry.labels", SourceWikidata)
	}
}

func (m *merger) mergeEmployees() {
	if e := m.wikidataEmployees(); e != nil {
		m.p.Employees = e
		m.set("employees", SourceWikidata)
	} else if n := jsonldEmployees(m.org["numberOfEmployees"]); n > 0 {
		m.p.Employees = &Employees{Count: n}
		m.set("employees", SourceHomepageJSONLD)
	}
}

func (m *merger) wikidataEmployees() *Employees {
	if m.ent == nil {
		return nil
	}
	c := selectClaim(m.ent.Claims["P1128"])
	if c == nil {
		return nil
	}
	n, ok := snakQuantity(c.Mainsnak)
	if !ok {
		return nil
	}
	count, ok := finiteInt64(n)
	if !ok || count <= 0 || n >= 1e8 {
		return nil
	}
	e := &Employees{Count: count}
	for _, q := range c.Qualifiers["P585"] {
		if y, key, ok := snakTime(q); ok {
			e.AsOf = formatDateKey(y, key)
			break
		}
	}
	return e
}

func (m *merger) mergeCIK() {
	if m.sub != nil {
		m.p.CIK = rawCIK(m.sub.CIK)
		m.set("cik", SourceSECSubmissions)
	} else if cik := m.ent.cik(); cik != "" {
		m.p.CIK = cik
		m.set("cik", SourceWikidata)
	}
}

func (m *merger) mergeListings() {
	source := SourceSECSubmissions
	listings := m.secListings()
	if len(listings) == 0 {
		source = SourceWikidata
		listings = m.wikidataListings()
	}
	if len(listings) == 0 {
		source = SourceHomepageJSONLD
		if ticker := cleanTicker(jsonldStr(m.org, "tickerSymbol", 20)); ticker != "" {
			listings = []Listing{{Ticker: ticker}}
		}
	}
	if len(listings) == 0 {
		return
	}
	m.p.Listings = listings
	m.p.Ticker, m.p.Exchange = listings[0].Ticker, listings[0].Exchange
	m.set("listings", source)
	m.set("ticker", source)
	if m.p.Exchange != "" {
		m.set("exchange", source)
	}
}

const maxListings = 5

func (m *merger) secListings() []Listing {
	if m.sub == nil {
		return nil
	}
	var listings []Listing
	for i, raw := range m.sub.Tickers {
		ticker, _ := raw.(string)
		if ticker = cleanTicker(ticker); ticker == "" {
			continue
		}
		exchange := ""
		if i < len(m.sub.Exchanges) {
			exchange, _ = m.sub.Exchanges[i].(string)
		}
		listings = append(listings, Listing{Ticker: ticker, Exchange: cleanText(exchange, 40)})
		if len(listings) == maxListings {
			break
		}
	}
	return listings
}

func (m *merger) wikidataListings() []Listing {
	if m.ent == nil {
		return nil
	}
	var listings []Listing
	for _, c := range orderedClaims(m.ent.Claims["P414"]) {
		for _, q := range c.Qualifiers["P249"] {
			if ticker := cleanTicker(snakString(q)); ticker != "" {
				listings = append(listings, Listing{Ticker: ticker, Exchange: m.labelOf(snakEntityID(c.Mainsnak))})
				break
			}
		}
		if len(listings) == maxListings {
			break
		}
	}
	return listings
}

func (m *merger) mergeRevenue() {
	if rev := latestAnnualRevenue(m.facts); rev != nil {
		m.p.Revenue = rev
		m.set("revenue", SourceSECCompanyFacts)
	}
}

// wikidataSocials maps a property that holds an account name to the address of the account.
var wikidataSocials = []struct{ prop, prefix string }{
	{"P4264", "https://www.linkedin.com/company/"},
	{"P2002", "https://x.com/"},
	{"P2037", "https://github.com/"},
	{"P2013", "https://www.facebook.com/"},
	{"P2003", "https://www.instagram.com/"},
	{"P2397", "https://www.youtube.com/channel/"},
}

func (m *merger) mergeSocials() {
	stated := socialCandidates{}
	for _, s := range anyStrings(m.org["sameAs"], 50) {
		stated.add(s)
	}
	m.pageLinks = socialCandidates{}
	for _, page := range m.pages {
		for _, href := range scanHrefs(page.HTML, 500) {
			m.pageLinks.add(href)
		}
	}
	known := socialCandidates{}
	for _, s := range wikidataSocials {
		if account := m.ent.claimString(s.prop); account != "" {
			known.add(s.prefix + account)
		}
	}

	sources := []struct {
		candidates socialCandidates
		id         string
	}{{stated, SourceHomepageJSONLD}, {m.pageLinks, SourceHomepageLinks}, {known, SourceWikidata}}
	brand := firstNonEmpty(domainLabel(m.p.Domain), normalizeCompanyName(m.p.Name))
	for _, net := range socialNetworks {
		for _, source := range sources {
			if len(source.candidates[net]) > 0 {
				m.socials.set(net, source.candidates.best(net, brand))
				m.set("socials."+net, source.id)
				break
			}
		}
	}
}

func (m *merger) mergeGitHub() {
	if m.in.GitHubOrgJSON == "" {
		return
	}
	gh := parseGitHubOrg(m.in.GitHubOrgJSON)
	if gh == nil {
		m.warn("github_unparsed")
		return
	}
	if !m.isOwnGitHub(gh) {
		m.warn("github_uncorroborated")
		return
	}
	address := extract.SanitizeSchemaHTTPSURL(gh.HTMLURL, "")
	if address == "" || !urlMatchesDomain(address, "github.com") {
		address = "https://github.com/" + gh.Login
	}
	m.p.GitHub = &GitHubSummary{
		Login:       gh.Login,
		URL:         address,
		PublicRepos: clampNonNeg(gh.PublicRepos),
		Followers:   clampNonNeg(gh.Followers),
	}
	m.set("github", SourceGitHub)
	if m.socials.GitHub == "" {
		m.socials.GitHub = "https://github.com/" + gh.Login
		m.set("socials.github", SourceGitHub)
	}
	if m.p.Logo == "" {
		m.setStr(&m.p.Logo, "logo", cand(extract.SanitizeSchemaHTTPSURL(gh.AvatarURL, ""), SourceGitHub))
	}
	if m.p.Description == "" {
		m.setStr(&m.p.Description, "description", cand(cleanText(gh.Description, maxDescLen), SourceGitHub))
	}
}

// isOwnGitHub reports whether another source links to this account, or the account to the company's domain.
func (m *merger) isOwnGitHub(gh *githubOrg) bool {
	login := asciiLower(gh.Login)
	if m.socials.GitHub != "" && asciiLower(socialHandle(m.socials.GitHub)) == login {
		return true
	}
	if m.ent != nil && asciiLower(m.ent.claimString("P2037")) == login {
		return true
	}
	for _, link := range m.pageLinks[NetGitHub] {
		if asciiLower(socialHandle(link)) == login {
			return true
		}
	}
	if gh.Blog == "" || m.p.Domain == "" {
		return false
	}
	blog := gh.Blog
	if !strings.Contains(blog, "://") {
		blog = "https://" + blog
	}
	return urlMatchesDomain(blog, m.p.Domain)
}

func (m *merger) mergeHiring() {
	if m.in.ATS == nil {
		return
	}
	if h := buildHiring(m.in.ATS); h != nil {
		m.p.Hiring = h
		m.set("hiring", SourceATS)
	}
}

func (m *merger) listSources() {
	seen := map[string]bool{}
	for _, s := range m.p.FieldSources {
		if !seen[s] {
			seen[s] = true
			m.p.Sources = append(m.p.Sources, s)
		}
	}
	sort.Strings(m.p.Sources)
}
