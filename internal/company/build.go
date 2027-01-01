package company

import (
	"context"
	"sync"
	"time"
)

const (
	// BuildBudget bounds one whole profile: MCP clients give up after 60 seconds.
	BuildBudget = 35 * time.Second
	// firstFetchBudget bounds the website, Wikidata search and GitHub fetches, so that the Wikidata entry and the SEC
	// filings that depend on them still get their turn.
	firstFetchBudget = 21 * time.Second
	jsonFetchTimeout = 12 * time.Second
)

// Request is the caller's input for Build. The Include fields default to true.
type Request struct {
	Name              string
	Domain            string
	IncludeHiring     *bool
	IncludePlaces     *bool
	SECDisabledReason string
}

// Fetchers are the network calls Build makes. Each returns nothing on failure: every source is optional.
type Fetchers struct {
	// Page reads one page of the company's website, under robots.txt.
	Page func(ctx context.Context, url string) *HomepageInput
	// JSON reads one of the public APIs named by Plan and its follow-ups (Wikidata, SEC EDGAR, GitHub).
	JSON func(ctx context.Context, url string) string
	// Hiring summarizes the company's job board.
	Hiring func(ctx context.Context, company, domain string) *ATSSummary
	// Places searches Google Maps. Nil when the caller has no Maps access.
	Places func(ctx context.Context, query string) string
}

// BuiltProfile is a company profile plus whether Google Maps contributed to it.
type BuiltProfile struct {
	Profile
	GoogleMaps string   `json:"googleMaps"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Build fetches every source of a company profile and merges them. It returns an error only when the input names no
// usable company.
func Build(ctx context.Context, req Request, fetch Fetchers) (BuiltProfile, error) {
	plan, err := Plan(PlanInput{Name: req.Name, Domain: req.Domain})
	if err != nil {
		return BuiltProfile{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, BuildBudget)
	defer cancel()
	in := MergeInput{Name: plan.Name, Domain: plan.Domain}
	urls := map[string]string{}
	for _, r := range plan.Requests {
		urls[r.ID] = r.URL
	}

	var hiring chan *ATSSummary
	if fetch.Hiring != nil && (req.IncludeHiring == nil || *req.IncludeHiring) && (plan.Name != "" || plan.Domain != "") {
		hiring = make(chan *ATSSummary, 1)
		go func() {
			name := plan.Name
			if name == "" {
				name = plan.Domain
			}
			hiring <- fetch.Hiring(ctx, name, plan.Domain)
		}()
	}

	firstCtx, cancelFirst := context.WithTimeout(ctx, firstFetchBudget)
	parallel(
		func() { in.Homepage = fetch.page(firstCtx, urls["homepage"]) },
		func() { in.GitHubOrgJSON = fetch.json(firstCtx, urls["github_org"]) },
	)
	// The about page is read after the homepage, and only when the homepage leaves something for it to add.
	aboutSkipped := ""
	if urls["about"] != "" && fetch.Page != nil {
		if homepageCoversAbout(in.Homepage, in.Domain) {
			aboutSkipped = "covered_by_homepage"
		} else if in.About = fetch.page(firstCtx, urls["about"]); in.About == nil && firstCtx.Err() != nil {
			aboutSkipped = "deadline_exceeded"
		}
	}
	cancelFirst()

	// Wikidata's robots.txt disallows /w/api.php; resolve the entity directly via robots-allowed
	// Wikipedia articles and Special:EntityData/<QID>.json.
	next := fetch.wikidataEntityFromAllowedPages(ctx, &in, plan)

	out := BuiltProfile{GoogleMaps: "not_connected"}
	placesQuery := ""
	if req.IncludePlaces != nil && !*req.IncludePlaces {
		out.GoogleMaps = "skipped"
	} else if fetch.Places != nil {
		out.GoogleMaps = "no_result"
		placesQuery = PlacesQuery(PlacesQueryInput{Name: plan.Name, Domain: plan.Domain})
	}
	secSubURL, secFactsURL := next.SECSubmissionsURL, next.SECCompanyFactsURL
	if req.SECDisabledReason != "" && (secSubURL != "" || secFactsURL != "") {
		in.SECSkippedReason = req.SECDisabledReason
		secSubURL, secFactsURL = "", ""
	}
	parallel(
		func() { in.SECSubmissionsJSON = fetch.json(ctx, secSubURL) },
		func() { in.SECCompanyFactsJSON = fetch.json(ctx, secFactsURL) },
		func() {
			if len(next.LabelIDs) > 0 {
				in.WikidataLabelsJSON = fetch.wikidataEntityBatch(ctx, next.LabelIDs, 6)
			}
		},
		func() {
			if next.GitHubOrgURL != "" && (in.GitHubOrgJSON == "" || next.GitHubOrgURL != urls["github_org"]) {
				if body := fetch.json(ctx, next.GitHubOrgURL); body != "" {
					in.GitHubOrgJSON = body
				}
			}
		},
		func() {
			if placesQuery != "" {
				in.PlacesJSON = fetch.Places(ctx, placesQuery)
			}
		},
	)
	if in.SECSkippedReason == "" && secSubURL != "" && in.SECSubmissionsJSON == "" {
		in.SECSkippedReason = "upstream_unavailable"
	}
	var deadlineSkipped []string
	if ctx.Err() != nil {
		if in.WikidataEntityJSON == "" {
			deadlineSkipped = append(deadlineSkipped, "wikidata")
		}
		if secSubURL != "" && in.SECSubmissionsJSON == "" {
			deadlineSkipped = append(deadlineSkipped, "sec_edgar")
		}
		out.Warnings = append(out.Warnings, "company profile budget reached before all optional sources finished")
	}
	if hiring != nil {
		select {
		case in.ATS = <-hiring:
		case <-ctx.Done():
			deadlineSkipped = append(deadlineSkipped, "hiring")
		}
	}
	out.Profile = Merge(in)
	if aboutSkipped != "" {
		out.Profile.SkippedSources = append(out.Profile.SkippedSources, SkippedSource{Source: "about", Reason: aboutSkipped})
	}
	for _, s := range deadlineSkipped {
		out.Profile.SkippedSources = append(out.Profile.SkippedSources, SkippedSource{Source: s, Reason: "deadline_exceeded"})
	}
	if out.Profile.Place != nil {
		out.GoogleMaps = "used"
	}
	return out, nil
}

// homepageCoversAbout reports whether the homepage's own Organization JSON-LD already gives every field the about
// page is read for: description, founding year, headquarters and social profiles. Other JSON-LD on the homepage
// (WebSite, BreadcrumbList, Product) says nothing about the company, so it does not stand in for the about page.
func homepageCoversAbout(home *HomepageInput, domain string) bool {
	if home == nil || home.HTML == "" {
		return false
	}
	if domain != "" && home.FinalURL != "" && !urlMatchesDomain(home.FinalURL, domain) {
		return false
	}
	org := findOrganization(home.HTML, domain)
	return org != nil &&
		jsonldStr(org, "description", maxDescLen) != "" &&
		plausibleYear(leadingYear(jsonldStr(org, "foundingDate", 40))) &&
		jsonldLocation(org) != nil &&
		len(anyStrings(org["sameAs"], 50)) > 0
}

// wikidataEntityFromAllowedPages discovers candidate Wikidata QIDs from the company's own pages or
// robots.txt-allowed English Wikipedia articles, then fetches Special:EntityData/<QID>.json (explicitly
// allowed by www.wikidata.org/robots.txt) when /w/api.php is disallowed.
func (f Fetchers) wikidataEntityFromAllowedPages(ctx context.Context, in *MergeInput, plan PlanOutput) EntityFollowups {
	seen := map[string]bool{}
	collectQIDs := func(htmls ...string) []string {
		var out []string
		for _, html := range htmls {
			for _, q := range ExtractWikidataQIDsFromHTML(html) {
				if !seen[q] && len(out) < maxSearchCandidates {
					seen[q] = true
					out = append(out, q)
				}
			}
		}
		return out
	}
	tryQIDs := func(qids []string) (EntityFollowups, bool) {
		if len(qids) == 0 {
			return EntityFollowups{}, false
		}
		entities := f.wikidataEntityBatch(ctx, qids, maxSearchCandidates)
		if entities == "" {
			return EntityFollowups{}, false
		}
		pick := PickWikidataEntity(PickInput{
			EntityJSONs: []string{entities}, Domain: in.Domain, Name: in.Name,
		})
		if !pick.OK || pick.QID == "" {
			return EntityFollowups{}, false
		}
		in.WikidataID, in.WikidataEntityJSON = pick.QID, entities
		if pick.Followups == nil {
			return EntityFollowups{}, true
		}
		return *pick.Followups, true
	}

	var pageHTMLs []string
	for _, p := range []*HomepageInput{in.Homepage, in.About} {
		if p == nil {
			continue
		}
		if in.Domain != "" && p.FinalURL != "" && !urlMatchesDomain(p.FinalURL, in.Domain) {
			continue
		}
		pageHTMLs = append(pageHTMLs, p.HTML)
	}
	if qids := collectQIDs(pageHTMLs...); len(qids) > 0 {
		if followups, ok := tryQIDs(qids[:1]); ok {
			return followups
		}
		if len(qids) > 1 {
			if followups, ok := tryQIDs(qids[1:]); ok {
				return followups
			}
		}
	}

	wikiURLs := WikipediaCandidateURLs(plan.Name, plan.Domain)
	if len(wikiURLs) > 0 {
		if first := f.page(ctx, wikiURLs[0]); first != nil {
			if followups, ok := tryQIDs(collectQIDs(first.HTML)); ok {
				return followups
			}
		}
	}
	if len(wikiURLs) > 1 {
		rest := wikiURLs[1:]
		pages := make([]*HomepageInput, len(rest))
		fns := make([]func(), len(rest))
		for i, wu := range rest {
			i, wu := i, wu
			fns[i] = func() { pages[i] = f.page(ctx, wu) }
		}
		parallel(fns...)
		var wikiHTMLs []string
		for _, p := range pages {
			if p != nil {
				wikiHTMLs = append(wikiHTMLs, p.HTML)
			}
		}
		if followups, ok := tryQIDs(collectQIDs(wikiHTMLs...)); ok {
			return followups
		}
	}
	return EntityFollowups{}
}

func (f Fetchers) wikidataEntityBatch(ctx context.Context, qids []string, limit int) string {
	if limit <= 0 || len(qids) == 0 {
		return ""
	}
	if len(qids) > limit {
		qids = qids[:limit]
	}
	bodies := make([]string, len(qids))
	fns := make([]func(), len(qids))
	for i, q := range qids {
		i, u := i, WikidataEntityURL(q)
		fns[i] = func() { bodies[i] = f.json(ctx, u) }
	}
	parallel(fns...)
	return MergeWikidataEntityBodies(bodies)
}

func (f Fetchers) page(ctx context.Context, url string) *HomepageInput {
	if url == "" || f.Page == nil {
		return nil
	}
	return f.Page(ctx, url)
}

func (f Fetchers) json(ctx context.Context, url string) string {
	if url == "" || f.JSON == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, jsonFetchTimeout)
	defer cancel()
	return f.JSON(ctx, url)
}

func parallel(fns ...func()) {
	var wg sync.WaitGroup
	for _, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	wg.Wait()
}
