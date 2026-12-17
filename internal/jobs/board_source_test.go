package jobs

import (
	"reflect"
	"testing"
)

func TestCompanyCareersDomains(t *testing.T) {
	cases := map[string][]string{
		"Examplecorp":                     {"examplecorp.com"},
		"examplecorp.com":                 {"examplecorp.com"},
		"https://www.examplecorp.com/x":   {"examplecorp.com"},
		"careers.examplecorp.io":          {"examplecorp.io"},
		"https://boards.greenhouse.io/ex": {},
		"":                                {},
	}
	for in, want := range cases {
		got := CompanyCareersDomains(in)
		if len(want) == 0 && len(got) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("CompanyCareersDomains(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestClassifyBoardSource(t *testing.T) {
	careers := DiscoveredATSBoard{Platform: "greenhouse", Slug: "examplecorp", BoardURL: "https://job-boards.greenhouse.io/examplecorp", DiscoveredFrom: "https://examplecorp.com/careers", BoardStatus: BoardStatusOK}
	probe := DiscoveredATSBoard{Platform: "ashby", Slug: "examplecorp", BoardURL: "https://jobs.ashbyhq.com/examplecorp", DiscoveredFrom: "slug-probe:examplecorp.com", BoardStatus: BoardStatusOK}
	missing := DiscoveredATSBoard{Platform: "unknown", Slug: "examplecorp", DiscoveredFrom: "none", BoardStatus: BoardStatusNotFound}

	if got := ClassifyBoardSource([]DiscoveredATSBoard{probe, careers}, false); got != BoardSourceDiscovered {
		t.Fatalf("careers-page board: got %q, want discovered", got)
	}
	if got := ClassifyBoardSource([]DiscoveredATSBoard{probe}, false); got != BoardSourceGuess {
		t.Fatalf("slug-probe board: got %q, want guess", got)
	}
	if got := ClassifyBoardSource(nil, true); got != BoardSourceGuess {
		t.Fatalf("guessed hit: got %q, want guess", got)
	}
	if got := ClassifyBoardSource([]DiscoveredATSBoard{missing}, false); got != "" {
		t.Fatalf("not_found only: got %q, want empty", got)
	}
}
