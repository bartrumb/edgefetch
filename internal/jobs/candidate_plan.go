package jobs

import (
	"slices"
	"strings"
)

// broadChunkPages is how many candidates one call of a search without a company reads. The rest go into a cursor.
const broadChunkPages = 6

// boardUse counts how a board shows up among the candidates.
type boardUse struct {
	info     *FullBoardKeyInfo
	postings int
	listed   bool
}

func isBoardPage(url string) bool {
	if info := ClassifyFullBoardKey(url); info != nil && info.IsBoard {
		return true
	}
	_, _, ok := IsSmartRecruitersBoardURL(url)
	return ok
}

// planCandidates splits the candidates into boards and single postings, and adds the boards of postings that were found
// without one. For a broad search it keeps a first part and puts the rest into a cursor.
func (c *call) planCandidates() (boards, postings []string) {
	if c.resumed != nil {
		for _, u := range slices.Concat(c.resumed.Boards, c.resumed.Postings) {
			if onKnownATSHost(u) {
				c.candidates.add(u)
			}
		}
		c.sources.add("ats_search_continuation")
	}
	var urls []string
	for _, u := range c.candidates.list {
		if c.inScope(u) {
			urls = append(urls, u)
		}
	}
	for _, u := range urls {
		switch {
		case isBoardPage(u):
			boards = append(boards, u)
		case !isGreenhouseErrorPage(u):
			postings = append(postings, u)
		}
	}
	boards = uniqueStrings(c.boardsOfPostings(urls), boards)
	if !c.in.scoped && len(boards)+len(postings) > broadChunkPages {
		nBoards := min(len(boards), broadChunkPages)
		nPostings := min(len(postings), broadChunkPages-nBoards)
		keep := func(rest []string) []string {
			return append([]string{}, rest[:min(len(rest), maxContinuationURLs)]...)
		}
		c.remaining = &continuation{Query: c.in.continuationQuery(), Boards: keep(boards[nBoards:]), Postings: keep(postings[nPostings:])}
		boards, postings = boards[:nBoards], postings[:nPostings]
	}
	c.candidatesDone = len(boards) + len(postings)
	return boards, postings
}

// isGreenhouseErrorPage reports the page Greenhouse shows for a board that does not exist.
func isGreenhouseErrorPage(url string) bool {
	info := ClassifyFullBoardKey(url)
	if info == nil || info.Platform != "greenhouse" {
		return false
	}
	u, ok := parseStrictURL(url)
	return ok && len(splitCleanPathSegments(u.EscapedPath())) == 1 && strings.EqualFold(u.Query().Get("error"), "true")
}

func (c *call) boardsOfPostings(urls []string) []string {
	uses := map[string]*boardUse{}
	var order []string
	var smartRecruiters stringSet
	for _, u := range urls {
		info := ClassifyFullBoardKey(u)
		if info == nil {
			if m := reSmartRecruitersPosting.FindStringSubmatch(u); m != nil && IsValidATSSlug(m[1]) {
				smartRecruiters.add(m[1])
			}
			continue
		}
		use := uses[info.Key]
		if use == nil {
			use = &boardUse{info: info}
			uses[info.Key] = use
			order = append(order, info.Key)
		}
		if info.IsBoard {
			use.listed = true
		} else {
			use.postings++
		}
	}
	var out []string
	for _, key := range order {
		use := uses[key]
		if use.listed || c.failedProbes[key] || !c.worthReadingBoard(key, use.postings) {
			continue
		}
		out = append(out, use.info.BoardURL)
		for _, alt := range BuildCompactSlugFallbackBoards(use.info.Platform, use.info.Slug) {
			if !c.failedProbes[boardKeyOf(alt.BoardURL)] {
				out = append(out, alt.BoardURL)
			}
		}
	}
	if c.in.scoped {
		for _, org := range smartRecruiters.list {
			board := "https://jobs.smartrecruiters.com/" + org
			known := slices.ContainsFunc(urls, func(u string) bool { return cleanURLKey(u) == strings.ToLower(board) })
			if !known && !c.failedProbes[strings.ToLower(board)] {
				out = append(out, board)
			}
		}
	}
	return out
}

// worthReadingBoard reports whether postings found by search justify reading their whole board.
func (c *call) worthReadingBoard(key string, postings int) bool {
	if c.in.scoped && postings >= 1 &&
		(!strings.HasPrefix(key, "workday:") || c.scope.slug == "" || strings.HasPrefix(key, "workday:"+strings.ToLower(c.scope.slug)+":")) {
		return true
	}
	return postings >= 2 && (strings.HasPrefix(key, "ashby:") || strings.HasPrefix(key, "rippling:") || strings.HasPrefix(key, "workday:"))
}

// capPostings limits single postings once the company's board was read: they only fill the places still free.
func (c *call) capPostings(postings []string) []string {
	if !c.in.scoped || (len(c.readBoards) == 0 && len(c.workdayBoards) == 0) {
		return postings
	}
	return postings[:min(len(postings), max(2, (c.in.limit-len(c.collected))*2))]
}

// tryRemainingCompanyBoards guesses more boards when nothing was read for the company.
func (c *call) tryRemainingCompanyBoards(boards, postings []string) {
	nothingRead := func() bool { return len(c.collected) == 0 && len(c.readBoards) == 0 && !c.pages.noBudget }
	if c.in.company == "" || len(c.in.domains) > 0 || !nothingRead() {
		return
	}
	tried := map[string]bool{}
	for _, u := range slices.Concat(boards, postings) {
		tried[cleanURLKey(u)] = true
	}
	read := func(urls []string) {
		var fresh []string
		for _, u := range urls {
			if !tried[cleanURLKey(u)] {
				fresh = append(fresh, u)
				c.candidates.add(u)
			}
		}
		c.readCandidates(fresh)
	}
	read(c.companyBoardGuesses())
	if c.scope.slug == "" || !nothingRead() {
		return
	}
	tenant, site := strings.ToLower(c.scope.slug), c.companySlugAsWritten()
	read(uniqueByCleanURL([]string{
		"https://" + tenant + ".wd5.myworkdayjobs.com/" + site,
		"https://" + tenant + ".wd1.myworkdayjobs.com/" + site,
		"https://" + tenant + ".wd5.myworkdayjobs.com/External",
		"https://" + tenant + ".wd1.myworkdayjobs.com/External",
	}))
}

func uniqueByCleanURL(urls []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, u := range urls {
		if key := cleanURLKey(u); !seen[key] {
			seen[key] = true
			out = append(out, u)
		}
	}
	return out
}
