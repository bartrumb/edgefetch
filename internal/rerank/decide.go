package rerank

import (
	"encoding/json"
	"fmt"
)

// estimatedCostUSD is what one call is taken to cost when the search has a budget.
const estimatedCostUSD = 0.0005

// Asked is a finished search that may be reranked.
type Asked struct {
	Option          json.RawMessage `json:"option"` // the caller's `rerank`
	OperatorDefault string          `json:"operatorDefault"`
	HasKey          bool            `json:"hasKey"`
	SpentUSD        float64         `json:"spentUsd"`
	BudgetUSD       float64         `json:"budgetUsd"` // 0 is no limit
	Query           string          `json:"query"`
	Candidates      []Candidate     `json:"candidates"`
}

// Request is the call to make. The hub adds the key.
type Request struct {
	Model     string `json:"model"`
	Endpoint  string `json:"endpoint"`
	Body      string `json:"body"`
	N         int    `json:"n"` // how many candidates it holds
	TimeoutMs int64  `json:"timeoutMs"`
}

// Info is what the search reply says about reranking.
type Info struct {
	Model      string `json:"model"`
	Applied    bool   `json:"applied"`
	Candidates int    `json:"candidates"`
	LatencyMs  int64  `json:"latencyMs"`
	Fallback   string `json:"fallback,omitempty"` // why the order stayed as it was
}

// Decision says whether to rerank. Without a Request the order stays.
type Decision struct {
	Request *Request `json:"request,omitempty"`
	Info    *Info    `json:"info,omitempty"`
	// Unhonored is set when the caller asked for reranking and does not get it.
	Unhonored bool `json:"unhonored,omitempty"`
}

// Decide decides whether a search is reranked, and with which request.
func Decide(a Asked) Decision {
	choice := Choose(a.Option, a.OperatorDefault)
	if choice.Model == "" {
		return Decision{}
	}
	if a.BudgetUSD > 0 && a.SpentUSD+estimatedCostUSD > a.BudgetUSD+1e-12 { // the margin is for rounding
		if !choice.Explicit {
			return Decision{}
		}
		return Decision{Unhonored: true, Info: &Info{Model: choice.Model, Fallback: "budget_exhausted"}}
	}
	if !a.HasKey {
		return Decision{Unhonored: choice.Explicit}
	}
	if len(a.Candidates) < 2 {
		return Decision{}
	}
	body, err := BuildRequest(choice.Model, a.Query, a.Candidates)
	if err != nil {
		return Decision{Unhonored: choice.Explicit, Info: &Info{Model: choice.Model, Fallback: err.Error()}}
	}
	return Decision{Request: &Request{
		Model: choice.Model, Endpoint: Endpoint, Body: string(body), N: Head(len(a.Candidates)), TimeoutMs: Timeout.Milliseconds(),
	}}
}

// ReadReply returns the new order of the n candidates sent, and their scores.
func ReadReply(n, status int, body []byte) (order []int, scores []float64, err error) {
	if status < 200 || status > 299 {
		return nil, nil, fmt.Errorf("http_%d", status)
	}
	found, err := ParseResponse(body, n)
	if err != nil {
		return nil, nil, err
	}
	order, scores = Blend(n, found, DefaultWeight)
	return order, scores, nil
}
