package jobs

import (
	"net/url"
	"strconv"
	"strings"
)

// boardPage is the address of a job board or of one job on it.
type boardPage struct {
	raw   string
	host  string
	path  string
	parts []string // path segments, still percent-encoded
	query url.Values
}

// ResolveATSPreFetchSpec resolves pre-fetch ATS API twin specs (Ashby, Workday CXS, Greenhouse US/EU,
// Lever US/EU, Workable, Gem, Rippling, We Work Remotely, Himalayas, Working Nomads).
func ResolveATSPreFetchSpec(urlStr string) *ATSPreFetchSpec {
	u, ok := parseStrictURL(urlStr)
	if !ok || !strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	p := &boardPage{raw: urlStr, host: strings.ToLower(u.Hostname()), path: u.EscapedPath(), query: u.Query()}
	if strings.HasSuffix(p.host, ".greenhouse.io") && strings.EqualFold(p.query.Get("error"), "true") {
		return nil
	}
	if spec := p.feedSpec(); spec != nil {
		return spec
	}
	if p.parts = splitCleanPathSegments(p.path); len(p.parts) == 0 {
		return nil
	}
	switch p.host {
	case "jobs.ashbyhq.com":
		return p.ashbySpec()
	case "boards.greenhouse.io", "job-boards.greenhouse.io":
		return p.greenhouseSpec("boards-api.greenhouse.io", "greenhouse-board")
	case "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io":
		return p.greenhouseSpec("boards-api.eu.greenhouse.io", "greenhouse-eu-board")
	case "jobs.lever.co":
		return p.leverSpec("api.lever.co", "lever-board")
	case "jobs.eu.lever.co":
		return p.leverSpec("api.eu.lever.co", "lever-eu-board")
	case "apply.workable.com":
		return p.workableSpec()
	case "jobs.gem.com":
		return p.gemSpec()
	case "ats.rippling.com":
		return p.ripplingSpec()
	}
	if m := reWorkdayHost.FindStringSubmatch(p.host); len(m) >= 2 {
		return p.workdaySpec(m[1])
	}
	return nil
}

// spec is a GET request for JSON.
func (p *boardPage) spec(id, fetchURL, org, jobID string) *ATSPreFetchSpec {
	return &ATSPreFetchSpec{
		ID:       id,
		FetchURL: fetchURL,
		Method:   "GET",
		Kind:     "json",
		Accept:   "application/json",
		host:     p.host,
		org:      org,
		jobID:    jobID,
	}
}

func (p *boardPage) offset() int { return parseNonNegOffset(p.query.Get("offset")) }

// feedSpec finds public feeds of remote jobs. Their robots.txt files allow them.
func (p *boardPage) feedSpec() *ATSPreFetchSpec {
	switch strings.TrimPrefix(p.host, "www.") {
	case "weworkremotely.com":
		if strings.HasSuffix(strings.ToLower(p.path), ".rss") {
			spec := p.spec("weworkremotely-feed", p.raw, "", "")
			spec.Kind, spec.Accept = "text", "application/rss+xml"
			return spec
		}
	case "himalayas.app":
		if strings.HasPrefix(p.path, "/jobs/api") {
			return p.spec("himalayas-feed", p.raw, "", "")
		}
	case "workingnomads.com":
		if strings.HasPrefix(p.path, "/api/exposed_jobs") {
			return p.spec("workingnomads-feed", p.raw, "", "")
		}
	}
	return nil
}

// ashbySpec reads `/{org}[/{jobId}[/application]]`. Both kinds of page use the board: it holds every job in full.
func (p *boardPage) ashbySpec() *ATSPreFetchSpec {
	org, ok := DecodeURIComponent(p.parts[0])
	if !ok {
		return nil
	}
	id, jobID := "ashby-board", ""
	if len(p.parts) >= 2 {
		second, ok := DecodeURIComponent(p.parts[1])
		if !ok {
			return nil
		}
		second = strings.TrimSpace(second)
		tab := strings.ToLower(second)
		isBoardTab := tab == "application" || len(p.parts) == 2 && tab == "jobs"
		if !isBoardTab && second != "" {
			id, jobID = "ashby-job", second
		}
	}
	if org = strings.TrimSpace(org); !IsValidAshbySlug(org) {
		return nil
	}
	spec := p.spec(id, "https://api.ashbyhq.com/posting-api/job-board/"+EncodeURIComponent(org)+"?includeCompensation=true", org, jobID)
	spec.reqOffset = p.offset()
	return spec
}

// workdaySpec reads `/[{locale}/]{site}[/job/{externalPath}]` and the API form `/wday/cxs/{tenant}/{site}/jobs`.
func (p *boardPage) workdaySpec(tenant string) *ATSPreFetchSpec {
	rest := p.parts
	if len(rest) >= 4 && strings.EqualFold(rest[0], "wday") && strings.EqualFold(rest[1], "cxs") {
		tenant, rest = rest[2], rest[3:]
	} else if len(rest) >= 2 && reLocaleSegment.MatchString(rest[0]) {
		rest = rest[1:]
	}
	site, rest := rest[0], rest[1:]
	if strings.EqualFold(site, "wday") || !isWorkdayIdent(tenant) || !isWorkdayIdent(site) {
		return nil
	}
	api := "https://" + p.host + "/wday/cxs/" + tenant + "/" + site
	isJob := len(rest) >= 2 && rest[0] == "job"
	if isJob {
		rest = rest[1:]
	}
	for _, segment := range rest {
		if !isSafeWorkdayPathSegment(segment) {
			return nil
		}
	}
	if isJob {
		externalPath := strings.Join(rest, "/")
		if !reWorkdaySafeExtPath.MatchString("job/" + externalPath) {
			return nil
		}
		spec := p.spec("workday-job", api+"/job/"+externalPath, tenant, externalPath)
		spec.site = site
		return spec
	}

	spec := p.spec("workday-board", api+"/jobs", tenant, "")
	spec.site = site
	spec.reqOffset = p.offset()
	spec.searchText = strings.TrimSpace(firstNonEmpty(p.query.Get("q"), p.query.Get("searchText"), p.query.Get("search")))
	spec.Method = "POST"
	spec.ContentType = "application/json"
	spec.RequestBody = MarshalNoEscape(map[string]any{
		"appliedFacets": map[string]any{},
		"limit":         20,
		"offset":        spec.reqOffset,
		"searchText":    spec.searchText,
	})
	return spec
}

func isWorkdayIdent(segment string) bool {
	return isSafeWorkdayPathSegment(segment) && reWorkdaySiteIdent.MatchString(segment)
}

func (p *boardPage) greenhouseSpec(apiHost, boardID string) *ATSPreFetchSpec {
	org := p.parts[0]
	if !reGHSlugIdent.MatchString(org) {
		return nil
	}
	query := "?content=true"
	if strings.EqualFold(p.query.Get("content"), "false") {
		query = ""
	}
	jobs := "https://" + apiHost + "/v1/boards/" + EncodeURIComponent(org) + "/jobs"
	if len(p.parts) == 1 {
		if strings.EqualFold(org, "embed") || strings.EqualFold(org, "v1") {
			return nil
		}
		spec := p.spec(boardID, jobs+query, org, "")
		spec.reqOffset = p.offset()
		return spec
	}
	if len(p.parts) >= 3 && p.parts[1] == "jobs" && reDigitsOnly.MatchString(p.parts[2]) {
		return p.spec("greenhouse-job", jobs+"/"+p.parts[2]+query, org, p.parts[2])
	}
	return nil
}

func (p *boardPage) leverSpec(apiHost, boardID string) *ATSPreFetchSpec {
	org := p.parts[0]
	postings := "https://" + apiHost + "/v0/postings/" + EncodeURIComponent(org)
	if len(p.parts) >= 2 {
		if !reLeverJobID.MatchString(p.parts[1]) {
			return nil
		}
		return p.spec("lever-job", postings+"/"+EncodeURIComponent(p.parts[1]), org, p.parts[1])
	}
	if !reLeverSlugIdent.MatchString(org) {
		return nil
	}
	// Page server-side: a large company's full postings list runs to several MB (one live board: 305 postings,
	// 5.9 MB), over the fetch body cap, which silently degraded the board to an HTML scrape with no jobs.
	offset := p.offset()
	spec := p.spec(boardID, postings+"?mode=json&skip="+strconv.Itoa(offset)+"&limit="+strconv.Itoa(LeverBoardPageSize), org, "")
	spec.reqOffset = offset
	spec.serverPaged = true
	return spec
}

// workableSpec reads `/{org}[/j/{shortcode}]`.
func (p *boardPage) workableSpec() *ATSPreFetchSpec {
	org := p.parts[0]
	if !reWorkableSlugIdent.MatchString(org) {
		return nil
	}
	switch strings.ToLower(org) {
	case "api", "j", "assets", "static":
		return nil
	}
	if len(p.parts) == 1 {
		return p.spec("workable-board", "https://apply.workable.com/api/v1/widget/accounts/"+EncodeURIComponent(org)+"?details=true", org, "")
	}
	if len(p.parts) >= 3 && p.parts[1] == "j" && reWorkableJobCode.MatchString(p.parts[2]) {
		code := p.parts[2]
		return p.spec("workable-job", "https://apply.workable.com/api/v2/accounts/"+EncodeURIComponent(org)+"/jobs/"+EncodeURIComponent(code), org, code)
	}
	return nil
}

func (p *boardPage) gemSpec() *ATSPreFetchSpec {
	org := p.parts[0]
	if len(p.parts) != 1 || !reWorkableSlugIdent.MatchString(org) {
		return nil
	}
	return p.spec("gem-board", "https://api.gem.com/job_board/v0/"+EncodeURIComponent(org)+"/job_posts/", org, "")
}

// ripplingSpec reads `/[{locale}/]{org}/jobs[/{uuid}]`.
func (p *boardPage) ripplingSpec() *ATSPreFetchSpec {
	rest := p.parts
	if len(rest) >= 2 && reLocaleSegment.MatchString(rest[0]) {
		rest = rest[1:]
	}
	org, rest := rest[0], rest[1:]
	if !reWorkableSlugIdent.MatchString(org) {
		return nil
	}
	jobs := "https://api.rippling.com/platform/api/ats/v1/board/" + EncodeURIComponent(org) + "/jobs"
	if len(rest) == 0 || len(rest) == 1 && rest[0] == "jobs" {
		return p.spec("rippling-board", jobs, org, "")
	}
	if len(rest) >= 2 && rest[0] == "jobs" && reRipplingJobUUID.MatchString(rest[1]) {
		return p.spec("rippling-job", jobs+"/"+EncodeURIComponent(rest[1]), org, rest[1])
	}
	return nil
}
