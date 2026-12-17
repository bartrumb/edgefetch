package dsl

import (
	"encoding/json"
	"testing"
)

func neverGuardTestSpec(t *testing.T, raw string) Spec {
	t.Helper()
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNeverGuardNeverEmits(t *testing.T) {
	never := neverGuardTestSpec(t, `{"guard":{"never":true},"source":{"kind":"html"},"emit":{"titleTemplate":"T","bullets":[{"label":"A","template":"x"}]}}`)
	always := neverGuardTestSpec(t, `{"source":{"kind":"html"},"emit":{"titleTemplate":"T","bullets":[{"label":"A","template":"x"}]}}`)
	bodies := []string{"", "plain", "<html><head><title>T</title></head><body><h1>T</h1><p>body</p></body></html>", `{"a":1}`}
	for _, b := range bodies {
		if doc, ok := Execute(never, Input{Body: b, URL: "https://example.com/p"}, ExecuteOptions{}); ok || doc != nil {
			t.Fatalf("never spec emitted on %q: %+v", b, doc)
		}
	}
	// Control: the same spec without the guard emits, so the guard (not the emit block) is what stops it.
	if _, ok := Execute(always, Input{Body: bodies[2], URL: "https://example.com/p"}, ExecuteOptions{}); !ok {
		t.Fatal("control spec without guard.never should emit")
	}
}

func TestNeverGuardInVariantStopsDispatch(t *testing.T) {
	spec := neverGuardTestSpec(t, `{"variants":[
		{"when":{"probeContains":["captcha"]},"extract":{"guard":{"never":true},"source":{"kind":"html"},"emit":{"titleTemplate":""}}},
		{"when":{"cssExists":"h1"},"extract":{"source":{"kind":"html"},"vars":{"t":{"cssText":["h1"]}},"emit":{"titleTemplate":"{t}"}}}
	]}`)
	if _, ok := Execute(spec, Input{Body: `<html><body><h1>Captcha check</h1></body></html>`, URL: "https://example.com/"}, ExecuteOptions{}); ok {
		t.Fatal("a matched never branch must not fall through to later variants")
	}
	doc, ok := Execute(spec, Input{Body: `<html><body><h1>Real page</h1></body></html>`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil || doc.Title != "Real page" {
		t.Fatalf("second variant should emit, got ok=%v doc=%+v", ok, doc)
	}
}

func TestNeverGuardFalseIsNoOp(t *testing.T) {
	spec := neverGuardTestSpec(t, `{"guard":{"never":false},"source":{"kind":"html"},"emit":{"titleTemplate":"T","bullets":[{"label":"A","template":"x"}]}}`)
	if _, ok := Execute(spec, Input{Body: "<html><body><p>x</p></body></html>", URL: "https://example.com/"}, ExecuteOptions{}); !ok {
		t.Fatal("never: false must not block emission")
	}
}

func TestValidateNeverGuard(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want string
	}{
		"none":        {`{"source":{"kind":"html"},"emit":{"titleTemplate":"T"}}`, ""},
		"alone":       {`{"guard":{"never":true},"source":{"kind":"html"},"emit":{"titleTemplate":""}}`, ""},
		"probe":       {`{"guard":{"never":true,"requireAnyProbe":["<"]},"source":{"kind":"html"},"emit":{"titleTemplate":""}}`, NeverGuardErrOtherKeys},
		"empty-slice": {`{"guard":{"never":true,"rejectAnyProbe":[]},"source":{"kind":"html"},"emit":{"titleTemplate":""}}`, NeverGuardErrOtherKeys},
		"fallback":    {`{"guard":{"never":true},"source":{"kind":"html"},"emit":{"titleTemplate":""},"fallback":{"source":{"kind":"html"},"emit":{"titleTemplate":"T"}}}`, NeverGuardErrBranches},
	}
	for name, tc := range cases {
		if got := ValidateNeverGuard(neverGuardTestSpec(t, tc.raw)); got != tc.want {
			t.Errorf("%s: got %q want %q", name, got, tc.want)
		}
	}
	var s Spec
	err := json.Unmarshal([]byte(`{"defaults":{"guard":{"never":true}},"source":{"kind":"html"},"emit":{"titleTemplate":""}}`), &s)
	if err == nil || err.Error() != "dsl: defaults."+NeverGuardErrDefaults {
		t.Fatalf("defaults.guard.never: got %v", err)
	}
}
