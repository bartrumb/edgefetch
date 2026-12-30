package hubevent

import (
	"math"
	"testing"
)

func TestBoundedHandlesNaNInfAndUnmarshalable(t *testing.T) {
	ev := Event{
		Name:    "test",
		Summary: "sum",
		Details: map[string]any{
			"nan": math.NaN(),
			"inf": math.Inf(1),
			"bad": func() {},
		},
	}
	out := ev.Bounded()
	if out.Details["nan"] != "NaN" || out.Details["inf"] != "+Inf" || out.Details["bad"] != "[unmarshalable]" {
		t.Fatalf("unexpected Bounded() details: %+v", out.Details)
	}
}
