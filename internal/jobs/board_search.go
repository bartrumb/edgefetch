package jobs

import (
	"fmt"
	"strings"
)

// searchOutcome counts the web searches for job boards.
type searchOutcome struct {
	ran      bool
	attempts int
	failures int
	hits     int
}

var (
	reJSSpaces        = newLazyRegexp(`[` + jsSpace + `]+`)
	reSearchOperators = newLazyRegexp(`["()]+`)
	reSiteOperator    = newLazyRegexp(`(?i)\bsite:`)
	reHyphens         = newLazyRegexp(`-+`)
)

var boardHostGroups = []string{
	"(site:job-boards.greenhouse.io OR site:boards.greenhouse.io OR site:jobs.ashbyhq.com)",
	"(site:jobs.lever.co OR site:myworkdayjobs.com OR site:jobs.smartrecruiters.com)",
	"(site:apply.workable.com OR site:jobs.gem.com OR site:ats.rippling.com)",
}

// cleanSearchTerm takes search operators out of the caller's words.
func cleanSearchTerm(s string, maxChars int) string {
	s = reSiteOperator.ReplaceAllString(reSearchOperators.ReplaceAllString(s, " "), " ")
	return sliceUTF16Max(trimSpaceJS(reJSSpaces.ReplaceAllString(s, " ")), maxChars)
}

func joinTerms(terms ...string) string {
	var out []string
	for _, t := range terms {
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " ")
}

// boardQueries are the web searches for job boards, and the words they look for. No words means nothing to search for.
func (c *call) boardQueries(query, company string) (queries []string, terms string) {
	quoted := ""
	if query != "" {
		quoted = `"` + query + `"`
		if lenUTF16(query) <= 100 && strings.Contains(query, "-") {
			plain := trimSpaceJS(reJSSpaces.ReplaceAllString(reHyphens.ReplaceAllString(query, " "), " "))
			if plain != "" && !strings.EqualFold(plain, query) {
				quoted = fmt.Sprintf(`("%s" OR "%s")`, query, plain)
			}
		}
	}
	remote := ""
	if c.in.wantsRemote() {
		remote = "remote"
	}
	if company != "" {
		company = `"` + company + `"`
	}
	terms = joinTerms(company, quoted, remote)
	for _, group := range boardHostGroups {
		queries = append(queries, trimSpaceJS(group+" "+terms))
	}
	if slug := c.scope.slug; slug != "" {
		var hosts []string
		for _, d := range c.in.domains {
			if workdayTenant(d) == strings.ToLower(slug) {
				hosts = append(hosts, "site:"+d)
			}
		}
		if len(hosts) == 0 {
			hosts = []string{"site:" + slug + ".wd5.myworkdayjobs.com", "site:" + slug + ".wd1.myworkdayjobs.com"}
		}
		queries = append(queries, trimSpaceJS(fmt.Sprintf("(site:jobs.smartrecruiters.com/%s OR %s) %s",
			slug, strings.Join(hosts, " OR "), joinTerms(quoted, remote))))
	}
	return queries, terms
}

func (c *call) searchAll(queries []string, maxResults int) []WebSearchReply {
	replies := make([]WebSearchReply, len(queries))
	c.turn.all(len(queries), func(i int) {
		replies[i] = c.webSearch(WebSearchRequest{Query: queries[i], MaxResults: maxResults, Mode: c.opts.SearchMode})
	})
	return replies
}

// searchForBoards asks the web search for boards and postings on known job-board hosts, unless the company's board is
// already found.
func (c *call) searchForBoards() {
	if c.resumed != nil || c.directHit || c.careersHit || (c.in.company == "" && len(c.in.domains)+len(c.opts.Pages) > 0) {
		return
	}
	query, company := cleanSearchTerm(c.in.query, 180), cleanSearchTerm(c.in.company, 100)
	queries, terms := c.boardQueries(query, company)
	if terms == "" {
		return
	}
	maxResults, maxCandidates := 10, min(40, max(30, c.in.limit*2))
	if c.in.postedWithinDays != nil {
		maxResults, maxCandidates = 15, min(40, max(35, c.in.limit*3))
	}
	replies := c.searchAll(queries, maxResults)
	c.search.ran = true
	if reJSSpaces.MatchString(query) && company == "" && answeredWithoutBoards(replies) {
		// No board has this exact title: look once more for the words in any order.
		remote := ""
		if c.in.wantsRemote() {
			remote = "remote"
		}
		var loose []string
		for _, group := range boardHostGroups {
			loose = append(loose, trimSpaceJS(group+" "+joinTerms(query, remote)))
		}
		replies = append(replies, c.searchAll(loose, maxResults)...)
	}
	found := false
	c.search.attempts += len(replies)
	for _, r := range replies {
		c.search.hits += len(r.Hits)
		if r.backendDown() {
			c.search.failures++
		}
		for _, h := range r.Hits {
			u := trimSpaceJS(h.URL)
			if strings.HasPrefix(u, "https://") && len(c.candidates.list) < maxCandidates && onKnownATSHost(u) && c.inScope(u) {
				c.candidates.add(u)
				found = true
			}
		}
	}
	if found {
		c.sources.add("ats_search")
	}
}

// answeredWithoutBoards reports that every search worked and none found a job board.
func answeredWithoutBoards(replies []WebSearchReply) bool {
	for _, r := range replies {
		if !r.answered() {
			return false
		}
		for _, h := range r.Hits {
			if u := trimSpaceJS(h.URL); strings.HasPrefix(u, "https://") && onKnownATSHost(u) {
				return false
			}
		}
	}
	return true
}

// sourceProblem says why a page that is a source of its own could not be used.
func sourceProblem(r *PageReply) string {
	if r.Blocked != "" {
		return r.Blocked
	}
	return fmt.Sprintf("status_%d", r.Status)
}

// readBuiltIn reads Built In's search page. It is asked for by name, because Built In's robots.txt refuses it.
func (c *call) readBuiltIn() {
	if !c.in.includeBuiltIn || c.in.query == "" || c.resumed != nil {
		return
	}
	onsite := c.in.remote != nil && !*c.in.remote
	path := "/remote"
	if onsite {
		path = ""
	}
	reply := c.page(PageRequest{
		URL: "https://builtin.com/jobs" + path + "?search=" + EncodeURIComponent(c.in.query), RenderMode: "auto", Ephemeral: true,
		Formats: []string{"markdown", "links"},
	})
	if reply.Status != 200 || reply.Markdown == "" {
		why := sourceProblem(reply)
		c.sourceFailures = append(c.sourceFailures, "builtin:"+why)
		c.sourceWarnings = append(c.sourceWarnings, "builtin_unavailable: "+why)
		return
	}
	c.sources.add("builtin")
	c.collected = append(c.collected, ParseBuiltInMarkdownCards(reply.Markdown, max(0, c.in.limit*2-len(c.collected)), onsite)...)
}

func (c *call) readPublicFeeds() {
	if !c.in.includePublicFeeds || c.resumed != nil {
		return
	}
	replies := make([]*PageReply, len(PublicJobFeeds))
	c.turn.all(len(PublicJobFeeds), func(i int) {
		replies[i] = c.page(PageRequest{
			URL: PublicJobFeeds[i].URL, RenderMode: "auto", Ephemeral: true, Formats: []string{"markdown"}, Target: c.in.target, Site: c.in.site,
		})
	})
	for i, feed := range PublicJobFeeds {
		if replies[i].good() && replies[i].Jobs != nil {
			c.sources.add("public_feed:" + feed.ID)
			c.collected = append(c.collected, replies[i].Jobs...)
			continue
		}
		why := sourceProblem(replies[i])
		c.sourceFailures = append(c.sourceFailures, "public_feed:"+feed.ID+":"+why)
		c.sourceWarnings = append(c.sourceWarnings, fmt.Sprintf("public_feed_unavailable: %s (%s)", feed.ID, why))
	}
}
