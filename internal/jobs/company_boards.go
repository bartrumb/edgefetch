package jobs

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// companyScope is what the call knows about the company it is limited to: the names its job boards may go by.
type companyScope struct {
	tokens    stringSet // accepted board names
	segmented stringSet // hyphenated spellings of a name with several words
	confirmed []string  // boards already tied to the company, as cleaned URLs
	slug      string    // the company's name as a board slug, or ""
	words     []string
}

var reSlugLikeName = newLazyRegexp(`^[a-z0-9_-]{2,128}$`)

func nameWords(name string) []string {
	return reAlnumWords.FindAllString(strings.ToLower(NormalizeDottedCorporateAbbreviations(name)), -1)
}

func companyTokens(name string) []string {
	if name == "" {
		return nil
	}
	return ExpandCompanyFilterTokens(sliceUTF16Max(name, 512))
}

func boardRootSlug(slug string) string {
	root, _, _ := strings.Cut(slug, "/")
	return reNotSlugChars.ReplaceAllString(strings.ToLower(root), "")
}

func usableBoard(b *DiscoveredATSBoard) bool {
	return b.BoardStatus != BoardStatusNotFound && b.BoardStatus != BoardStatusBudgetExhausted
}

func (c *call) buildScope() companyScope {
	var s companyScope
	if tokens := companyTokens(c.in.company); len(tokens) > 0 && IsValidATSSlug(tokens[0]) {
		s.slug = tokens[0]
	}
	if c.in.company != "" {
		s.words = nameWords(c.in.company)
		s.tokens.add(c.in.company)
		s.tokens.add(companyTokens(c.in.company)...)
	}
	for _, name := range append([]string{c.in.company}, c.in.domains...) {
		if words := nameWords(name); len(words) >= 2 && len(words) <= 4 {
			s.segmented.add(strings.Join(words, "-"))
		}
		if low := strings.ToLower(trimSpaceJS(name)); reSlugLikeName.MatchString(low) && strings.ContainsAny(low, "-_") {
			s.segmented.add(strings.ReplaceAll(low, "_", "-"))
		}
	}
	for _, d := range c.in.domains {
		s.tokens.add(d)
		if tenant := workdayTenant(d); tenant != "" {
			s.tokens.add(tenant)
		}
		s.tokens.add(companyTokens(d)...)
	}
	for _, b := range c.boards {
		if root := boardRootSlug(b.Slug); usableBoard(b) && root != "" {
			s.tokens.add(root)
		}
		if b.BoardURL != "" {
			s.confirmed = append(s.confirmed, cleanURLKey(b.BoardURL))
		}
	}
	return s
}

// inScope reports whether a board or posting may belong to the company the call is limited to.
func (c *call) inScope(url string) bool {
	if !c.in.scoped || len(c.scope.tokens.list) == 0 {
		return true
	}
	return MatchesScopedATSCandidateURL(url, true, c.scope.tokens.list, c.scope.segmented.list, c.scope.confirmed, c.in.company)
}

func (c *call) addDiscovered(domain string, boards []DiscoveredATSBoard) {
	for _, b := range boards {
		b.Domain = domain
		c.boards = append(c.boards, &b)
		c.candidates.add(b.BoardURL)
	}
}

// readCareersPages finds the board of a company given by name through its own careers page, so a board of the same name
// on another job-board host is not taken for it.
func (c *call) readCareersPages() {
	if c.in.company == "" || len(c.in.domains) > 0 || c.in.boardOffset != 0 {
		return
	}
	domains := CompanyCareersDomains(c.in.company)
	for _, d := range domains[:min(len(domains), 2)] {
		for _, path := range []string{"/careers", "/jobs"} {
			reply, boards := c.careersPageBoards("https://" + d + path)
			if reply.overBudget() {
				return
			}
			if len(boards) > 0 {
				c.addDiscovered(d, boards)
				c.careersHit = true
				c.sources.add("careers_page")
				return
			}
		}
	}
}

// readGivenPages adds the pages the call was told to read: job-board pages as they are, and for any other page the
// boards it links to, or the page itself when it links to none.
func (c *call) readGivenPages() {
	for _, url := range c.opts.Pages {
		if ResolveATSPreFetchSpec(url) == nil && ClassifyFullBoardKey(url) == nil {
			if _, boards := c.careersPageBoards(url); len(boards) > 0 {
				c.addDiscovered(urlHost(url), boards)
				continue
			}
		}
		c.candidates.add(url)
	}
}

// companyBoardGuesses are the boards the company's name would have on common job-board hosts, except those already
// among the candidates.
func (c *call) companyBoardGuesses() []string {
	if c.in.company == "" || len(c.in.domains) > 0 || c.scope.slug == "" {
		return nil
	}
	slug, lower := c.scope.slug, strings.ToLower(c.scope.slug)
	have := map[string]bool{}
	haveSmartRecruiters := false
	for _, u := range c.candidates.list {
		if info := ClassifyFullBoardKey(u); info != nil && info.IsBoard {
			have[info.Key] = true
		}
		if org, _, ok := IsSmartRecruitersBoardURL(u); ok && strings.EqualFold(org, lower) {
			haveSmartRecruiters = true
		}
	}
	var out []string
	guess := func(platform, name, url string) {
		if !have[platform+":"+name] {
			out = append(out, url)
		}
	}
	if !haveSmartRecruiters {
		out = append(out, "https://jobs.smartrecruiters.com/"+c.companySlugAsWritten())
	}
	guess("greenhouse", lower, "https://boards.greenhouse.io/"+slug)
	guess("ashby", lower, "https://jobs.ashbyhq.com/"+slug)
	guess("lever", lower, "https://jobs.lever.co/"+slug)
	words := c.scope.words
	if len(words) < 2 || len(words) > 4 || slices.ContainsFunc(words, func(w string) bool { return len(w) < 2 }) {
		return out
	}
	if hyphenated := strings.Join(words, "-"); IsValidATSSlug(hyphenated) {
		guess("ashby", hyphenated, "https://jobs.ashbyhq.com/"+hyphenated)
		guess("greenhouse", hyphenated, "https://boards.greenhouse.io/"+hyphenated)
		guess("lever", hyphenated, "https://jobs.lever.co/"+hyphenated)
	}
	if spaced := strings.Join(words, " "); IsValidAshbySlug(spaced) {
		added := 0
		for _, name := range uniqueStrings([]string{reJSSpaces.ReplaceAllString(trimSpaceJS(c.in.company), " "), titleWords(words), spaced}) {
			if added < 2 && IsValidAshbySlug(name) {
				added++
				guess("ashby", spaced, "https://jobs.ashbyhq.com/"+EncodeURIComponent(name))
			}
		}
	}
	return out
}

func titleWords(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		switch w {
		case "ai", "us", "uk", "hq":
			out[i] = strings.ToUpper(w)
		default:
			if r, size := utf8.DecodeRuneInString(w); size > 0 {
				out[i] = string(unicode.ToUpper(r)) + w[size:]
			} else {
				out[i] = w
			}
		}
	}
	return strings.Join(out, " ")
}

var reNotSlugCharsAnyCase = newLazyRegexp(`[^A-Za-z0-9_-]+`)

// companySlugAsWritten keeps the caller's capitals when the name is otherwise the slug.
func (c *call) companySlugAsWritten() string {
	if written := reNotSlugCharsAnyCase.ReplaceAllString(c.in.company, ""); written != "" && strings.EqualFold(written, c.scope.slug) {
		return written
	}
	return c.scope.slug
}

// boardPage is the request for a candidate board or posting. Probing a board and reading it later ask for the same
// page, so it is fetched once.
func (c *call) boardPage(candidate, url string) PageRequest {
	req := c.plainPage(url, "markdown")
	_, _, isSmartRecruiters := IsSmartRecruitersBoardURL(candidate)
	if !isSmartRecruiters {
		req.RenderMode = "auto"
	}
	info := ClassifyFullBoardKey(candidate)
	isBoard := info != nil && info.IsBoard
	if isSmartRecruiters || isBoard || c.boardAt(candidate) != nil {
		req.Formats = []string{"markdown", "links"}
	}
	req.ATSLiteBoard = isBoard && strings.HasPrefix(info.Platform, "greenhouse")
	return req
}

// probeCompanyBoards reads the boards the company is known to use, and those its name suggests. A board that lists jobs
// holds every opening, so no web search is needed after one.
func (c *call) probeCompanyBoards() {
	if c.careersHit || c.in.company == "" || len(c.in.domains) > 0 || c.scope.slug == "" || c.in.boardOffset != 0 {
		return
	}
	known := c.knownBoards(c.in.company)
	urls := uniqueStrings(known, c.companyBoardGuesses())
	replies := make([]*PageReply, len(urls))
	c.turn.all(len(urls), func(i int) { replies[i] = c.page(c.boardPage(urls[i], urls[i])) })
	for i, u := range urls {
		if !replies[i].good() || len(replies[i].Jobs) == 0 {
			continue
		}
		c.candidates.add(u)
		c.directHit = true
		if slices.Contains(known, u) {
			c.sources.add("ats_known_board")
		}
	}
	if c.directHit {
		c.sources.add("ats_direct")
	}
}

var reSmartRecruitersPosting = newLazyRegexp(`(?i)^https://jobs\.smartrecruiters\.com/([A-Za-z0-9_.-]+)/`)

// addUnconfirmedCompanyBoards adds the guessed boards when no candidate is clearly the company's own.
func (c *call) addUnconfirmedCompanyBoards() {
	if c.in.company == "" || len(c.in.domains) > 0 || c.scope.slug == "" || c.careersHit {
		return
	}
	name := reNotSlugChars.ReplaceAllString(strings.ToLower(c.scope.slug), "")
	segmented := map[string]bool{}
	for _, s := range c.scope.segmented.list {
		segmented[s] = true
	}
	for _, u := range c.candidates.list {
		opts := TenantSlugMatchOptions{JobCompany: c.in.company, SegmentedTokens: segmented}
		root := ""
		if info := ClassifyFullBoardKey(u); info != nil {
			root, _, _ = strings.Cut(info.Slug, "/")
			if info.Platform == "ashby" {
				opts.Host, opts.AllowAshbySpaces = "jobs.ashbyhq.com", true
			}
		} else if org, _, ok := IsSmartRecruitersBoardURL(u); ok {
			root = org
		} else if m := reSmartRecruitersPosting.FindStringSubmatch(u); m != nil {
			root = m[1]
		}
		if root != "" && name != "" && MatchesATSTenantSlugAgainstToken(strings.ToLower(root), name, opts) {
			return
		}
	}
	c.candidates.add(c.companyBoardGuesses()...)
}
