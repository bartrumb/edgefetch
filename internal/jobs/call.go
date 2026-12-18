package jobs

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
)

// ScrapeFunc fetches one page and returns a scrape response: its status and body. It must stop when ctx ends.
type ScrapeFunc func(ctx context.Context, req PageRequest) (status int, body map[string]any, err error)

// WebSearchRequest is one web search a jobs call asks for.
type WebSearchRequest struct {
	Query      string `json:"query"`
	MaxResults int    `json:"maxResults"`
	// Mode is the search mode to ask for, or "" for the default.
	Mode string `json:"mode,omitempty"`
}

// WebSearchReply is a web search answer. Any Status but 200, or Failed, means the search backend could not answer.
type WebSearchReply struct {
	Status int
	Failed bool
	Hits   []FallbackSearchHit
	// ProviderErrors counts the search providers that failed. With no hits, the backend was down.
	ProviderErrors int
}

func (r WebSearchReply) answered() bool { return r.Status == 200 && !r.Failed }

func (r WebSearchReply) backendDown() bool {
	return !r.answered() || (len(r.Hits) == 0 && r.ProviderErrors > 0)
}

// SearchFunc runs one web search. It must stop when ctx ends.
type SearchFunc func(ctx context.Context, req WebSearchRequest) (WebSearchReply, error)

// CallOptions is one jobs call.
type CallOptions struct {
	// Payload is the caller's request as decoded JSON. Values of the wrong type are ignored.
	Payload map[string]any
	Scrape  ScrapeFunc
	Search  SearchFunc
	// SearchMode is passed on with job-board searches. SearchConfigured says whether any search provider is set up,
	// which only changes the wording of a note.
	SearchMode       string
	SearchConfigured bool
	// UserID and AuthTier name the caller, whose pages are cached apart from everyone else's. Both may be empty.
	UserID   string
	AuthTier string
	// Budget replaces DefaultCallBudget when it is above zero.
	Budget time.Duration
	// Cache and Boards are shared between calls. Both may be nil.
	Cache  *PageCache
	Boards BoardStore
	// Pages are job boards, postings or careers pages to read besides those the payload leads to. With any, the call
	// counts as limited to a company.
	Pages []string

	// asking is told each page URL and search query in the order the call asks for them. Tests use it.
	asking func(string)
}

// CallResult is the answer to a jobs call, and what the caller may want to record about it.
type CallResult struct {
	Status int
	Body   map[string]any
	// Postings are all postings the call read, before filtering.
	Postings []StructuredJobRecord

	Mode             string
	BoardsDiscovered int
	JobsReturned     int
	AdapterIDs       []string
}

// call is the state of one jobs call. Its steps run one at a time (see turns).
type call struct {
	ctx    context.Context
	opts   CallOptions
	in     callInput
	caller string
	budget time.Duration
	cache  *PageCache
	turn   turns
	pages  pageFetcher

	candidates   stringSet
	notes        []string
	boards       []*DiscoveredATSBoard
	failedProbes map[string]bool
	sources      stringSet
	adapters     stringSet

	careersHit bool
	directHit  bool
	search     searchOutcome
	scope      companyScope

	sourceFailures []string
	sourceWarnings []string

	collected       []StructuredJobRecord
	readBoards      map[string]bool
	workdayBoards   map[string]*workdayBoardRead
	details         []detailCandidate
	payUnchecked    stringSet
	verifiedJobURLs stringSet
	learnedBoards   []KnownBoard
	boardCut        bool
	nextCursor      string
	resumed         *continuation
	remaining       *continuation
	candidatesDone  int
}

// ExecuteCall answers a jobs request: a search for postings, or a check of saved ones.
func ExecuteCall(ctx context.Context, opts CallOptions) CallResult {
	c := &call{ctx: ctx, opts: opts, budget: opts.Budget, cache: opts.Cache, caller: callerScope(opts.UserID, opts.AuthTier)}
	if c.budget <= 0 {
		c.budget = DefaultCallBudget
	}
	if c.cache == nil {
		c.cache = NewPageCache()
	}
	c.pages = pageFetcher{
		deadline: time.Now().Add(c.budget), busyHosts: map[string]bool{},
		misses: map[string]*PageReply{},
	}
	c.failedProbes, c.readBoards, c.workdayBoards = map[string]bool{}, map[string]bool{}, map[string]*workdayBoardRead{}
	c.turn.enter()
	defer c.turn.leave()

	if urls, isVerify := verifyURLs(opts.Payload); isVerify {
		return c.verify(urls)
	}
	in, problem := readCallInput(opts.Payload)
	if problem == nil && in.query == "" && !in.scoped && len(opts.Pages) == 0 {
		problem = inputProblem("missing_query", "Provide at least `query`, `company`, or `domains`.")
	}
	if problem != nil {
		return CallResult{Status: 400, Body: problem, Mode: "search"}
	}
	in.scoped = in.scoped || len(opts.Pages) > 0
	if in.scoped {
		in.resume = nil
	}
	c.in, c.resumed = in, in.resume
	return c.searchPostings()
}

func (c *call) searchPostings() CallResult {
	c.discoverDomains()
	c.readCareersPages()
	c.readGivenPages()
	c.scope = c.buildScope()
	c.probeCompanyBoards()
	c.searchForBoards()
	c.addUnconfirmedCompanyBoards()
	c.readBuiltIn()
	c.readPublicFeeds()
	boards, postings := c.planCandidates()
	c.readCandidates(boards)
	c.readCandidates(c.capPostings(postings))
	c.tryRemainingCompanyBoards(boards, postings)
	c.readPostingDetails()
	return c.respond()
}

// callerScope keeps one caller's cached pages apart from another's.
func callerScope(userID, tier string) string {
	user := strings.TrimSpace(userID)
	if user == "" {
		user = "public"
	}
	tier = strings.TrimSpace(tier)
	if tier == "" {
		switch user {
		case "owner", "public":
			tier = user
		default:
			tier = "member"
		}
	}
	return tier + "|" + user
}

// boardAt returns the first discovered board with this URL.
func (c *call) boardAt(url string) *DiscoveredATSBoard {
	for _, b := range c.boards {
		if b.BoardURL == url {
			return b
		}
	}
	return nil
}

func (c *call) note(text string) { c.notes = append(c.notes, text) }

func (c *call) noted(part string) bool {
	return slices.ContainsFunc(c.notes, func(n string) bool { return strings.Contains(n, part) })
}

func (c *call) budgetSeconds() int { return int(math.Floor(c.budget.Seconds() + 0.5)) }

// webSearch runs one search. A failed call is a reply with status 500.
func (c *call) webSearch(req WebSearchRequest) WebSearchReply {
	reply := WebSearchReply{Status: 500}
	if c.opts.Search == nil {
		return reply
	}
	if c.opts.asking != nil {
		c.opts.asking(req.Query)
	}
	c.turn.outside(func() {
		if r, err := c.opts.Search(c.ctx, req); err == nil {
			reply = r
		}
	})
	return reply
}

// plainPage asks for a page as it is: no browser, and no Markdown twin of the site.
func (c *call) plainPage(url string, formats ...string) PageRequest {
	return PageRequest{
		URL: url, RenderMode: "off", DiscoverLLMsTxt: boolPtr(false), PreferOriginMarkdown: boolPtr(false), Ephemeral: true,
		Formats: formats, Target: c.in.target, Site: c.in.site,
	}
}
