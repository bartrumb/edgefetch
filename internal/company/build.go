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
		func() { in.WikidataLabelsJSON = fetch.json(ctx, next.LabelsURL) },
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
	batchURL := Followups(FollowupsInput{WikidataSearchJSON: searchJSON, Domain: in.Domain, Name: in.Name}).WikidataBatchURL
	entities := f.json(ctx, batchURL)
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
