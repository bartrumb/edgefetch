// Package company builds a public company profile from raw bodies the caller has already fetched
// (homepage HTML, Wikidata, SEC EDGAR, GitHub, ATS summary, Google Maps places). It performs no network
// I/O: Plan / Followups / PickWikidataEntity / EntityFollowupsFor tell the caller what to fetch next,
// and Merge folds the fetched bodies into a sanitized Profile with per-field source attribution.
package company

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// HomepageInput is a fetched HTML page (homepage or /about).
type HomepageInput struct {
	URL         string `json:"url,omitempty"`
	FinalURL    string `json:"finalUrl,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	SiteName    string `json:"siteName,omitempty"`
	HTML        string `json:"html,omitempty"`
}

// ATSSummary is the hiring summary the caller builds from the jobs tool.
type ATSSummary struct {
	BoardURLs   []string `json:"boardUrls,omitempty"`
	Platform    string   `json:"platform,omitempty"`
	OpenRoles   int      `json:"openRoles,omitempty"`
	Departments []string `json:"departments,omitempty"`
	Locations   []string `json:"locations,omitempty"`
	SampleRoles []string `json:"sampleRoles,omitempty"`
}

// MergeInput is the `company_merge` request. Every source is optional.
type MergeInput struct {
	Name                string         `json:"name,omitempty"`
	Domain              string         `json:"domain,omitempty"`
	Homepage            *HomepageInput `json:"homepage,omitempty"`
	About               *HomepageInput `json:"about,omitempty"`
	WikidataID          string         `json:"wikidataId,omitempty"`
	WikidataEntityJSON  string         `json:"wikidataEntityJson,omitempty"`
	WikidataLabelsJSON  string         `json:"wikidataLabelsJson,omitempty"`
	SECSubmissionsJSON  string         `json:"secSubmissionsJson,omitempty"`
	SECCompanyFactsJSON string         `json:"secCompanyFactsJson,omitempty"`
	SECSkippedReason    string         `json:"secSkippedReason,omitempty"`
	GitHubOrgJSON       string         `json:"githubOrgJson,omitempty"`
	ATS                 *ATSSummary    `json:"ats,omitempty"`
	PlacesJSON          string         `json:"placesJson,omitempty"`
}

// Location is a headquarters location.
type Location struct {
	City      string   `json:"city,omitempty"`
	Region    string   `json:"region,omitempty"`
	Country   string   `json:"country,omitempty"`
	Address   string   `json:"address,omitempty"`
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
}

// Industry holds SEC SIC classification and Wikidata P452 industry labels.
type Industry struct {
	SICCode        string   `json:"sicCode,omitempty"`
	SICDescription string   `json:"sicDescription,omitempty"`
	Labels         []string `json:"labels,omitempty"`
}

// Employees is a headcount with its point-in-time date when known.
type Employees struct {
	Count int64  `json:"count"`
	AsOf  string `json:"asOf,omitempty"`
}

// Listing is a ticker on an exchange.
type Listing struct {
	Ticker   string `json:"ticker"`
	Exchange string `json:"exchange,omitempty"`
}

// Revenue is the latest full-year revenue from SEC XBRL companyfacts.
type Revenue struct {
	Value      int64  `json:"value"`
	Currency   string `json:"currency"`
	FiscalYear int    `json:"fiscalYear"`
	PeriodEnd  string `json:"periodEnd"`
	Form       string `json:"form,omitempty"`
	Filed      string `json:"filed,omitempty"`
	Concept    string `json:"concept,omitempty"`
}

// GitHubSummary is the corroborated GitHub organization.
type GitHubSummary struct {
	Login       string `json:"login"`
	URL         string `json:"url,omitempty"`
	PublicRepos int    `json:"publicRepos"`
	Followers   int    `json:"followers"`
}

// Hiring summarizes open roles.
type Hiring struct {
	OpenRoles   int      `json:"openRoles"`
	Platform    string   `json:"platform,omitempty"`
	BoardURLs   []string `json:"boardUrls,omitempty"`
	Departments []string `json:"departments,omitempty"`
	Locations   []string `json:"locations,omitempty"`
	SampleRoles []string `json:"sampleRoles,omitempty"`
}

// SkippedSource explains why a planned enrichment source did not contribute to the profile.
type SkippedSource struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// Profile is the merged company profile. FieldSources maps a field key (e.g. "name", "headquarters",
// "industry.sic", "socials.linkedin") to the single source id that supplied it; Sources lists every
// source that contributed at least one field.
type Profile struct {
	Name           string            `json:"name,omitempty"`
	LegalName      string            `json:"legalName,omitempty"`
	Domain         string            `json:"domain,omitempty"`
	Website        string            `json:"website,omitempty"`
	Description    string            `json:"description,omitempty"`
	Logo           string            `json:"logo,omitempty"`
	Founded        int               `json:"founded,omitempty"`
	Headquarters   *Location         `json:"headquarters,omitempty"`
	Industry       *Industry         `json:"industry,omitempty"`
	Employees      *Employees        `json:"employees,omitempty"`
	Ticker         string            `json:"ticker,omitempty"`
	Exchange       string            `json:"exchange,omitempty"`
	Listings       []Listing         `json:"listings,omitempty"`
	CIK            string            `json:"cik,omitempty"`
	Revenue        *Revenue          `json:"revenue,omitempty"`
	Socials        *Socials          `json:"socials,omitempty"`
	GitHub         *GitHubSummary    `json:"github,omitempty"`
	Hiring         *Hiring           `json:"hiring,omitempty"`
	Place          *Place            `json:"place,omitempty"`
	WikidataID     string            `json:"wikidataId,omitempty"`
	FieldSources   map[string]string `json:"fieldSources"`
	Sources        []string          `json:"sources"`
	SkippedSources []SkippedSource   `json:"skippedSources,omitempty"`
	Warnings       []string          `json:"warnings,omitempty"`
	Markdown       string            `json:"markdown"`
}

const (
	maxNameLen  = 200
	maxDescLen  = 600
	maxShortLen = 120
	maxListLen  = 10
)

func parseCompanyFacts(body string) *secCompanyFacts {
	if body == "" || len(body) > maxJSONBodyBytes {
		return nil
	}
	var cf secCompanyFacts
	if jsonUnmarshalString(body, &cf) != nil {
		return nil
	}
	return &cf
}

func buildHiring(a *ATSSummary) *Hiring {
	h := &Hiring{OpenRoles: clampNonNeg(a.OpenRoles), Platform: cleanText(a.Platform, 40)}
	for _, u := range a.BoardURLs {
		if s := extract.SanitizeSchemaHTTPSURL(u, ""); s != "" && !containsFold(h.BoardURLs, s) && len(h.BoardURLs) < maxListLen {
			h.BoardURLs = append(h.BoardURLs, s)
		}
	}
	h.Departments = cleanList(a.Departments, maxShortLen, maxListLen)
	h.Locations = cleanList(a.Locations, maxShortLen, maxListLen)
	h.SampleRoles = cleanList(a.SampleRoles, maxShortLen, maxListLen)
	if h.OpenRoles == 0 && len(h.BoardURLs) == 0 && h.Platform == "" && len(h.Departments) == 0 && len(h.SampleRoles) == 0 {
		return nil
	}
	return h
}

func cleanList(in []string, maxLen, maxItems int) []string {
	var out []string
	for i, s := range in {
		if i >= 1000 || len(out) >= maxItems {
			break
		}
		if c := cleanText(s, maxLen); c != "" && !containsFold(out, c) {
			out = append(out, c)
		}
	}
	return out
}

var usStates = map[string]bool{}

func init() {
	for _, s := range strings.Fields("AL AK AZ AR CA CO CT DE FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY DC PR GU VI AS MP") {
		usStates[s] = true
	}
}

func secLocation(a secAddress) *Location {
	city := titleCaseASCII(cleanText(a.City, maxShortLen))
	code := strings.ToUpper(cleanText(a.StateOrCountry, 10))
	loc := &Location{City: city}
	if usStates[code] {
		loc.Region = code
		loc.Country = "United States"
	} else if desc := cleanText(a.StateOrCountryDescription, maxShortLen); desc != "" && !strings.EqualFold(desc, code) {
		loc.Country = desc
	}
	if loc.City == "" && loc.Country == "" {
		return nil
	}
	return loc
}

func titleCaseASCII(s string) string {
	if s == "" || s != strings.ToUpper(s) {
		return s
	}
	b := []byte(strings.ToLower(s))
	up := true
	for i, c := range b {
		if up && c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
		up = c == ' ' || c == '-' || c == '.'
	}
	return string(b)
}

func cleanTicker(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" || len(s) > 12 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			return ""
		}
	}
	return s
}

func wdMonolingual(e *wdEntity, prop string) string {
	if e == nil {
		return ""
	}
	c := selectClaim(e.Claims[prop])
	if c == nil {
		return ""
	}
	var v struct {
		Text string `json:"text"`
	}
	if jsonUnmarshalRaw(c.Mainsnak.Datavalue.Value, &v) != nil {
		return ""
	}
	return v.Text
}

func commonsFileURL(file string) string {
	file = strings.TrimSpace(file)
	if file == "" || len(file) > 240 || strings.ContainsAny(file, "/\\") {
		return ""
	}
	return extract.SanitizeSchemaHTTPSURL("https://commons.wikimedia.org/wiki/Special:FilePath/"+
		url.PathEscape(strings.ReplaceAll(file, " ", "_")), "")
}

func plausibleYear(y int) bool { return y >= 1000 && y <= 2100 }

func leadingYear(s string) int {
	if len(s) < 4 || !allDigits(s[:4]) {
		return 0
	}
	y, _ := strconv.Atoi(s[:4])
	return y
}

func formatDateKey(y, key int) string {
	mo, d := (key/100)%100, key%100
	if mo < 1 || mo > 12 {
		return strconv.Itoa(y)
	}
	if d < 1 {
		return strconv.Itoa(y) + "-" + pad2(mo)
	}
	return strconv.Itoa(y) + "-" + pad2(mo) + "-" + pad2(d)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func clampNonNeg(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// titleBrand returns the leading segment of a page title ("Acme | Payments" -> "Acme").
func titleBrand(t string) string {
	for _, sep := range []string{" | ", " - ", " – ", " — ", ": ", " · "} {
		if i := strings.Index(t, sep); i > 0 {
			t = t[:i]
		}
	}
	return strings.TrimSpace(t)
}
