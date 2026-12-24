package websearch

import "math"

// SummaryInput is what a hub knows when a search finishes.
type SummaryInput struct {
	Mode          string       `json:"mode"`
	Class         string       `json:"class,omitempty"`
	Cache         string       `json:"cache"`
	Calls         []CallRecord `json:"calls"`
	RerankModel   string       `json:"rerankModel,omitempty"`
	RerankMs      int64        `json:"rerankMs,omitempty"`
	RerankApplied bool         `json:"rerankApplied,omitempty"`
	TotalMs       int64        `json:"totalMs"`
	ResultCount   int          `json:"resultCount"`
}

// Summary is one search's telemetry: the row a hub stores (with its own query hash; never the raw query) and the
// compact trace returned in every response.
type Summary struct {
	Mode          string       `json:"mode"`
	Class         string       `json:"class,omitempty"`
	Cache         string       `json:"cache"`
	Providers     []CallRecord `json:"providers"`
	RerankModel   string       `json:"rerankModel,omitempty"`
	RerankMs      int64        `json:"rerankMs,omitempty"`
	RerankApplied bool         `json:"rerankApplied,omitempty"`
	TotalMs       int64        `json:"totalMs"`
	CostUSD       float64      `json:"costUsd"`
	ResultCount   int          `json:"resultCount"`
	Trace         []TraceStep  `json:"trace"`
}

// TraceStep is one step of a search, as returned to callers.
type TraceStep struct {
	Step    string  `json:"step"`
	Code    string  `json:"code,omitempty"`
	Ms      int64   `json:"ms,omitempty"`
	Hits    *int    `json:"hits,omitempty"`
	CostUSD float64 `json:"costUsd,omitempty"`
	Cached  bool    `json:"cached,omitempty"`
}

// Summarize builds a search's telemetry. Calls whose Code is raw error text are normalized with ErrorCode; skipped
// calls cost nothing.
func Summarize(in SummaryInput) Summary {
	s := Summary{
		Mode: in.Mode, Class: in.Class, Cache: in.Cache, RerankModel: in.RerankModel, RerankMs: in.RerankMs,
		RerankApplied: in.RerankApplied, TotalMs: in.TotalMs, ResultCount: in.ResultCount,
		Providers: []CallRecord{}, Trace: []TraceStep{{Step: "cache", Code: in.Cache}},
	}
	for _, c := range in.Calls {
		c.Code = normalizeCode(c.Code)
		if c.Skipped {
			c.CostUSD, c.Ms, c.Hits = 0, 0, 0
		} else if c.Cached {
			c.CostUSD = 0
		} else if c.CostUSD == 0 {
			c.CostUSD = CostOf(c.Provider)
		}
		s.CostUSD += c.CostUSD
		s.Providers = append(s.Providers, c)
		step := TraceStep{Step: c.Provider, Code: c.Code, Ms: c.Ms, CostUSD: c.CostUSD, Cached: c.Cached}
		if !c.Skipped {
			hits := c.Hits
			step.Hits = &hits
		}
		s.Trace = append(s.Trace, step)
	}
	if in.RerankModel != "" {
		code := ""
		if !in.RerankApplied {
			code = "fallback"
		}
		s.Trace = append(s.Trace, TraceStep{Step: "rerank", Code: code, Ms: in.RerankMs})
	}
	s.CostUSD = math.Round(s.CostUSD*1e6) / 1e6
	return s
}

var stableCodes = map[string]bool{
	"": true, "rate_limited": true, "cooling_down": true, "pacing_timeout": true, "breaker_open": true,
	"budget_exceeded": true, "timeout": true, "auth_rejected": true, "bad_request": true, "upstream_error": true,
	"bad_reply": true, "misconfigured": true, "unavailable": true, "deadline": true,
}

func normalizeCode(c string) string {
	if stableCodes[c] {
		return c
	}
	return ErrorCode(c)
}
