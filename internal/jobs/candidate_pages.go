package jobs

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// workdayBoardRead is what was read of one Workday board: its requisitions, and how many rows match the search.
type workdayBoardRead struct {
	matched int
	reqIDs  map[string]bool
}

// detailCandidate is a board row whose own page may say more, such as the pay.
type detailCandidate struct {
	posting StructuredJobRecord
	board   string
	kind    string
}

var (
	reWorkdaySite       = newLazyRegexp(`(?i)myworkday(?:jobs|site)\.com`)
	reWorkdayPosting    = newLazyRegexp(`(?i)/job/`)
	reIcimsBoard        = newLazyRegexp(`(?i)\.icims\.com/jobs\b`)
	reIcimsPosting      = newLazyRegexp(`(?i)/jobs/[0-9]+`)
	reNumberedPosting   = newLazyRegexp(`(?i)/jobs/[0-9]+`)
	reRemoteWord        = newLazyRegexp(`(?i)remote`)
	reRipplingHost      = newLazyRegexp(`(?i)rippling\.com`)
	reSmartRecruiters   = newLazyRegexp(`(?i)smartrecruiters\.com`)
	reSchemeDowngrade   = newLazyRegexp(`(?i)scheme_downgrade|https-to-http[` + jsSpace + `]+redirect[` + jsSpace + `]+downgrade`)
	rePageTitleSiteName = newLazyRegexp(`[` + jsSpace + `]*[@|–-][` + jsSpace + `]*[^@|–-]+$`)
)

// readCandidates reads boards and postings, a few at a time, and collects the jobs on them.
func (c *call) readCandidates(urls []string) {
	for group := range slices.Chunk(urls, MaxPagesAtOnce) {
		var wanted []string
		for _, u := range group {
			if !c.coveredByBoard(u) {
				wanted = append(wanted, u)
			}
		}
		replies := make([]*PageReply, len(wanted))
		c.turn.all(len(wanted), func(i int) { replies[i] = c.page(c.boardPage(wanted[i], c.startingPage(wanted[i]))) })
		for i, u := range wanted {
			c.readCandidate(u, replies[i])
		}
	}
}

// coveredByBoard reports a posting that its board, already read, makes needless.
func (c *call) coveredByBoard(url string) bool {
	info := ClassifyFullBoardKey(url)
	if info == nil || info.IsBoard {
		return false
	}
	if c.readBoards[info.Key] {
		return true
	}
	read := c.workdayBoards[info.Key]
	if info.Platform != "workday" || read == nil {
		return false
	}
	return read.reqIDs[ExtractWorkdayReqID(url)] || read.matched >= c.in.limit
}

// startingPage adds the caller's search words and raw boardOffset to a board URL.
func (c *call) startingPage(url string) string {
	info := ClassifyFullBoardKey(url)
	offset := strconv.Itoa(c.in.boardOffset)
	edited, ok := editURL(url)
	if !ok {
		return url
	}
	switch {
	case reWorkdaySite.MatchString(url) && !reWorkdayPosting.MatchString(url):
		if c.in.query != "" && !edited.hasParam("q") {
			edited.setParam("q", c.in.query)
		}
		if c.in.boardOffset > 0 && !edited.hasParam("offset") {
			edited.setParam("offset", offset)
		}
	case c.in.boardOffset > 0 && info != nil && info.IsBoard:
		if !edited.hasParam("offset") {
			edited.setParam("offset", offset)
		}
	case c.in.icimsPage != "" && reIcimsBoard.MatchString(url) && !reIcimsPosting.MatchString(url):
		edited.setParam("pr", c.in.icimsPage)
	default:
		return url
	}
	return edited.String()
}

// closedByDowngrade reports an ATS page that now redirects to plain http, which is how some show a closed posting.
func closedByDowngrade(url string, r *PageReply) bool {
	if r.Blocked != "scheme_downgrade" && r.BlockedReason != "scheme_downgrade" && r.Outcome != "scheme_downgrade" &&
		!reSchemeDowngrade.MatchString(r.Problem) {
		return false
	}
	return reRipplingHost.MatchString(url) || ParseATSPostingIdentity(url) != nil
}

func boardStatusOfFailure(url string, r *PageReply) ATSBoardStatus {
	if r.overBudget() {
		return BoardStatusBudgetExhausted
	}
	return ClassifyATSBoardStatus(ClassifyBoardStatusParams{
		HTTPStatus: r.siteStatus(), RequestedURL: url, FinalURL: r.FinalURL, Outcome: r.Outcome,
	})
}

func (c *call) readCandidate(url string, r *PageReply) {
	board := c.boardAt(url)
	if board == nil {
		board = &DiscoveredATSBoard{} // not one of the reported boards: what is learned about it is dropped
	}
	if !r.good() {
		if !closedByDowngrade(url, r) {
			board.BoardStatus = boardStatusOfFailure(url, r)
		}
		return
	}
	statusWith := func(state string, jobCount int) ATSBoardStatus {
		return ClassifyATSBoardStatus(ClassifyBoardStatusParams{
			HTTPStatus: r.Status, RequestedURL: url, FinalURL: r.FinalURL, ContentState: state, JobCount: jobCount,
		})
	}
	switch r.ContentState {
	case "temporarily_unavailable", "closed_posting", "soft_404", "login_wall":
		board.BoardStatus = statusWith(r.ContentState, 0)
		return
	}
	_, _, isSmartRecruiters := IsSmartRecruitersBoardURL(url)
	switch {
	case r.Jobs != nil:
		c.readJobBoard(url, r, board)
	case isSmartRecruiters:
		rows := ParseSmartRecruitersBoardScrape(url, r.Markdown, r.HTML, r.Links)
		board.BoardStatus = statusWith("", len(rows))
		board.Total, board.Returned, board.Truncated = intPtr(len(rows)), intPtr(len(rows)), boolPtr(false)
		if len(rows) > 0 {
			c.sources.add("ats:smartrecruiters")
			c.adapters.add("smartrecruiters")
		}
		for _, row := range rows {
			c.details = append(c.details, detailCandidate{posting: row, board: url, kind: DetailEnrichKindSmartRecruiters})
		}
		c.collected = append(c.collected, rows...)
	case r.Records != nil && (r.ExtractorID == "icims" || r.ExtractorID == "ukg-paylocity-dover"):
		board.BoardStatus = statusWith("", len(r.Records))
		if r.Total != nil {
			board.Total = r.Total
		}
		board.Returned, board.Truncated = intPtr(len(r.Records)), boolPtr(r.Truncated)
		c.readBoardRecords(url, r, board)
	default:
		c.readPostingPage(url, r)
	}
}

// boardPages is the running state of one board that spans several pages.
type boardPages struct {
	rows  []StructuredJobRecord
	total *int
	cut   bool
	next  string
}

func (c *call) readJobBoard(url string, r *PageReply, board *DiscoveredATSBoard) {
	info := ClassifyFullBoardKey(url)
	if info != nil && !r.Truncated && c.in.boardOffset == 0 {
		c.readBoards[info.Key] = true
	}
	if c.in.company != "" && len(c.in.domains) == 0 && len(r.Jobs) > 0 && isBoardPage(url) && c.inScope(url) && onKnownATSHost(url) {
		c.learnBoard(url, info)
	}
	if id := adapterOf(url, r); id != "" {
		c.adapters.add(id)
	}
	b := &boardPages{rows: slices.Clone(r.Jobs), total: r.Total, cut: r.Truncated, next: r.NextCursor}
	if b.cut && b.next != "" && reWorkdaySite.MatchString(url) {
		c.readMoreWorkday(url, b)
	}
	end := c.in.boardOffset + len(b.rows)
	cut := b.cut
	if b.total != nil {
		cut = *b.total > end
	}
	next := ""
	if cut {
		if next = b.next; next == "" {
			next = strconv.Itoa(end)
		}
		c.boardCut = true
		if c.nextCursor == "" {
			c.nextCursor = next
		}
		board.NextCursor = next
	}
	board.BoardStatus = ClassifyATSBoardStatus(ClassifyBoardStatusParams{
		HTTPStatus: r.Status, RequestedURL: url, FinalURL: r.FinalURL, JobCount: len(b.rows),
	})
	if b.total != nil {
		board.Total = b.total
	}
	board.Returned, board.Truncated = intPtr(len(b.rows)), boolPtr(cut)
	for _, row := range b.rows {
		if row.Source != "" {
			c.sources.add("ats:" + row.Source)
			c.adapters.add(row.Source)
		}
	}
	c.collected = append(c.collected, b.rows...)
	if info != nil && info.Platform == "workday" && c.in.boardOffset == 0 {
		read := c.workdayBoards[info.Key]
		if read == nil {
			read = &workdayBoardRead{reqIDs: map[string]bool{}}
			c.workdayBoards[info.Key] = read
		}
		read.matched += c.countMatching(b.rows)
		for _, row := range b.rows {
			if id := ExtractWorkdayReqID(row.URL); id != "" {
				read.reqIDs[id] = true
			}
		}
	}
	for _, row := range b.rows {
		if c.needsDetails(row) && c.passesFilters(row) {
			c.details = append(c.details, detailCandidate{posting: row, board: url})
		}
	}
}

func (c *call) learnBoard(url string, info *FullBoardKeyInfo) {
	u, ok := parseStrictURL(url)
	if !ok {
		return
	}
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
	board := KnownBoard{URL: canonicalWhatwgURLString(u), Platform: "smartrecruiters"}
	if info != nil {
		board.Platform = info.Platform
	}
	if !slices.ContainsFunc(c.learnedBoards, func(b KnownBoard) bool { return b.URL == board.URL }) {
		c.learnedBoards = append(c.learnedBoards, board)
	}
}

func adapterOf(url string, r *PageReply) string {
	if r.ExtractorID != "" {
		return r.ExtractorID
	}
	if spec := ResolveATSPreFetchSpec(url); spec != nil {
		return spec.ID
	}
	return ""
}

// readMoreWorkday reads further pages of a Workday board until enough rows match.
func (c *call) readMoreWorkday(url string, b *boardPages) {
	start, last := c.in.boardOffset, c.in.boardOffset+80
	enough := max(c.in.limit*2, 12)
	if c.in.minBase != nil {
		enough = max(c.in.limit*3, 18)
	}
	next, ok := leadingInt(b.next)
	for ok && next > start && next <= last && c.countMatching(b.rows) < enough {
		edited, valid := editURL(url)
		if !valid {
			return
		}
		edited.setParam("offset", strconv.Itoa(next))
		if c.in.query != "" && !edited.hasParam("q") {
			edited.setParam("q", c.in.query)
		}
		r := c.page(c.plainPage(edited.String(), "markdown"))
		if r.Status != 200 || len(r.Jobs) == 0 {
			// A failed subsequent page leaves unread rows unknown; preserve b.cut = true and b.next so the caller
			// does not mistake a partial read for a complete board. A 200 empty page stops unless b.total says more remain.
			if r.Status != 200 {
				b.cut = true
				if b.next == "" {
					b.next = strconv.Itoa(start + len(b.rows))
				}
			} else {
				b.cut = b.total != nil && *b.total > start+len(b.rows)
				if b.cut {
					b.next = strconv.Itoa(start + len(b.rows))
				}
			}
			return
		}
		b.rows = append(b.rows, r.Jobs...)
		if r.Total != nil && *r.Total > 0 && (b.total == nil || *r.Total > *b.total) {
			b.total = r.Total
		}
		end := start + len(b.rows)
		b.cut = r.Truncated || len(r.Jobs) >= 20
		if b.total != nil {
			b.cut = *b.total > end
		}
		if !b.cut {
			b.next = ""
			return
		}
		b.next, next = strconv.Itoa(end), end
	}
}

// leadingInt reads the number a cursor starts with.
func leadingInt(s string) (int, bool) {
	s = trimSpaceJS(s)
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(s[:end])
	return n, err == nil
}

// needsDetails reports rows whose board leaves out something the posting's own page has.
func (c *call) needsDetails(row StructuredJobRecord) bool {
	switch row.Source {
	case "workday":
		return row.Pay == nil && reWorkdayPosting.MatchString(row.URL)
	case "greenhouse":
		return (row.Snippet == "" || (c.in.minBase != nil && row.Pay == nil)) && reNumberedPosting.MatchString(row.URL)
	}
	return false
}

func (c *call) countMatching(rows []StructuredJobRecord) int {
	n := 0
	for _, row := range rows {
		if c.passesFilters(row) {
			n++
		}
	}
	return n
}

// passesFilters applies the caller's filters, except pay, to a board row before its details are known.
// FilterAndRankJobs makes the final choice.
func (c *call) passesFilters(r StructuredJobRecord) bool {
	key := cleanURLKey(r.URL)
	for _, ex := range c.in.exclude {
		company := ex.Company != "" && strings.Contains(strings.ToLower(r.Company), ex.Company)
		title := ex.Title != "" && strings.Contains(strings.ToLower(r.Title), ex.Title)
		if (ex.URL != "" && ex.URL == key) || (company && (title || ex.Title == "")) {
			return false
		}
	}
	if c.in.query != "" && MatchesJobQueryRelevance(r.Title, r.Snippet, c.in.query) == "" {
		return false
	}
	if c.in.wantsRemote() && r.WorkplaceType != WorkplaceRemote {
		if r.WorkplaceType == WorkplaceOnsite || (r.WorkplaceType == WorkplaceHybrid && !c.in.includeHybrid) ||
			!slices.ContainsFunc(r.Locations, reRemoteWord.MatchString) {
			return false
		}
	}
	if len(c.in.places) > 0 {
		places := r.Locations[:min(len(r.Locations), 32)]
		if len(places) == 0 || !MatchesGeoLocationsFilter(places, c.in.places) {
			return false
		}
	}
	if days := c.in.postedWithinDays; days != nil {
		if r.PostedAt != nil && *r.PostedAt != "" {
			posted, ok := parseJSCompatibleTimestampMs(*r.PostedAt)
			return ok && float64(posted) >= float64(time.Now().UnixMilli())-*days*86_400_000
		}
		return r.PostedLabel == "" || !IsJobLabelKnownStale(r.PostedLabel, *days)
	}
	return true
}

// readBoardRecords turns the records of a scraped iCIMS, UKG, Paylocity or Dover board into postings.
func (c *call) readBoardRecords(url string, r *PageReply, board *DiscoveredATSBoard) {
	source := r.ExtractorID
	low := strings.ToLower(url)
	if source == "ukg-paylocity-dover" {
		switch {
		case strings.Contains(low, "ultipro.com"):
			source = "ukg"
		case strings.Contains(low, "paylocity.com"):
			source = "paylocity"
		case strings.Contains(low, "dover.com"), strings.Contains(low, "dover.io"):
			source = "dover"
		}
	}
	c.sources.add("ats:" + source)
	c.adapters.add(r.ExtractorID)
	verified := firstPartyLink(board)
	for _, rec := range r.Records {
		text := func(key string) string { s, _ := rec[key].(string); return trimSpaceJS(s) }
		title, jobURL := text("title"), firstNonEmpty(text("url"), text("applyUrl"))
		if title == "" || jobURL == "" {
			continue
		}
		if verified {
			c.verifiedJobURLs.add(cleanURLKey(jobURL))
		}
		location := text("location")
		if _, isText := rec["location"].(string); !isText {
			if list := firstItems(rec["locations"], 1); len(list) > 0 {
				s, _ := list[0].(string)
				location = trimSpaceJS(s)
			}
		}
		description := text("description")
		var payParts []string
		for _, key := range []string{"salary", "payRaw", "compensation"} {
			if s, _ := rec[key].(string); trimSpaceJS(s) != "" {
				payParts = append(payParts, s)
			}
		}
		posting := StructuredJobRecord{
			Title: title, Company: firstNonEmpty(text("company"), InferCompanyFromATSURL(url)), URL: jobURL, ApplyURL: firstNonEmpty(text("applyUrl"), jobURL),
			WorkplaceType: InferWorkdayWorkplaceType(description, location, title), Locations: []string{},
			Pay:    payFromText(joinTerms(append(payParts, description, title)...)),
			Source: firstNonEmpty(text("source"), source), Snippet: trimSnippetUTF16(description, 240),
		}
		if location != "" {
			posting.Locations = []string{location}
		}
		posting.Pay = finalizeAssumedPayForLocations(posting.Pay, posting.Locations)
		if at, ok := rec["postedAt"].(string); ok {
			posting.PostedAt = &at
		}
		c.collected = append(c.collected, posting)
	}
}

func payFromText(text string) *NormalizedPay {
	if text == "" {
		return nil
	}
	return ParsePayFromText(sliceUTF16Max(text, 65536))
}

// postingOn returns the posting a page describes, or nil.
func postingOn(url string, r *PageReply) *StructuredJobPosting {
	if r.JobPosting != nil {
		return r.JobPosting
	}
	if r.HTML == "" {
		return nil
	}
	return ExtractJobPostingJSONLD(r.HTML, url, sliceUTF16Max(r.Markdown, 65536))
}

func (c *call) readPostingPage(url string, r *PageReply) {
	jp := postingOn(url, r)
	if jp == nil {
		jp = &StructuredJobPosting{}
	}
	title := trimSpaceJS(rePageTitleSiteName.ReplaceAllString(firstNonEmpty(jp.Title, r.Title), ""))
	if title == "" {
		return
	}
	posting := StructuredJobRecord{
		Title: title, Company: firstNonEmpty(jp.HiringOrganization, InferCompanyFromATSURL(url)), URL: postingURL(url, jp.URL),
		WorkplaceType: jp.WorkplaceType, Locations: jp.JobLocation, Pay: jp.Pay, EmploymentType: jp.EmploymentType,
		Snippet: trimSnippetUTF16(r.Markdown, 240), Source: jp.Source,
	}
	if posting.Locations == nil {
		posting.Locations = []string{}
	}
	if posting.Pay == nil {
		posting.Pay = payFromText(r.Markdown)
	}
	posting.Pay = finalizeAssumedPayForLocations(posting.Pay, posting.Locations)
	if posting.WorkplaceType == "" || posting.WorkplaceType == WorkplaceUnknown {
		posting.WorkplaceType = InferWorkplaceType(strings.Join(posting.Locations, " ") + " " + sliceUTF16Max(r.Markdown, 400))
	}
	if at := firstNonEmpty(jp.DatePosted, r.PublishedTime); at != "" {
		posting.PostedAt = &at
	}
	posting.ApplyURL = firstNonEmpty(jp.ApplyURL, posting.URL)
	if posting.Source == "" {
		posting.Source = firstNonEmpty(r.ExtractorID, "ats")
		if reSmartRecruiters.MatchString(url) {
			posting.Source = "smartrecruiters"
		}
	}
	c.sources.add("ats:" + posting.Source)
	if id := adapterOf(url, r); id != "" {
		c.adapters.add(id)
	} else if posting.Source != "ats" {
		c.adapters.add(posting.Source)
	}
	c.collected = append(c.collected, posting)
}

// postingURL is the URL the page gives for itself when it is on the same host, else the URL that was read.
func postingURL(read, stated string) string {
	if strings.HasPrefix(stated, "https://") && urlHost(stated) != "" && urlHost(stated) == urlHost(read) {
		if u, ok := parseStrictURL(stated); ok {
			return canonicalWhatwgURLString(u)
		}
	}
	if u, ok := parseStrictURL(read); ok {
		return canonicalWhatwgURLString(u)
	}
	return read
}
