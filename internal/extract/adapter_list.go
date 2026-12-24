package extract

import (
	"slices"
	"strings"
)

// jobBoardAdapters are the job board APIs implemented in internal/jobs instead of a manifest.
var jobBoardAdapters = []DeclarativeAdapterSummary{
	{
		ID:          "ashby",
		Name:        "Ashby ATS Job Boards & Compensation API",
		Category:    "jobs",
		Description: "Upgrades jobs.ashbyhq.com/<org> boards and postings to api.ashbyhq.com/posting-api/job-board/<org>?includeCompensation=true.",
		Modes:       []string{"ats"},
		Domains:     []string{"jobs.ashbyhq.com"},
		ExampleURLs: []string{"https://jobs.ashbyhq.com/linear"},
	},
	{
		ID:          "workday-cxs",
		Name:        "Workday CXS Career Portals",
		Category:    "jobs",
		Description: "Upgrades <tenant>.wd<N>.myworkdayjobs.com career boards and job postings to Workday /wday/cxs JSON endpoints.",
		Modes:       []string{"ats"},
		Domains:     []string{"*.myworkdayjobs.com", "*.myworkdaysite.com"},
		ExampleURLs: []string{"https://cloudflare.wd1.myworkdayjobs.com/External"},
	},
	{
		ID:          "greenhouse-job",
		Name:        "Greenhouse Single-Job Postings (US & EU)",
		Category:    "jobs",
		Description: "Upgrades Greenhouse job URLs to boards-api.[eu.]greenhouse.io/v1/boards/<org>/jobs/<id>?content=true with normalized pay_input_ranges.",
		Modes:       []string{"ats"},
		Domains:     []string{"boards.greenhouse.io", "job-boards.greenhouse.io", "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io"},
		ExampleURLs: []string{"https://job-boards.greenhouse.io/cloudflare/jobs/6123456"},
	},
	{
		ID:          "lever-job",
		Name:        "Lever Single-Job Postings (US & EU)",
		Category:    "jobs",
		Description: "Upgrades jobs.[eu.]lever.co/<org>/<id> postings to api.[eu.]lever.co/v0/postings/<org>/<id> with salaryRange normalization.",
		Modes:       []string{"ats"},
		Domains:     []string{"jobs.lever.co", "jobs.eu.lever.co"},
		ExampleURLs: []string{"https://jobs.lever.co/mistral/01234567-89ab-cdef-0123-456789abcdef"},
	},
}

// ListAdapters returns every site adapter, the job boards included. An empty category means all of them.
func ListAdapters(category string) []DeclarativeAdapterSummary {
	category = strings.ToLower(strings.TrimSpace(category))
	all := ListDeclarativeAdapters()
	for _, board := range jobBoardAdapters {
		if !slices.ContainsFunc(all, func(a DeclarativeAdapterSummary) bool { return a.ID == board.ID }) {
			all = append(all, board)
		}
	}
	if category == "" {
		return all
	}
	return slices.DeleteFunc(all, func(a DeclarativeAdapterSummary) bool { return a.Category != category })
}

// CountAdapterCategories tallies adapters by category name.
func CountAdapterCategories(adapters []DeclarativeAdapterSummary) map[string]int {
	categories := make(map[string]int)
	for _, a := range adapters {
		categories[a.Category]++
	}
	return categories
}

// AdapterIDs returns every id an adapter can report for a page: its own, and those of its API and page routes.
func AdapterIDs() []string {
	var ids []string
	add := func(id string) {
		if id != "" {
			ids = append(ids, id)
		}
	}
	for _, m := range loadRegistry().manifests {
		m.ensureRoutes()
		add(m.ID)
		if m.Twin != nil {
			add(m.Twin.ID)
		}
		for _, r := range m.Routes {
			add(r.Twin.ID)
		}
		for _, r := range m.HTMLRoutes {
			add(r.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// AdapterOfHost returns the id of the adapter that names this host, or "" when there is none. One that names the host
// exactly goes before one with a pattern.
func AdapterOfHost(host string) string {
	host = strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	byPattern := ""
	for _, list := range [][]DeclarativeAdapterSummary{loadRegistry().summaries, jobBoardAdapters} {
		for _, a := range list {
			for _, domain := range a.Domains {
				switch {
				case strings.EqualFold(domain, host):
					return a.ID
				case byPattern == "" && strings.Contains(domain, "*") && matchesHostPatternLinear(host, domain):
					byPattern = a.ID
				}
			}
		}
	}
	return byPattern
}
