package rerank

import (
	"encoding/json"
	"testing"
)

func TestDecide(t *testing.T) {
	two := []Candidate{{Title: "a"}, {Title: "b"}}
	yes := json.RawMessage(`true`)
	for _, tc := range []struct {
		name      string
		asked     Asked
		calls     bool
		unhonored bool
		fallback  string
	}{
		{"not asked for", Asked{HasKey: true, Query: "q", Candidates: two}, false, false, ""},
		{"operator default", Asked{OperatorDefault: DefaultModel, HasKey: true, Query: "q", Candidates: two}, true, false, ""},
		{"asked for", Asked{Option: yes, HasKey: true, Query: "q", Candidates: two}, true, false, ""},
		{"no key", Asked{Option: yes, Query: "q", Candidates: two}, false, true, ""},
		{"no key, operator default", Asked{OperatorDefault: DefaultModel, Query: "q", Candidates: two}, false, false, ""},
		{"one hit", Asked{Option: yes, HasKey: true, Query: "q", Candidates: two[:1]}, false, false, ""},
		{"budget spent", Asked{Option: yes, HasKey: true, BudgetUSD: 0.001, SpentUSD: 0.001, Query: "q", Candidates: two}, false, true, "budget_exhausted"},
		{"budget spent, operator default", Asked{OperatorDefault: DefaultModel, HasKey: true, BudgetUSD: 0.001, SpentUSD: 0.001, Query: "q", Candidates: two}, false, false, ""},
		{"budget just enough", Asked{Option: yes, HasKey: true, BudgetUSD: 0.0015, SpentUSD: 0.001, Query: "q", Candidates: two}, true, false, ""},
		{"unknown model", Asked{Option: json.RawMessage(`"x/y"`), HasKey: true, Query: "q", Candidates: two}, false, true, `rerank: unsupported model "x/y"`},
	} {
		d := Decide(tc.asked)
		fallback := ""
		if d.Info != nil {
			fallback = d.Info.Fallback
		}
		if (d.Request != nil) != tc.calls || d.Unhonored != tc.unhonored || fallback != tc.fallback {
			t.Errorf("%s: %+v (fallback %q)", tc.name, d, fallback)
		}
	}
}

func TestReadReply(t *testing.T) {
	if _, _, err := ReadReply(2, 502, nil); err == nil || err.Error() != "http_502" {
		t.Errorf("err = %v", err)
	}
	order, scores, err := ReadReply(2, 200, []byte(`{"results":[{"index":1,"relevance_score":0.9},{"index":0,"relevance_score":0.2}]}`))
	if err != nil || len(scores) != 2 || order[0] != 1 {
		t.Errorf("%v %v %v", order, scores, err)
	}
}
