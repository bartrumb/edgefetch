package rerank

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDocumentCombinesTitleHostSnippetAndBoundsLength(t *testing.T) {
	d := Document(Candidate{Title: "Wool Runner", URL: "https://www.allbirds.com/products/x", Snippet: "Soft merino."})
	if d != "Wool Runner\nallbirds.com\nSoft merino." {
		t.Fatalf("document = %q", d)
	}
	long := Document(Candidate{Title: "t", Snippet: strings.Repeat("é", 2000)})
	if len(long) > docMaxChars || !strings.HasPrefix(long, "t\n") {
		t.Fatalf("long document not bounded on a rune boundary: %d bytes", len(long))
	}
}

func TestChooseAcceptsLooseOptionForms(t *testing.T) {
	for _, tc := range []struct {
		option, operator string
		want             Choice
	}{
		{"", "", Choice{}},
		{"null", "mongodb/rerank-2.5", Choice{Model: "mongodb/rerank-2.5"}},
		{"", "cohere/rerank-5-pro", Choice{Model: "cohere/rerank-5-pro"}},
		{"false", "cohere/rerank-5-pro", Choice{}},
		{`"false"`, "cohere/rerank-5-pro", Choice{}},
		{`" OFF "`, "", Choice{}},
		{"0", "x", Choice{}},
		{"true", "", Choice{Model: DefaultModel, Explicit: true}},
		{`"true"`, "mongodb/rerank-2.5", Choice{Model: "mongodb/rerank-2.5", Explicit: true}},
		{"1", "", Choice{Model: DefaultModel, Explicit: true}},
		{`" cohere/rerank-5-fast "`, "", Choice{Model: "cohere/rerank-5-fast", Explicit: true}},
		{`"bogus/model"`, "", Choice{Model: "bogus/model", Explicit: true}},
		{`{"x":1}`, "d", Choice{Model: "d"}},
	} {
		if got := Choose(json.RawMessage(tc.option), tc.operator); got != tc.want {
			t.Errorf("Choose(%s, %q) = %+v, want %+v", tc.option, tc.operator, got, tc.want)
		}
	}
}

func TestBuildRequestValidatesAndCapsCandidates(t *testing.T) {
	cands := make([]Candidate, 40)
	for i := range cands {
		cands[i] = Candidate{Title: "t", URL: "https://example.com/", Snippet: "s"}
	}
	body, err := BuildRequest("cohere/rerank-5-fast", "  what is x  ", cands)
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "cohere/rerank-5-fast" || req.Query != "what is x" || len(req.Documents) != MaxCandidates || req.TopN != MaxCandidates {
		t.Fatalf("request = %+v", req)
	}
	if _, err := BuildRequest("openai/gpt-5", "q", cands); err == nil {
		t.Fatal("a model outside the allowlist must be rejected")
	}
	if _, err := BuildRequest("cohere/rerank-5-fast", " ", cands); err == nil {
		t.Fatal("an empty query must be rejected")
	}
	if _, err := BuildRequest("cohere/rerank-5-fast", "q", cands[:1]); err == nil {
		t.Fatal("a single candidate has nothing to reorder")
	}
}

func TestParseResponseRejectsMalformedReplies(t *testing.T) {
	ok, err := ParseResponse([]byte(`{"results":[{"index":1,"relevance_score":0.9},{"index":0,"relevance_score":0.1}]}`), 2)
	if err != nil || len(ok) != 2 || ok[0].Index != 1 {
		t.Fatalf("valid reply: %v %+v", err, ok)
	}
	for _, bad := range []string{
		`{"results":[]}`,
		`{"results":[{"index":2,"relevance_score":0.5}]}`,
		`{"results":[{"index":-1,"relevance_score":0.5}]}`,
		`{"results":[{"index":0,"relevance_score":0.5},{"index":0,"relevance_score":0.4}]}`,
		`not json`,
	} {
		if _, err := ParseResponse([]byte(bad), 2); err == nil {
			t.Errorf("reply %s should be rejected", bad)
		}
	}
}

func TestBlendPromotesRerankerChoiceButKeepsFusedPriorAsTiebreak(t *testing.T) {
	// Reranker strongly prefers the fused hit.
	order, blended := Blend(4, []Score{{Index: 2, Relevance: 0.95}, {Index: 0, Relevance: 0.30}, {Index: 1, Relevance: 0.20}, {Index: 3, Relevance: 0.10}}, 0.7)
	if order[0] != 2 || order[1] != 0 {
		t.Fatalf("order = %v blended = %v", order, blended)
	}
	// Equal relevance everywhere: the fused order wins.
	order, _ = Blend(3, []Score{{Index: 0, Relevance: 0.5}, {Index: 1, Relevance: 0.5}, {Index: 2, Relevance: 0.5}}, 0.7)
	if order[0] != 0 || order[1] != 1 || order[2] != 2 {
		t.Fatalf("flat relevance must keep fused order, got %v", order)
	}
	// A small reranker preference does not overturn a large fused-rank gap at a low weight.
	order, _ = Blend(5, []Score{{Index: 4, Relevance: 0.51}, {Index: 0, Relevance: 0.50}}, 0.1)
	if order[0] != 0 {
		t.Fatalf("low weight should keep the fused leader, got %v", order)
	}
	// Invalid weight falls back to the default; unscored candidates sink.
	order, _ = Blend(3, []Score{{Index: 1, Relevance: 0.9}}, -1)
	if order[0] != 1 {
		t.Fatalf("default weight blend = %v", order)
	}
	// When scored < n, unscored items must never outrank positively scored items.
	order, blended = Blend(4, []Score{{Index: 2, Relevance: 0.9}, {Index: 3, Relevance: 0.05}}, 0.7)
	if order[0] != 2 || order[1] != 3 {
		t.Fatalf("positively scored item 3 was outranked by unscored tail/head: order=%v blended=%v", order, blended)
	}
	if blended[3] <= blended[0] || blended[3] <= blended[1] {
		t.Fatalf("expected blended[3] > unscored blended[0],blended[1], got %v", blended)
	}
}

func TestVoyageAliasesCanonicalizeToMongoDBSlugs(t *testing.T) {
	cands := []Candidate{{Title: "a", URL: "https://a.example/"}, {Title: "b", URL: "https://b.example/"}}
	cases := []struct{ in, want string }{
		{"mongodb/rerank-2.5", "mongodb/rerank-2.5"},
		{"mongodb/rerank-2.5-lite", "mongodb/rerank-2.5-lite"},
		{"voyage/rerank-2.5", "mongodb/rerank-2.5"},
		{"voyage/rerank-2.5-lite", "mongodb/rerank-2.5-lite"},
		{"voyageai/rerank-2.5", "mongodb/rerank-2.5"},
		{"voyageai/rerank-2.5-lite", "mongodb/rerank-2.5-lite"},
		{" Voyage/Rerank-2.5 ", "mongodb/rerank-2.5"},
		{"cohere/rerank-5-fast", "cohere/rerank-5-fast"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			opt, _ := json.Marshal(tc.in)
			if got := Choose(opt, "").Model; got != tc.want {
				t.Fatalf("Choose(%q).Model = %q, want %q", tc.in, got, tc.want)
			}
			if got := Choose(nil, tc.in).Model; got != tc.want {
				t.Fatalf("Choose(nil, operator default %q).Model = %q, want %q", tc.in, got, tc.want)
			}
			if got := Choose([]byte("true"), tc.in).Model; got != tc.want {
				t.Fatalf("Choose(true, operator default %q).Model = %q, want %q", tc.in, got, tc.want)
			}
			if !AllowedModel(tc.in) {
				t.Fatalf("AllowedModel(%q) = false", tc.in)
			}
			body, err := BuildRequest(tc.in, "q", cands)
			if err != nil {
				t.Fatalf("BuildRequest(%q): %v", tc.in, err)
			}
			var req struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(body, &req); err != nil || req.Model != tc.want {
				t.Fatalf("BuildRequest(%q) model = %q (err %v), want %q", tc.in, req.Model, err, tc.want)
			}
		})
	}
	if _, err := BuildRequest("voyage/rerank-9", "q", cands); err == nil {
		t.Fatal("an unknown voyage model must still be rejected")
	}
}
