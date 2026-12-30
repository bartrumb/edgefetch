package jobs

import (
	"fmt"
	"slices"
	"strings"
)

const domainsAtOnce = 4

var reWorkdayTenantHost = newLazyRegexp(`(?i)^([a-z0-9-]+)\.(wd[0-9]+)\.myworkday(?:jobs|site)\.com$`)

// workdayTenant is the tenant of a Workday careers host, lowercased, or "".
func workdayTenant(host string) string {
	if m := reWorkdayTenantHost.FindStringSubmatch(host); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func (c *call) discoverDomains() {
	for group := range slices.Chunk(c.in.domains, domainsAtOnce) {
		c.turn.all(len(group), func(i int) {
			d := &domainSearch{call: c, domain: group[i]}
			if tenant := workdayTenant(group[i]); tenant != "" {
				d.readWorkdayTenant(tenant)
			} else {
				d.run()
			}
		})
	}
}

// careersPageBoards reads a first-party page and returns the job boards it links to.
func (c *call) careersPageBoards(url string) (*PageReply, []DiscoveredATSBoard) {
	req := c.plainPage(url, "markdown", "rawHtml", "links")
	req.OnlyMainContent, req.MaxChars = boolPtr(false), 24000
	reply := c.page(req)
	if !reply.good() {
		return reply, nil
	}
	final := reply.FinalURL
	if final == "" {
		final = url
	}
	return reply, DiscoverATSBoardsFromHTML(DiscoverBoardsParams{
		SourceURL: url, FinalURL: final, RawHTML: reply.HTML, Links: reply.Links[:min(len(reply.Links), 500)],
	})
}

// domainSearch looks for the job boards of one company domain.
type domainSearch struct {
	*call
	domain string
	slug   string
	tried  []string
	found  []*DiscoveredATSBoard
	// challenged are guessed boards that answered with a bot challenge: neither a board nor proof that there is none.
	challenged   []string
	overBudget   bool
	searchFailed bool
}

type boardGuess struct{ platform, slug, url string }

func (d *domainSearch) add(b DiscoveredATSBoard) {
	b.Domain = d.domain
	d.found = append(d.found, &b)
	d.boards = append(d.boards, &b)
	d.candidates.add(b.BoardURL)
}

func (d *domainSearch) failure() ATSBoardStatus {
	switch {
	case d.overBudget:
		return BoardStatusBudgetExhausted
	case len(d.challenged) > 0:
		return BoardStatusChallenged
	}
	return BoardStatusNotFound
}

func (d *domainSearch) guessPage(url string) PageRequest {
	req := d.plainPage(url, "markdown", "links")
	req.ATSLiteBoard = true
	return req
}

// readWorkdayTenant tries the known and the usual site names of a Workday host the caller named.
func (d *domainSearch) readWorkdayTenant(tenant string) {
	owner := d.in.company
	if owner == "" {
		owner = tenant
	}
	var guesses stringSet
	for _, u := range d.knownBoards(owner) {
		if urlHost(u) == d.domain {
			guesses.add(u)
		}
	}
	title, upper := strings.ToUpper(tenant[:1])+tenant[1:], strings.ToUpper(tenant)
	for _, site := range []string{"External", title, title + "ExternalCareerSite", upper + "ExternalCareerSite", tenant} {
		guesses.add("https://" + d.domain + "/" + site)
	}
	for _, url := range guesses.list {
		d.tried = append(d.tried, url)
		reply := d.page(d.guessPage(url))
		if reply.overBudget() {
			d.overBudget = true
			break
		}
		if reply.Outcome == "challenge" {
			d.challenged = append(d.challenged, url)
			break // the other guesses are on the same host
		}
		if !reply.good() || len(reply.Jobs)+len(reply.Links) == 0 {
			continue
		}
		site := ""
		if u, ok := parseStrictURL(url); ok {
			if parts := splitCleanPathSegments(u.EscapedPath()); len(parts) > 0 {
				site = parts[len(parts)-1]
			}
		}
		d.add(DiscoveredATSBoard{
			Platform: "workday", Slug: tenant + "/" + site, BoardURL: url,
			DiscoveredFrom: "direct-ats-domain:" + d.domain, BoardStatus: BoardStatusOK,
		})
		if len(reply.Jobs) > 0 {
			d.saveKnownBoards(owner, []KnownBoard{{URL: url, Platform: "workday"}})
		}
		return
	}
	d.boards = append(d.boards, &DiscoveredATSBoard{
		Domain: d.domain, Platform: "workday", Slug: tenant, DiscoveredFrom: "none", BoardStatus: d.failure(), Tried: d.tried,
	})
}

var reCareersPath = newLazyRegexp(`(?i)^/careers(?:/|$)`)

// run reads the domain's careers pages, then guesses boards from its name, then searches the web for one.
func (d *domainSearch) run() {
	brand := ExtractRegistrableBrandInfo(d.domain)
	d.slug, _, _ = strings.Cut(d.domain, ".")
	if brand != nil {
		d.slug = brand.SLD
	}
	d.slug = strings.ToLower(d.slug)
	canGuess, guessed := IsValidATSSlug(d.slug), false
	for _, path := range []string{"/careers", "/jobs", "/about/careers"} {
		url := "https://" + d.domain + path
		d.tried = append(d.tried, url)
		reply, boards := d.careersPageBoards(url)
		if reply.overBudget() {
			d.overBudget = true
			break
		}
		if !reply.good() {
			continue
		}
		if len(boards) > 0 {
			for _, b := range boards {
				d.add(b)
			}
			return
		}
		final := reply.FinalURL
		if final == "" {
			final = url
		}
		u, ok := parseStrictURL(final)
		stayed := ok && reCareersPath.MatchString(u.EscapedPath())
		if path == "/careers" && brand != nil && brand.TLD == "com" && stayed && reply.ContentState != "soft_404" && canGuess && !d.overBudget {
			guessed = true
			if d.tryGuesses(d.commonGuesses()); len(d.found) > 0 || d.overBudget {
				// A call that ran out of budget here reports no entry for the domain.
				return
			}
		}
	}
	if canGuess && !d.overBudget {
		if !guessed {
			d.tryGuesses(d.commonGuesses())
		}
		if len(d.found) == 0 && !d.overBudget {
			d.tryGuesses(d.workdayGuesses())
		}
		if len(d.found) == 0 {
			d.searchBoards()
		}
	}
	if len(d.found) == 0 {
		d.reportNotFound()
	}
}

func (d *domainSearch) commonGuesses() []boardGuess {
	return []boardGuess{
		{"greenhouse", d.slug, "https://boards.greenhouse.io/" + d.slug},
		{"ashby", d.slug, "https://jobs.ashbyhq.com/" + d.slug},
		{"lever", d.slug, "https://jobs.lever.co/" + d.slug},
		{"smartrecruiters", d.slug, "https://jobs.smartrecruiters.com/" + d.slug},
	}
}

func (d *domainSearch) workdayGuesses() []boardGuess {
	var out []boardGuess
	for _, site := range []string{strings.ToUpper(d.slug) + "ExternalCareerSite", "External"} {
		for _, shard := range []string{"wd5", "wd1"} {
			out = append(out, boardGuess{"workday", d.slug + "/" + site, "https://" + d.slug + "." + shard + ".myworkdayjobs.com/" + site})
		}
	}
	return out
}

func (d *domainSearch) tryGuesses(guesses []boardGuess) {
	for _, g := range guesses {
		d.tried = append(d.tried, g.url)
	}
	replies := make([]*PageReply, len(guesses))
	d.turn.all(len(guesses), func(i int) {
		replies[i] = d.page(d.guessPage(guesses[i].url))
		d.overBudget = d.overBudget || replies[i].overBudget()
		if replies[i].Outcome == "challenge" {
			d.challenged = append(d.challenged, guesses[i].url)
		}
	})
	for i, g := range guesses {
		reply := replies[i]
		if !reply.good() {
			if !reply.overBudget() {
				d.failedProbes[boardKeyOf(g.url)] = true
			}
			continue
		}
		if slices.ContainsFunc(d.found, func(b *DiscoveredATSBoard) bool { return b.Platform == g.platform }) {
			continue
		}
		listed := len(reply.Jobs) > 0 || slices.ContainsFunc(reply.Links, func(l string) bool {
			return strings.HasPrefix(strings.ToLower(l), cleanURLKey(g.url)+"/")
		})
		if g.platform == "smartrecruiters" {
			listed = len(ParseSmartRecruitersBoardScrape(g.url, reply.Markdown, reply.HTML, reply.Links)) > 0
		}
		if listed {
			d.add(DiscoveredATSBoard{
				Platform: g.platform, Slug: g.slug, BoardURL: g.url, DiscoveredFrom: "slug-probe:" + d.domain, BoardStatus: BoardStatusOK,
			})
		}
	}
}

// boardKeyOf is the key of the board a URL belongs to, or the cleaned URL when it is not on a known host.
func boardKeyOf(url string) string {
	if info := ClassifyFullBoardKey(url); info != nil {
		return info.Key
	}
	return cleanURLKey(url)
}

func (d *domainSearch) searchBoards() {
	d.tried = append(d.tried, "search:ats:"+d.domain)
	reply := d.webSearch(WebSearchRequest{
		Query: `(site:myworkdayjobs.com OR site:job-boards.greenhouse.io OR site:boards.greenhouse.io OR site:jobs.ashbyhq.com OR ` +
			`site:jobs.lever.co OR site:apply.workable.com OR site:jobs.smartrecruiters.com OR site:icims.com) "` + d.slug + `"`,
		MaxResults: 10, Mode: d.opts.SearchMode,
	})
	if reply.backendDown() {
		d.searchFailed = true
		if !slices.Contains(d.sourceWarnings, FallbackSearchWarningBackendUnavailable) {
			d.sourceWarnings = append(d.sourceWarnings, FallbackSearchWarningBackendUnavailable)
		}
		return
	}
	var links []string
	for _, h := range reply.Hits {
		if u := trimSpaceJS(h.URL); strings.HasPrefix(u, "https://") {
			links = append(links, u)
		}
	}
	name := reNotSlugChars.ReplaceAllString(d.slug, "")
	if len(links) == 0 || name == "" {
		return
	}
	for _, b := range DiscoverATSBoardsFromHTML(DiscoverBoardsParams{SourceURL: "search:" + d.domain, Links: links[:min(len(links), 500)]}) {
		root, _, _ := strings.Cut(b.Slug, "/")
		if MatchesATSTenantSlugAgainstToken(root, name, TenantSlugMatchOptions{}) {
			d.add(b)
		}
	}
}

func (d *domainSearch) reportNotFound() {
	slug := d.slug
	if slug == "" {
		slug = d.domain
	}
	d.boards = append(d.boards, &DiscoveredATSBoard{
		Domain: d.domain, Platform: "unknown", Slug: slug, DiscoveredFrom: "none", BoardStatus: d.failure(), Tried: d.tried,
	})
	switch {
	case d.overBudget && d.pages.noTime:
		d.note(fmt.Sprintf(`Time budget (%d s) reached before completing ATS board discovery for "%s".`, d.budgetSeconds(), d.domain))
	case d.overBudget:
		d.note(fmt.Sprintf(`Scrape budget (%d) exhausted before completing ATS board discovery for "%s".`, MaxPagesPerCall, d.domain))
	case len(d.challenged) > 0:
		d.note(fmt.Sprintf(`No ATS job board confirmed for "%s": %d of %d candidates answered with a bot challenge, so a board may exist there.`,
			d.domain, len(d.challenged), len(d.tried)))
	case d.searchFailed:
		d.note(fmt.Sprintf(`No ATS job board confirmed for "%s": the ATS web search backend was unavailable after probing %d candidates.`,
			d.domain, len(d.tried)))
	default:
		d.note(fmt.Sprintf(`No ATS job board discovered for "%s" after probing %d candidates.`, d.domain, len(d.tried)))
	}
}
