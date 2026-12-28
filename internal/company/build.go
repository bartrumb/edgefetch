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
	GoogleMaps string `json:"googleMaps"`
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

	var wikidataSearch string
	firstCtx, cancelFirst := context.WithTimeout(ctx, firstFetchBudget)
	parallel(
		func() { in.Homepage = fetch.page(firstCtx, urls["homepage"]) },
		func() { in.About = fetch.page(firstCtx, urls["about"]) },
		func() { wikidataSearch = fetch.json(firstCtx, urls["wikidata_search"]) },
		func() { in.GitHubOrgJSON = fetch.json(firstCtx, urls["github_org"]) },
	)
	cancelFirst()

	var next EntityFollowups
	if wikidataSearch != "" {
		next = fetch.wikidataEntity(ctx, &in, wikidataSearch)
	}
	if in.WikidataID == "" {
		next = fetch.wikidataEntityFromAllowedPages(ctx, &in, plan)
	}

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
			in.WikidataLabelsJSON = fetch.json(ctx, next.LabelsURL)
			if in.WikidataLabelsJSON == "" && len(next.LabelIDs) > 0 {
				in.WikidataLabelsJSON = fetch.wikidataEntityBatch(ctx, next.LabelIDs, 6)
			}
		},
		func() {
			if in.GitHubOrgJSON == "" {
				in.GitHubOrgJSON = fetch.json(ctx, next.GitHubOrgURL)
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
	if hiring != nil {
		select {
		case in.ATS = <-hiring:
		case <-ctx.Done():
		}
	}
	out.Profile = Merge(in)
	if out.Profile.Place != nil {
		out.GoogleMaps = "used"
	}
	return out, nil
}

// wikidataEntity picks the Wikidata entry that belongs to the company, records it in in, and returns what it links to.
func (f Fetchers) wikidataEntity(ctx context.Context, in *MergeInput, searchJSON string) EntityFollowups {
	follow := Followups(FollowupsInput{WikidataSearchJSON: searchJSON, Domain: in.Domain, Name: in.Name})
	entities := f.json(ctx, follow.WikidataBatchURL)
	if entities == "" && len(follow.Candidates) > 0 {
		ids := make([]string, 0, len(follow.Candidates))
		for _, c := range follow.Candidates {
			ids = append(ids, c.ID)
		}
		entities = f.wikidataEntityBatch(ctx, ids, maxSearchCandidates)
	}
	if entities == "" {
		return EntityFollowups{}
	}
	pick := PickWikidataEntity(PickInput{
		WikidataSearchJSON: searchJSON, EntityJSONs: []string{entities}, Domain: in.Domain, Name: in.Name,
	})
	if !pick.OK || pick.QID == "" {
		return EntityFollowups{}
	}
	in.WikidataID, in.WikidataEntityJSON = pick.QID, entities
	if pick.Followups == nil {
		return EntityFollowups{}
	}
	return *pick.Followups
}

// wikidataEntityFromAllowedPages discovers candidate Wikidata QIDs from the company's own pages or
// robots.txt-allowed English Wikipedia articles, then fetches Special:EntityData/<QID>.json (explicitly
// allowed by www.wikidata.org/robots.txt) when /w/api.php is disallowed.
func (f Fetchers) wikidataEntityFromAllowedPages(ctx context.Context, in *MergeInput, plan PlanOutput) EntityFollowups {
	var qids []string
	seen := map[string]bool{}
	addHTML := func(html string) {
		for _, q := range ExtractWikidataQIDsFromHTML(html) {
			if !seen[q] && len(qids) < maxSearchCandidates {
				seen[q] = true
				qids = append(qids, q)
			}
		}
	}
	if in.Homepage != nil {
		addHTML(in.Homepage.HTML)
	}
	if in.About != nil {
		addHTML(in.About.HTML)
	}
	if len(qids) == 0 {
		wikiURLs := WikipediaCandidateURLs(plan.Name, plan.Domain)
		pages := make([]*HomepageInput, len(wikiURLs))
		fns := make([]func(), len(wikiURLs))
		for i, wu := range wikiURLs {
			i, wu := i, wu
			fns[i] = func() { pages[i] = f.page(ctx, wu) }
		}
		parallel(fns...)
		for _, p := range pages {
			if p != nil {
				addHTML(p.HTML)
			}
		}
	}
	if len(qids) == 0 {
		return EntityFollowups{}
	}
	entities := f.wikidataEntityBatch(ctx, qids, maxSearchCandidates)
	if entities == "" {
		return EntityFollowups{}
	}
	pick := PickWikidataEntity(PickInput{
		EntityJSONs: []string{entities}, Domain: in.Domain, Name: in.Name,
	})
	if !pick.OK || pick.QID == "" {
		return EntityFollowups{}
	}
	in.WikidataID, in.WikidataEntityJSON = pick.QID, entities
	if pick.Followups == nil {
		return EntityFollowups{}
	}
	return *pick.Followups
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
