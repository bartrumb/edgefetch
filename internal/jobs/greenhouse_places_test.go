package jobs

import (
	"strings"
	"testing"
	"time"
)

func TestJoinDistinctPlaces(t *testing.T) {
	for _, tc := range []struct {
		labels []string
		want   string
	}{
		{[]string{"San Francisco, CA | Seattle, WA", "San Francisco, CA"}, "San Francisco, CA | Seattle, WA"},
		{[]string{"New York City, NY, New York City, NY"}, "New York City, NY"},
		{[]string{"New York City, NY", "New York  City,NY"}, "New York City, NY"},
		{[]string{"Dublin, IE", "IE"}, "Dublin, IE"},
		{[]string{"Dublin", "Dublin, IE", "London, UK"}, "Dublin, IE, London, UK"},
		{[]string{"San Francisco, CA", "Seattle, WA | San Francisco, CA", "Austin, TX"}, "San Francisco, CA, Seattle, WA"},
		{[]string{"Portland, OR", "Portland, ME"}, "Portland, OR, Portland, ME"},
		{[]string{"New York, New York"}, "New York, New York"},
		{[]string{"Remote", "London, UK"}, "Remote, London, UK"},
		{nil, ""},
	} {
		if got := joinDistinctPlaces(tc.labels, 2); got != tc.want {
			t.Errorf("joinDistinctPlaces(%q) = %q, want %q", tc.labels, got, tc.want)
		}
	}
}

func TestGreenhouseBoardNamesEachPlaceOnce(t *testing.T) {
	const board = "https://boards.greenhouse.io/example"
	body := `{"jobs":[
		{"id":1,"title":"Engineer A","absolute_url":"https://boards.greenhouse.io/example/jobs/1","location":{"name":"San Francisco, CA | Seattle, WA"},"offices":[{"name":"San Francisco, CA","location":"San Francisco, CA"}]},
		{"id":2,"title":"Engineer B","absolute_url":"https://boards.greenhouse.io/example/jobs/2","location":{"name":"Dublin, IE"},"offices":[{"name":"IE","location":null}]},
		{"id":3,"title":"Engineer C","absolute_url":"https://boards.greenhouse.io/example/jobs/3","location":{"name":"New York City, NY"},"offices":[{"name":"New York City, NY, New York City, NY","location":null}]},
		{"id":4,"title":"Engineer D","absolute_url":"https://boards.greenhouse.io/example/jobs/4","location":{"name":"London, UK"},"offices":[{"name":"Paris, FR","location":null}]}
	],"meta":{"total":4}}`
	res := FormatATSResponse(board, body, board, DefaultHTMLToMD, time.Unix(1_790_000_000, 0))
	if res == nil {
		t.Fatal("board not formatted")
	}
	for _, want := range []string{
		"jobs/1)** — San Francisco, CA | Seattle, WA\n",
		"jobs/2)** — Dublin, IE\n",
		"jobs/3)** — New York City, NY\n",
		"jobs/4)** — London, UK, Paris, FR",
	} {
		if !strings.Contains(strings.ReplaceAll(res.Markdown, `\|`, "|")+"\n", want) {
			t.Errorf("missing %q in:\n%s", want, res.Markdown)
		}
	}
}

func TestDeduplicateJobLocations(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "collapses US state and country suffixes keeping most specific",
			in:   []string{"Austin, TX", "Austin, TX, United States", "Austin, US", "Austin, Texas, USA"},
			want: []string{"Austin, TX, United States"},
		},
		{
			name: "collapses order-independently when fuller label arrives last",
			in:   []string{"Austin, TX", "Austin, US", "Austin, TX, United States"},
			want: []string{"Austin, TX, United States"},
		},
		{
			name: "collapses UK country aliases",
			in:   []string{"London, UK", "London, United Kingdom"},
			want: []string{"London, United Kingdom"},
		},
		{
			name: "keeps distinct states separate",
			in:   []string{"Portland, OR", "Portland, ME"},
			want: []string{"Portland, OR", "Portland, ME"},
		},
		{
			name: "keeps distinct cities and remote labels",
			in:   []string{"Austin, TX", "San Francisco, CA", "Remote - US"},
			want: []string{"Austin, TX", "San Francisco, CA", "Remote - US"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DeduplicateJobLocations(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("DeduplicateJobLocations(%v) = %v, want %v", tc.in, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("idx %d: got %q, want %q (full=%v)", i, got[i], tc.want[i], got)
				}
			}
		})
	}
}
