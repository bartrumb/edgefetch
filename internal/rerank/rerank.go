// Package rerank re-orders fused web-search candidates with a hosted cross-encoder reranker (OpenRouter's
// /api/v1/rerank, which serves Cohere and Voyage/MongoDB rerank models).
//
// A web search (websearch.Search) calls Decide and ReadReply, and the hub that runs it sends the request: the self-hosted
// hub with Send, and the Cloudflare hub with fetch. Reranking is advisory: any failure, timeout or malformed reply leaves the reciprocal-rank-fusion order unchanged.
package rerank

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Endpoint is OpenRouter's rerank API.
const Endpoint = "https://openrouter.ai/api/v1/rerank"

// DefaultModel is used when reranking is enabled without naming a model.
const DefaultModel = "cohere/rerank-5-fast"

const (
	// MaxCandidates bounds how many fused hits are sent; reranking deeper than this rarely changes the top results.
	MaxCandidates = 25
	// docMaxChars bounds each candidate's document (title, host and snippet) so a request stays a few thousand tokens.
	docMaxChars = 1_200
	// maxQueryChars bounds the query sent upstream.
	maxQueryChars = 1_000
	// DefaultWeight is the share of the final score taken from the reranker; the rest comes from the fused rank, so
	// two engines agreeing on a hit still counts when the reranker is unsure.
	DefaultWeight = 0.7
	// Timeout bounds the rerank call; search falls back to the fused order past it.
	Timeout = 2500 * time.Millisecond
	// maxResponseBytes bounds the rerank reply.
	maxResponseBytes = 1 << 20
)

// The HTTP client (Send) lives in client.go behind !wasip1: net/http would pull crypto/tls into the WASM engine,
// which does not need it (the Worker sends the request itself).

// allowedModels are the OpenRouter rerank models a caller or operator may select.
var allowedModels = map[string]bool{
	"cohere/rerank-5-fast":    true,
	"cohere/rerank-5-pro":     true,
	"cohere/rerank-4-fast":    true,
	"cohere/rerank-4-pro":     true,
	"cohere/rerank-v3.5":      true,
	"mongodb/rerank-2.5":      true,
	"mongodb/rerank-2.5-lite": true,
}

// modelAliases map the names Voyage AI publishes its rerankers under to the slugs OpenRouter serves them as. OpenRouter
// lists Voyage's models under the mongodb/ prefix, so "voyage/rerank-2.5" would otherwise be rejected as unknown.
var modelAliases = map[string]string{
	"voyage/rerank-2.5":        "mongodb/rerank-2.5",
	"voyage/rerank-2.5-lite":   "mongodb/rerank-2.5-lite",
	"voyageai/rerank-2.5":      "mongodb/rerank-2.5",
	"voyageai/rerank-2.5-lite": "mongodb/rerank-2.5-lite",
}

// CanonicalModel returns the OpenRouter slug for model: aliases (voyage/ and voyageai/ rerank-2.5 and -lite) map to
// their mongodb/ slug and known IDs match case-insensitively. Anything else is returned trimmed but unchanged, so an
// unknown name is still reported as the caller gave it.
func CanonicalModel(model string) string {
	model = strings.TrimSpace(model)
	key := strings.ToLower(model)
	if c, ok := modelAliases[key]; ok {
		return c
	}
	if allowedModels[key] {
		return key
	}
	return model
}

// AllowedModel reports whether model is a supported rerank model ID or an alias of one.
func AllowedModel(model string) bool { return allowedModels[CanonicalModel(model)] }

// Choice is the rerank decision for one search request.
type Choice struct {
	// Model is the model to call; empty when reranking is off.
	Model string `json:"model"`
	// Explicit reports that the caller asked for reranking (so a missing key or bad model is an unhonored option).
	Explicit bool `json:"explicit"`
}

// Choose resolves a request's `rerank` option against the operator default (SEARCH_RERANK_MODEL). The option is
// raw JSON because callers send it loosely: MCP clients that do not know the field pass `false` as the string
// "false". Absent or null uses the operator default; false, "false", "off", "no", "none" and "0" turn it off; true,
// "true", "on", "yes" and "1" use the operator default or DefaultModel; any other string names a model (validated
// later by BuildRequest, so an unknown name is reported, not silently swapped). Model names, the operator default
// included, are canonicalized (see CanonicalModel).
func Choose(option json.RawMessage, operatorDefault string) Choice {
	operatorDefault = CanonicalModel(operatorDefault)
	raw := strings.TrimSpace(string(option))
	if raw == "" || raw == "null" {
		return Choice{Model: operatorDefault}
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Choice{Model: operatorDefault}
	}
	on := func() Choice {
		if operatorDefault != "" {
			return Choice{Model: operatorDefault, Explicit: true}
		}
		return Choice{Model: DefaultModel, Explicit: true}
	}
	switch t := v.(type) {
	case bool:
		if t {
			return on()
		}
		return Choice{}
	case float64:
		if t != 0 {
			return on()
		}
		return Choice{}
	case string:
		switch s := strings.TrimSpace(t); strings.ToLower(s) {
		case "", "false", "off", "no", "none", "0":
			return Choice{}
		case "true", "on", "yes", "1":
			return on()
		default:
			return Choice{Model: CanonicalModel(s), Explicit: true}
		}
	}
	return Choice{Model: operatorDefault}
}

// Candidate is one fused search hit offered to the reranker, in fused (best-first) order.
type Candidate struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Score is one reranker judgement: Index into the candidates sent and its relevance (higher is better).
type Score struct {
	Index     int     `json:"index"`
	Relevance float64 `json:"relevance_score"`
}

// Document renders a candidate as the text the reranker judges: title, host and snippet, bounded in length.
func Document(c Candidate) string {
	var b strings.Builder
	if t := strings.TrimSpace(c.Title); t != "" {
		b.WriteString(t)
	}
	if u, err := url.Parse(strings.TrimSpace(c.URL)); err == nil && u.Hostname() != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."))
	}
	if s := strings.TrimSpace(c.Snippet); s != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	return truncateRunes(b.String(), docMaxChars)
}

func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Head returns how many leading candidates are sent (at most MaxCandidates).
func Head(n int) int { return min(n, MaxCandidates) }

// BuildRequest returns the JSON body for a rerank call over the first Head(len(cands)) candidates.
func BuildRequest(model, query string, cands []Candidate) ([]byte, error) {
	model = CanonicalModel(model)
	if !AllowedModel(model) {
		return nil, fmt.Errorf("rerank: unsupported model %q", model)
	}
	query = truncateRunes(strings.TrimSpace(query), maxQueryChars)
	if query == "" {
		return nil, errors.New("rerank: empty query")
	}
	n := Head(len(cands))
	if n < 2 {
		return nil, errors.New("rerank: fewer than two candidates")
	}
	docs := make([]string, n)
	for i := range n {
		docs[i] = Document(cands[i])
	}
	return json.Marshal(struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}{Model: model, Query: query, Documents: docs, TopN: n})
}

// ParseResponse reads a rerank reply for n candidates. It rejects out-of-range or duplicate indexes and
// non-finite scores, so a malformed reply can never reorder results.
func ParseResponse(body []byte, n int) ([]Score, error) {
	var reply struct {
		Results []Score `json:"results"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("rerank: decode reply: %w", err)
	}
	if len(reply.Results) == 0 {
		return nil, errors.New("rerank: empty reply")
	}
	seen := make(map[int]bool, len(reply.Results))
	for _, s := range reply.Results {
		if s.Index < 0 || s.Index >= n || seen[s.Index] || math.IsNaN(s.Relevance) || math.IsInf(s.Relevance, 0) {
			return nil, fmt.Errorf("rerank: invalid result index %d or score", s.Index)
		}
		seen[s.Index] = true
	}
	return reply.Results, nil
}

// Blend returns the new order of the first n candidates (indexes into the fused order) and each one's blended score
// in [0, 1]. The final score is weight × min-max-normalised relevance + (1 − weight) × fused-rank prior
// (1 for the top fused hit, falling linearly). Candidates the reranker did not score get relevance 0. Ties keep the
// fused order. A weight outside (0, 1] uses DefaultWeight.
func Blend(n int, scores []Score, weight float64) (order []int, blended []float64) {
	if weight <= 0 || weight > 1 || math.IsNaN(weight) {
		weight = DefaultWeight
	}
	if n <= 0 {
		return nil, nil
	}
	rel := make([]float64, n)
	scored := make([]bool, n)
	posScored := make([]bool, n)
	scoredCount := 0
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range scores {
		if s.Index >= 0 && s.Index < n {
			if !scored[s.Index] {
				scored[s.Index] = true
				scoredCount++
			}
			if s.Relevance > 0 {
				posScored[s.Index] = true
			}
			lo, hi = math.Min(lo, s.Relevance), math.Max(hi, s.Relevance)
		}
	}
	if scoredCount > 0 && scoredCount < n && lo > 0 {
		lo = 0
	}
	for _, s := range scores {
		if s.Index < 0 || s.Index >= n {
			continue
		}
		if hi > lo {
			rel[s.Index] = (s.Relevance - lo) / (hi - lo)
		} else {
			rel[s.Index] = 1
		}
	}
	blended = make([]float64, n)
	order = make([]int, n)
	minPosBlended := math.Inf(1)
	for i := range n {
		prior := 1.0
		if n > 1 {
			prior = 1 - float64(i)/float64(n)
		}
		blended[i] = weight*rel[i] + (1-weight)*prior
		if posScored[i] && blended[i] < minPosBlended {
			minPosBlended = blended[i]
		}
		order[i] = i
	}
	if scoredCount > 0 && scoredCount < n && !math.IsInf(minPosBlended, 1) {
		unscoredScale := min(1-weight, minPosBlended*0.99)
		for i := range n {
			if !scored[i] {
				prior := 1.0
				if n > 1 {
					prior = 1 - float64(i)/float64(n)
				}
				blended[i] = unscoredScale * prior
			}
		}
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case blended[a] > blended[b]:
			return -1
		case blended[a] < blended[b]:
			return 1
		}
		return 0
	})
	return order, blended
}
