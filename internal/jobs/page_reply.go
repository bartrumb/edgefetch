package jobs

import (
	"encoding/json"
	"math"
)

// PageRequest is one page a jobs call asks its scraper for.
type PageRequest struct {
	URL                  string   `json:"url"`
	RenderMode           string   `json:"renderMode,omitempty"`
	DiscoverLLMsTxt      *bool    `json:"discoverLlmsTxt,omitempty"`
	PreferOriginMarkdown *bool    `json:"preferOriginMarkdown,omitempty"`
	OnlyMainContent      *bool    `json:"onlyMainContent,omitempty"`
	Ephemeral            bool     `json:"ephemeral,omitempty"`
	MaxChars             int      `json:"maxChars,omitempty"`
	ATSLiteBoard         bool     `json:"atsLiteBoard,omitempty"`
	Formats              []string `json:"formats,omitempty"`
	Target               string   `json:"target,omitempty"`
	Site                 string   `json:"site,omitempty"`
}

// PageReply is what the scraper answered. It is shared between callers and never changed once made.
type PageReply struct {
	// Status is the scrape's own status. PageStatus and UpstreamStatus are the site's, when the scraper reported them.
	Status         int  `json:"-"`
	OK             bool `json:"ok"`
	PageStatus     *int `json:"status,omitempty"`
	UpstreamStatus *int `json:"upstreamStatus,omitempty"`

	Error         string `json:"error,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	Problem       string `json:"problem,omitempty"`
	BlockedReason string `json:"blockedReason,omitempty"`
	// Blocked is the reason inside the reply's `blocked` object.
	Blocked      string `json:"blocked,omitempty"`
	ContentState string `json:"contentState,omitempty"`
	ExtractorID  string `json:"extractorId,omitempty"`
	FinalURL     string `json:"finalUrl,omitempty"`

	Markdown      string                `json:"markdown,omitempty"`
	HTML          string                `json:"rawHtml,omitempty"`
	Title         string                `json:"title,omitempty"`
	PublishedTime string                `json:"publishedTime,omitempty"`
	JobPosting    *StructuredJobPosting `json:"jobPosting,omitempty"`
	Links         []string              `json:"links,omitempty"`
	// Jobs and Records are nil when the scraper returned no such list, and empty when it returned an empty one.
	Jobs       []StructuredJobRecord `json:"jobs"`
	Records    []map[string]any      `json:"records"`
	Total      *int                  `json:"total,omitempty"`
	Truncated  bool                  `json:"truncated,omitempty"`
	NextCursor string                `json:"nextCursor,omitempty"`

	fromBoardStore bool
}

func (r *PageReply) good() bool { return r.Status == 200 && r.OK }

// siteStatus is the status the site gave, or the scrape's own when no site answered.
func (r *PageReply) siteStatus() int {
	if r.PageStatus != nil && *r.PageStatus > 0 {
		return *r.PageStatus
	}
	return r.Status
}

const (
	pageErrorBudget  = "jobs_scrape_budget_exceeded"
	pageErrorTimeout = "jobs_item_timeout"
	pageErrorFailed  = "jobs_item_failed"
)

func (r *PageReply) overBudget() bool { return r.Error == pageErrorBudget }

func (r *PageReply) timedOut() bool { return r.Error == pageErrorTimeout || r.Status == 504 }

// PageReplyFromBody reads a scrape response body. Fields of an unexpected type are treated as missing.
func PageReplyFromBody(status int, body map[string]any) *PageReply {
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	r := &PageReply{
		Status: status, OK: body["ok"] == true,
		PageStatus: wholeNumber(body["status"]), UpstreamStatus: wholeNumber(body["upstreamStatus"]),
		Error: str(body, "error"), Outcome: str(body, "outcome"), Problem: str(body, "problem"),
		BlockedReason: str(body, "blockedReason"), ContentState: str(body, "contentState"),
		ExtractorID: str(body, "extractorId"), FinalURL: str(body, "finalUrl"),
		Markdown: str(body, "markdown"), NextCursor: str(body, "nextCursor"),
		Total: wholeNumber(body["total"]), Truncated: body["truncated"] == true,
	}
	if _, ok := body["problem"].(string); !ok {
		r.Problem = str(body, "message")
	}
	if html, ok := body["rawHtml"].(string); ok {
		r.HTML = html
	} else {
		r.HTML = str(body, "html")
	}
	var blocked struct {
		Reason any `json:"reason"`
	}
	if decodeField(body["blocked"], &blocked) {
		if reason, ok := blocked.Reason.(string); ok {
			r.Blocked = reason
		}
	}
	var meta map[string]any
	if decodeField(body["metadata"], &meta) {
		r.Title, r.PublishedTime = str(meta, "title"), str(meta, "publishedTime")
	}
	if jp := (*StructuredJobPosting)(nil); decodeField(body["jobPosting"], &jp) {
		r.JobPosting = jp
	}
	if list := []StructuredJobRecord(nil); decodeField(body["jobs"], &list) {
		r.Jobs = append(make([]StructuredJobRecord, 0, len(list)), list...)
	}
	if list := []map[string]any(nil); decodeField(body["records"], &list) {
		r.Records = append(make([]map[string]any, 0, len(list)), list...)
	}
	var links []any
	if typed, ok := body["links"].([]string); ok {
		r.Links = typed
	} else if decodeField(body["links"], &links) {
		for _, l := range links {
			if s, isStr := l.(string); isStr {
				r.Links = append(r.Links, s)
			}
		}
	}
	return r
}

// decodeField copies v into out, through JSON when the types differ. It reports false for a missing or unusable value.
func decodeField[T any](v any, out *T) bool {
	if v == nil {
		return false
	}
	if typed, ok := v.(T); ok {
		*out = typed
		return true
	}
	raw, err := json.Marshal(v)
	if err != nil || string(raw) == "null" {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

func number(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case *int:
		if n == nil {
			return 0, false
		}
		f = float64(*n)
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	return f, !math.IsNaN(f) && !math.IsInf(f, 0)
}

func wholeNumber(v any) *int {
	f, ok := number(v)
	if !ok {
		return nil
	}
	n, ok := finiteInt(f)
	if !ok {
		return nil
	}
	return intPtr(n)
}
