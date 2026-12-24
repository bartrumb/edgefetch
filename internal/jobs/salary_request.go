package jobs

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

const (
	defaultSalaryAgeDays = 180
	maxSalaryAgeDays     = 730
	// salaryRefreshBelow is the number of matching pay ranges under which a fresh jobs search is run.
	salaryRefreshBelow = 5

	// MaxSalaryObservationsRead is how many stored pay ranges one answer is made from, the newest first.
	MaxSalaryObservationsRead = 2000
)

// SalaryRequest is what a caller asks of `salaries`.
type SalaryRequest struct {
	Title           string      `json:"title"`
	Location        string      `json:"location,omitempty"`
	Company         string      `json:"company,omitempty"`
	SenioritySource string      `json:"senioritySource,omitempty"`
	Refresh         bool        `json:"refresh"` // run a jobs search first, however many ranges are stored
	SinceMs         int64       `json:"sinceMs"` // older ranges do not count
	Query           SalaryQuery `json:"query"`
}

// ReadSalaryRequest checks a call of `salaries`.
func ReadSalaryRequest(payload map[string]any, nowMs int64) (*SalaryRequest, *callerinput.Refusal) {
	title := firstRunes(callerinput.Text(payload["title"]), 200)
	if title == "" {
		return nil, callerinput.Refuse("missing_title", "salaries requires `title` (e.g. \"Senior Software Engineer\").")
	}
	family, seniority := MatchTitleQuery(title)
	if family == "" {
		return nil, callerinput.Refuse("unrecognized_title", fmt.Sprintf("Could not normalize title %q.", title))
	}
	senioritySource := ""
	if seniority != "" {
		senioritySource = "title"
	}
	if asked := callerinput.Text(payload["seniority"]); asked != "" {
		seniority = asked
		senioritySource = "explicit"
	}
	days := defaultSalaryAgeDays
	if asked, ok := callerinput.Number(payload["maxAgeDays"]); ok && asked > 0 {
		days = callerinput.Int(asked, days, 1, maxSalaryAgeDays)
	}
	location := firstRunes(callerinput.Text(payload["location"]), 200)
	company := firstRunes(callerinput.Text(payload["company"]), 120)
	return &SalaryRequest{
		Title: title, Location: location, Company: company, SenioritySource: senioritySource,
		Refresh: payload["refresh"] == true,
		SinceMs: nowMs - int64(days)*24*60*60*1000,
		Query: SalaryQuery{
			TitleFamily: family, Seniority: seniority, LocationBucket: NormalizeLocationQuery(location), Company: company,
			Currency: firstRunes(strings.ToUpper(callerinput.Text(payload["currency"])), 3), Basis: callerinput.Text(payload["basis"]),
			MaxAgeDays: days, NowMs: nowMs,
		},
	}, nil
}

// SalaryParsed surfaces how the hub normalized the caller's title/filters and why a live refresh ran.
type SalaryParsed struct {
	RawTitle         string `json:"rawTitle"`
	TitleFamily      string `json:"titleFamily"`
	Seniority        string `json:"seniority,omitempty"`
	SenioritySource  string `json:"senioritySource,omitempty"`
	LocationBucket   string `json:"locationBucket,omitempty"`
	RefreshedBecause string `json:"refreshedBecause,omitempty"`
}

// SalaryAnswer is the reply to a call of `salaries`.
type SalaryAnswer struct {
	OK bool `json:"ok"`
	SalaryReport
	Parsed    SalaryParsed `json:"parsed"`
	Refreshed bool         `json:"refreshed"`
	Source    string       `json:"source"`
}

// Answer makes the reply from the stored pay ranges. needsSearch is set when a jobs search should look for more first;
// refreshed says that one was run.
func (r *SalaryRequest) Answer(stored []SalaryObservation, refreshed bool) (answer SalaryAnswer, needsSearch bool) {
	report := AggregateSalaries(stored, r.Query)
	parsed := SalaryParsed{
		RawTitle:        r.Title,
		TitleFamily:     report.Query.TitleFamily,
		Seniority:       report.Query.Seniority,
		SenioritySource: r.SenioritySource,
		LocationBucket:  report.Query.LocationBucket,
	}
	if refreshed {
		if r.Refresh {
			parsed.RefreshedBecause = "requested"
		} else {
			parsed.RefreshedBecause = "thin"
		}
	}
	answer = SalaryAnswer{
		OK: true, SalaryReport: report, Parsed: parsed, Refreshed: refreshed,
		Source: "employer-posted pay ranges from official ATS job boards seen by EdgeFetch jobs searches",
	}
	return answer, !refreshed && (r.Refresh || report.Matched < salaryRefreshBelow)
}

// RefreshJobsPayload builds the /v1/jobs search payload used to collect fresh salary observations.
func (r *SalaryRequest) RefreshJobsPayload() map[string]any {
	out := map[string]any{
		"query":          r.Title,
		"limit":          50,
		"includeBuiltIn": false,
	}
	if r.Location != "" {
		out["locations"] = []any{r.Location}
	}
	if r.Company != "" {
		out["company"] = r.Company
	}
	return out
}

func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n]))
}
