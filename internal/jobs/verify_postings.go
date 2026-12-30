package jobs

import (
	"fmt"
	"slices"
	"strings"
)

const maxVerifyURLs = 100

// VerifiedPosting says whether one saved posting is still open.
type VerifiedPosting struct {
	URL              string                `json:"url"`
	Status           VerifiedPostingStatus `json:"status"`
	Reason           string                `json:"reason,omitempty"`
	Platform         string                `json:"platform,omitempty"`
	Slug             string                `json:"slug,omitempty"`
	ResolvedBoardURL string                `json:"resolvedBoardUrl,omitempty"`
	BoardStatus      ATSBoardStatus        `json:"boardStatus,omitempty"`
	SimilarOpenRoles []SimilarRole         `json:"similarOpenRoles,omitempty"`
}

// verifyURLs returns the postings to check, and whether the payload asks for a check at all.
func verifyURLs(payload map[string]any) ([]string, bool) {
	isList := func(v any) bool {
		switch v.(type) {
		case []any, []string:
			return true
		}
		return false
	}
	var raw any
	switch {
	case isList(payload["verify"]):
		raw = payload["verify"]
	case payload["mode"] != "verify":
		return nil, false
	case isList(payload["urls"]):
		raw = payload["urls"]
	}
	var urls []string
	for _, v := range firstItems(raw, maxVerifyURLs) {
		if s, ok := v.(string); ok && lenUTF16(s) <= 2048 && strings.HasPrefix(trimSpaceJS(s), "https://") {
			urls = append(urls, trimSpaceJS(s))
		}
	}
	return urls, true
}

// openBoard is one board as the postings to check see it.
type openBoard struct {
	status  ATSBoardStatus
	problem string
	// slug and url are set when the board was found under another spelling of its name.
	slug, url string
	// partial is set when the board lists more postings than were read.
	partial bool
	links   []string // lowercased
	roles   []SimilarRole
}

type postingCheck struct {
	url      string
	identity *ATSPostingIdentity
}

func (p postingCheck) boardKey() string {
	return p.identity.Platform + ":" + strings.ToLower(p.identity.Slug)
}

func (c *call) verifyPage(url string, formats ...string) *PageReply {
	target, _ := c.opts.Payload["target"].(string)
	site, _ := c.opts.Payload["site"].(string)
	return c.page(PageRequest{
		URL: url, RenderMode: "auto", Ephemeral: true, ATSLiteBoard: true, Formats: formats, Target: target, Site: site,
	})
}

// verify checks saved postings against the boards they belong to, reading each board once.
func (c *call) verify(urls []string) CallResult {
	if len(urls) == 0 {
		return CallResult{Status: 400, Mode: "verify", Body: inputProblem("missing_verify_urls",
			"Provide one or more `https://` posting URLs in `verify` (or `mode: \"verify\", urls: [...]`).")}
	}
	checks := make([]postingCheck, len(urls))
	var order []postingCheck
	boards := map[string]*openBoard{}
	for i, u := range urls {
		checks[i] = postingCheck{url: u, identity: ParseATSPostingIdentity(u)}
		if checks[i].identity != nil {
			if _, seen := boards[checks[i].boardKey()]; !seen {
				boards[checks[i].boardKey()] = nil
				order = append(order, checks[i])
			}
		}
	}
	for pair := range slices.Chunk(order, 2) {
		replies := make([]*PageReply, len(pair))
		c.turn.all(len(pair), func(i int) { replies[i] = c.verifyPage(pair[i].identity.BoardURL, "markdown", "links") })
		for i, p := range pair {
			boards[p.boardKey()] = c.settleBoard(p.identity, replies[i])
		}
	}
	results := make([]VerifiedPosting, 0, len(checks))
	for _, check := range checks {
		if check.identity == nil {
			c.recoverIdentity(&check, boards)
		}
		if check.identity == nil {
			results = append(results, c.verifyPageItself(check.url))
		} else {
			results = append(results, c.verifyOnBoard(check, boards[check.boardKey()]))
		}
	}
	body := map[string]any{"ok": true, "mode": "verify", "boardsFetched": len(order), "checked": len(results), "results": results}
	if c.pages.noBudget {
		body["budgetExhausted"] = true
		body["notes"] = []string{fmt.Sprintf("Scrape budget (%d) exhausted before all postings could be verified.", MaxPagesPerCall)}
	}
	return CallResult{
		Status: 200, Body: body, Mode: "verify", BoardsDiscovered: len(order), JobsReturned: len(results), AdapterIDs: c.adapters.list,
	}
}

// settleBoard reads a board reply, and tries other spellings when a name with spaces did not lead to the board.
func (c *call) settleBoard(id *ATSPostingIdentity, reply *PageReply) *openBoard {
	board := c.readOpenBoard(id.BoardURL, id.Platform, reply)
	if board.status != BoardStatusWrongSlug && board.status != BoardStatusBlockedOrDown {
		return board
	}
	for _, alt := range BuildCompactSlugFallbackBoards(id.Platform, id.Slug) {
		other := c.readOpenBoard(alt.BoardURL, id.Platform, c.verifyPage(alt.BoardURL, "markdown", "links"))
		if other.status == BoardStatusOK || other.status == BoardStatusEmptyBoard {
			other.slug, other.url = alt.Slug, alt.BoardURL
			return other
		}
	}
	return board
}

func (c *call) readOpenBoard(url, platform string, r *PageReply) *openBoard {
	if !r.good() {
		b := &openBoard{status: boardStatusOfFailure(url, r), problem: "board_blocked_or_down"}
		switch {
		case r.overBudget():
			b.problem = "budget_exhausted"
		case r.timedOut():
			b.problem = "timeout"
		case b.status == BoardStatusWrongSlug:
			b.problem = "unresolved_slug"
		case b.status == BoardStatusChallenged:
			b.problem = "bot_challenge"
		}
		return b
	}
	b := &openBoard{}
	for _, j := range r.Jobs {
		if j.Title != "" && j.URL != "" {
			b.roles = append(b.roles, SimilarRole{Title: j.Title, URL: j.URL})
		}
	}
	if len(b.roles) == 0 {
		for _, rec := range r.Records {
			title, hasTitle := rec["title"].(string)
			if u, hasURL := rec["url"].(string); hasTitle && hasURL {
				b.roles = append(b.roles, SimilarRole{Title: title, URL: u})
			}
		}
	}
	boardInfo := ClassifyFullBoardKey(url)
	uniquePostingLinks := map[string]struct{}{}
	for _, l := range r.Links {
		low := strings.ToLower(l)
		b.links = append(b.links, low)
		if isBoardPostingLink(l, platform, boardInfo) {
			uniquePostingLinks[low] = struct{}{}
		}
	}
	for _, role := range b.roles {
		low := strings.ToLower(role.URL)
		b.links = append(b.links, low)
		uniquePostingLinks[low] = struct{}{}
	}
	postingLinkCount := max(len(b.roles), len(uniquePostingLinks))
	b.status = ClassifyATSBoardStatus(ClassifyBoardStatusParams{
		HTTPStatus: r.Status, RequestedURL: url, FinalURL: r.FinalURL, ContentState: r.ContentState, JobCount: postingLinkCount,
	})
	if b.status == BoardStatusWrongSlug {
		b.problem = "unresolved_slug"
	} else if b.status == BoardStatusBlockedOrDown {
		b.problem = "board_blocked_or_down"
	}
	if id := firstNonEmpty(adapterOf(url, r), platform); id != "" {
		c.adapters.add(id)
	}
	allLinked := r.Total != nil && postingLinkCount >= *r.Total && r.ExtractorID != "workday-board" && r.ExtractorID != "icims"
	b.partial = r.Truncated && !allLinked
	return b
}

var genericATSNavSlugs = map[string]bool{
	"about": true, "accessibility": true, "application": true, "apply": true, "blog": true,
	"careers": true, "contact": true, "cookie-policy": true, "cookies": true, "faq": true,
	"feed": true, "help": true, "home": true, "jobs": true, "legal": true, "login": true,
	"logout": true, "press": true, "privacy": true, "privacy-policy": true, "rss": true,
	"search": true, "security": true, "sign-in": true, "sign-up": true, "signin": true,
	"signup": true, "sitemap": true, "status": true, "support": true, "terms": true,
	"terms-of-service": true,
}

func isBoardPostingLink(link, boardPlatform string, boardInfo *FullBoardKeyInfo) bool {
	id := ParseATSPostingIdentity(link)
	if id == nil {
		return false
	}
	if boardPlatform != "" && id.Platform != boardPlatform {
		return false
	}
	if boardInfo != nil && boardInfo.Slug != "" && !strings.EqualFold(id.Slug, boardInfo.Slug) {
		return false
	}
	if genericATSNavSlugs[strings.ToLower(strings.TrimSpace(id.PostingID))] {
		return false
	}
	return true
}

var (
	reAnyJSSpace     = newLazyRegexp(`[` + jsSpace + `]`)
	reHostAndSegment = newLazyRegexp(`//([^/]+)/[^/]+`)
)

// recoverIdentity handles a posting whose company name has spaces: without them, the URL may name a real board.
func (c *call) recoverIdentity(check *postingCheck, boards map[string]*openBoard) {
	_, slug, known := IsKnownATSPostingHostWithUnresolvedSlug(check.url)
	if !known || !reAnyJSSpace.MatchString(slug) {
		return
	}
	compact := strings.ToLower(reJSSpaces.ReplaceAllString(slug, ""))
	at := reHostAndSegment.FindStringSubmatchIndex(check.url)
	if at == nil {
		return
	}
	rewritten := check.url[:at[0]] + "//" + check.url[at[2]:at[3]] + "/" + compact + check.url[at[1]:]
	if rewritten == check.url {
		return
	}
	if check.identity = ParseATSPostingIdentity(rewritten); check.identity == nil {
		return
	}
	if _, read := boards[check.boardKey()]; !read {
		id := check.identity
		boards[check.boardKey()] = c.readOpenBoard(id.BoardURL, id.Platform, c.verifyPage(id.BoardURL, "markdown", "links"))
	}
}

func isLiveContentState(state string) bool {
	switch state {
	case "closed_posting", "soft_404", "temporarily_unavailable", "login_wall", "empty_shell":
		return false
	}
	return true
}

func matchesPostingLink(link, self, id string) bool {
	if strings.TrimRight(link, "/") == self || strings.HasSuffix(link, "="+id) {
		return true
	}
	needle := "/" + id
	for idx := 0; idx < len(link); {
		pos := strings.Index(link[idx:], needle)
		if pos < 0 {
			return false
		}
		end := idx + pos + len(needle)
		if end == len(link) || link[end] == '/' || link[end] == '?' || link[end] == '#' {
			return true
		}
		idx = end
	}
	return false
}

// verifyPageItself checks a posting that belongs to no known board by opening it.
func (c *call) verifyPageItself(url string) VerifiedPosting {
	platform, slug, unresolved := IsKnownATSPostingHostWithUnresolvedSlug(url)
	r := c.verifyPage(url, "markdown")
	out := VerifiedPosting{URL: url, Status: PostingStatusUnknown}
	reason := func(other string) string {
		if unresolved {
			return "unresolved_slug"
		}
		return other
	}
	gone := func(status int) bool { return status == 404 || status == 410 }
	switch {
	case r.overBudget():
		out.Reason, out.BoardStatus = "budget_exhausted", BoardStatusBudgetExhausted
	case r.timedOut():
		out.Reason = reason("timeout")
	case gone(r.Status) || (r.PageStatus != nil && gone(*r.PageStatus)) || r.ContentState == "closed_posting" ||
		r.ContentState == "soft_404" || closedByDowngrade(url, r):
		out.Status = PostingStatusClosed
		if unresolved {
			out.Status, out.Reason, out.Platform, out.Slug = PostingStatusBoardGone, "unresolved_slug", platform, slug
		}
	case r.good() && isLiveContentState(r.ContentState):
		out.Status = PostingStatusLive
		if r.ExtractorID != "" {
			c.adapters.add(r.ExtractorID)
		}
	case r.ContentState == "temporarily_unavailable" || r.ContentState == "login_wall":
		out.Reason = reason(r.ContentState)
		if unresolved {
			out.Platform, out.Slug = platform, slug
		}
	default:
		out.Reason = reason("fetch_failed")
		if unresolved {
			out.Platform, out.Slug = platform, slug
		}
	}
	return out
}

func redirectedToBoardRoot(check postingCheck, b *openBoard, r *PageReply) bool {
	if r == nil || r.FinalURL == "" {
		return false
	}
	if ParseATSPostingIdentity(r.FinalURL) != nil {
		return false
	}
	finalNoQuery := r.FinalURL
	if i := strings.IndexAny(finalNoQuery, "?#"); i >= 0 {
		finalNoQuery = finalNoQuery[:i]
	}
	fk := cleanURLKey(finalNoQuery)
	if (b != nil && b.url != "" && fk == cleanURLKey(b.url)) ||
		(check.identity != nil && check.identity.BoardURL != "" && fk == cleanURLKey(check.identity.BoardURL)) {
		return true
	}
	if check.identity != nil {
		if fb := ClassifyFullBoardKey(r.FinalURL); fb != nil && fb.Platform == check.identity.Platform &&
			(strings.EqualFold(fb.Slug, check.identity.Slug) || (b != nil && b.slug != "" && strings.EqualFold(fb.Slug, b.slug))) {
			return true
		}
	}
	return false
}

func (c *call) verifyOnBoard(check postingCheck, b *openBoard) VerifiedPosting {
	out := VerifiedPosting{URL: check.url, Status: PostingStatusUnknown, Platform: check.identity.Platform, Slug: firstNonEmpty(b.slug, check.identity.Slug)}
	switch b.status {
	case BoardStatusBlockedOrDown, BoardStatusChallenged, BoardStatusBudgetExhausted:
		out.Reason, out.ResolvedBoardURL = firstNonEmpty(b.problem, "board_blocked_or_down"), b.url
		if b.status == BoardStatusBudgetExhausted {
			out.Reason, out.BoardStatus = "budget_exhausted", BoardStatusBudgetExhausted
		} else if reAnyJSSpace.MatchString(check.identity.Slug) {
			out.Reason = "unresolved_slug"
		}
		return out
	case BoardStatusWrongSlug:
		out.Status, out.Reason = PostingStatusBoardGone, "unresolved_slug"
		return out
	}
	id, self := strings.ToLower(check.identity.PostingID), cleanURLKey(check.url)
	if slices.ContainsFunc(b.links, func(l string) bool {
		return matchesPostingLink(l, self, id)
	}) {
		out.Status, out.ResolvedBoardURL = PostingStatusLive, b.url
		return out
	}
	if b.partial {
		r := c.verifyPage(check.url, "markdown")
		gone := func(status int) bool { return status == 404 || status == 410 }
		switch {
		case r.overBudget():
			out.Reason, out.BoardStatus = "budget_exhausted", BoardStatusBudgetExhausted
			return out
		case r.timedOut():
			out.Reason = "timeout"
			return out
		case gone(r.Status) || (r.PageStatus != nil && gone(*r.PageStatus)) || r.ContentState == "closed_posting" ||
			r.ContentState == "soft_404" || closedByDowngrade(check.url, r) || redirectedToBoardRoot(check, b, r):
			// Confirmed closed or removed; fall through to return PostingStatusClosed.
		case r.good() && isLiveContentState(r.ContentState):
			if adapter := adapterOf(check.url, r); adapter != "" {
				c.adapters.add(adapter)
			}
			out.Status = PostingStatusLive
			return out
		case r.ContentState == "temporarily_unavailable" || r.ContentState == "login_wall" || r.ContentState == "empty_shell":
			out.Reason = r.ContentState
			return out
		default:
			out.Reason = "fetch_failed"
			return out
		}
	}
	out.Status, out.ResolvedBoardURL = PostingStatusClosed, b.url
	if len(b.roles) > 0 && len(check.identity.RoleTokens) > 0 {
		out.SimilarOpenRoles = FindSimilarRoles(b.roles[:min(len(b.roles), 500)], check.identity.RoleTokens[:min(len(check.identity.RoleTokens), 32)])
	}
	return out
}
