// Package hostgaps lists the sites that are hard to read: those that need a browser, and those that often fail. They are
// the ones where a site adapter helps most.
package hostgaps

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var reHost = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$`) })

const dayMs = 24 * 60 * 60 * 1000

// Asked is what a caller wants to see.
type Asked struct {
	Days          int   `json:"windowDays"`
	SinceMs       int64 `json:"sinceMs"`
	Limit         int   `json:"limit"`
	OnlyUnadapted bool  `json:"onlyUnadapted"` // leave out sites that have an adapter
	// MostRows is how many recorded sites are enough to fill the list.
	MostRows int `json:"mostRows"`
}

// Read reads the query of `GET /v1/hosts/gaps`.
func Read(days, limit, unadapted any, nowMs int64) Asked {
	a := Asked{Days: callerinput.Int(days, 7, 1, 90), Limit: callerinput.Int(limit, 25, 1, 100)}
	a.OnlyUnadapted = unadapted == true || unadapted == "true" || unadapted == "1"
	a.SinceMs = nowMs - int64(a.Days)*dayMs
	a.MostRows = a.Limit
	if a.OnlyUnadapted {
		a.MostRows = min(250, a.Limit*3)
	}
	return a
}

// MemberEmptyReply returns the redacted empty response served to non-owner callers of GET /v1/hosts/gaps.
func (a Asked) MemberEmptyReply(configured bool) map[string]any {
	return map[string]any{
		"ok":         true,
		"configured": configured,
		"windowDays": a.Days,
		"sinceMs":    a.SinceMs,
		"hosts":      []Gap{},
	}
}

// Host is what was recorded about the requests to one site.
type Host struct {
	Host             string  `json:"host"`
	TotalFetches     float64 `json:"totalFetches"`
	BrowserFallbacks float64 `json:"browserFallbacks"`
	BrowserMsTotal   float64 `json:"browserMsTotal"`
	NonOKCount       float64 `json:"nonOkCount"`
	AvgDurationMs    float64 `json:"avgDurationMs"`
	LastSeenAt       float64 `json:"lastSeenAt"`
}

// Gap is one site in the list.
type Gap struct {
	Host             string  `json:"host"`
	TotalFetches     int64   `json:"totalFetches"`
	BrowserFallbacks int64   `json:"browserFallbacks"`
	BrowserSharePct  float64 `json:"browserSharePct"`
	BrowserMsTotal   int64   `json:"browserMsTotal"`
	NonOKCount       int64   `json:"nonOkCount"`
	AvgDurationMs    int64   `json:"avgDurationMs"`
	LastSeenAt       int64   `json:"lastSeenAt"`
	HasAdapter       bool    `json:"hasAdapter"`
	MatchedAdapterID string  `json:"matchedAdapterId,omitempty"`
	ProposeCommand   string  `json:"proposeCommand,omitempty"`
}

// List picks the sites worth looking at, those that cost the most browser time first.
func List(hosts []Host, asked Asked) []Gap {
	hosts = slices.DeleteFunc(slices.Clone(hosts), func(h Host) bool {
		if math.IsNaN(h.BrowserFallbacks) || math.IsNaN(h.NonOKCount) || math.IsNaN(h.BrowserMsTotal) || math.IsNaN(h.TotalFetches) {
			return true
		}
		return h.BrowserFallbacks <= 0 && h.NonOKCount < 2
	})
	slices.SortStableFunc(hosts, func(a, b Host) int {
		return cmp.Or(cmp.Compare(b.BrowserMsTotal, a.BrowserMsTotal), cmp.Compare(b.BrowserFallbacks, a.BrowserFallbacks),
			cmp.Compare(b.NonOKCount, a.NonOKCount), cmp.Compare(b.TotalFetches, a.TotalFetches))
	})
	gaps := []Gap{}
	for _, h := range hosts {
		if len(gaps) >= asked.Limit {
			break
		}
		name := strings.TrimRight(strings.ToLower(strings.TrimSpace(h.Host)), ".")
		if !reHost().MatchString(name) || !strings.Contains(name, ".") {
			continue
		}
		adapter := extract.AdapterOfHost(name)
		if asked.OnlyUnadapted && adapter != "" {
			continue
		}
		g := Gap{
			Host: name, TotalFetches: whole(h.TotalFetches), BrowserFallbacks: whole(h.BrowserFallbacks),
			BrowserMsTotal: whole(h.BrowserMsTotal), NonOKCount: whole(h.NonOKCount), AvgDurationMs: whole(h.AvgDurationMs),
			LastSeenAt: whole(h.LastSeenAt), HasAdapter: adapter != "", MatchedAdapterID: adapter,
		}
		if g.TotalFetches > 0 {
			g.BrowserSharePct = min(100, math.Round(float64(g.BrowserFallbacks)/float64(g.TotalFetches)*1000)/10)
		}
		if adapter == "" {
			g.ProposeCommand = "edgefetch adapter-where https://" + name
		}
		gaps = append(gaps, g)
	}
	return gaps
}

func whole(f float64) int64 {
	if math.IsNaN(f) || f <= 0 {
		return 0
	}
	r := math.Round(f)
	if math.IsInf(r, 1) || r >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(r)
}
