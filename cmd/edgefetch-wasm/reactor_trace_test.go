package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/otlp"
)

func TestHandleTraceRPCOTLPPrepare(t *testing.T) {
	// 1. Endpoint with user:pass must be rejected (url == "").
	out, handled, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "https://user:pass@collector.example/otlp",
		"service": "edgefetch-hub",
		"version": "2.9.4",
		"spans": [{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.http","startTimeMs":1000,"endTimeMs":1010,"statusOk":true}]
	}`))
	if err != nil || !handled {
		t.Fatalf("otlp_prepare err=%v handled=%v", err, handled)
	}
	m := out.(map[string]any)
	if m["url"] != "" {
		t.Errorf("user:pass endpoint was accepted: url=%v", m["url"])
	}

	// 2. Negative and overflow timestamps must not emit negative UnixNano strings.
	out2, _, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "https://collector.example",
		"service": "edgefetch-hub",
		"version": "2.9.4",
		"spans": [
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.http","startTimeMs":-5000,"endTimeMs":-1000,"statusOk":true},
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("c", 16)+`","name":"edgefetch.http","startTimeMs":999999999999999,"endTimeMs":999999999999999,"statusOk":true}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := out2.(map[string]any)["body"].(string)
	if body == "" || strings.Contains(body, `"-`) {
		t.Errorf("bad body for extreme timestamps: %s", body)
	}

	// 3. mayReport is computed in Go (true for WAF/challenge spans, false for clean ok spans).
	outWAF, _, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "",
		"spans": [{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.fetch","startTimeMs":1000,"endTimeMs":1010,"statusOk":true,"attributes":{"waf.vendor":"cloudflare"}}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if outWAF.(map[string]any)["mayReport"] != true {
		t.Errorf("expected mayReport=true for waf.vendor span, got %v", outWAF.(map[string]any)["mayReport"])
	}

	outOK, _, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "",
		"spans": [{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.fetch","startTimeMs":1000,"endTimeMs":1010,"statusOk":true,"attributes":{"crawler.outcome":"ok"}}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if outOK.(map[string]any)["mayReport"] != false {
		t.Errorf("expected mayReport=false for ok span, got %v", outOK.(map[string]any)["mayReport"])
	}

	// 4. unauth_rejected skips OTLP body/headers serialization.
	outUnauth, _, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "https://collector.example",
		"headers": "Authorization=Bearer%20tok",
		"spans": [
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.http","kind":2,"startTimeMs":1000,"endTimeMs":1010,"statusOk":false,"attributes":{"http.response.status_code":401,"url.path":"/v1/scrape"}},
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("c", 16)+`","name":"edgefetch.scrape","startTimeMs":1000,"endTimeMs":1010,"statusOk":false}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	um := outUnauth.(map[string]any)
	if um["body"] != nil || um["headers"] != nil {
		t.Errorf("expected unauth_rejected to skip body/headers serialization, got body=%v headers=%v", um["body"], um["headers"])
	}

	// 5. Authenticated flag overrides unauth_rejected in Go and preserves OTLP body/headers.
	outAuth403, _, err := handleTraceRPC("otlp_prepare", json.RawMessage(`{
		"endpoint": "https://collector.example",
		"authenticated": true,
		"service": "edgefetch-hub",
		"version": "2.9.4",
		"spans": [
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("b", 16)+`","name":"edgefetch.http","kind":2,"startTimeMs":1000,"endTimeMs":1010,"statusOk":false,"attributes":{"http.response.status_code":403,"url.path":"/v1/scrape"}},
			{"traceId":"`+strings.Repeat("a", 32)+`","spanId":"`+strings.Repeat("c", 16)+`","name":"edgefetch.scrape","startTimeMs":1000,"endTimeMs":1010,"statusOk":false}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	am := outAuth403.(map[string]any)
	if bodyStr, _ := am["body"].(string); am["audience"] != "authenticated" && am["audience"] != otlp.Authenticated || bodyStr == "" {
		t.Errorf("authenticated 403 trace dropped body: audience=%v body=%q", am["audience"], bodyStr)
	}
}

func TestHandleTraceRPCRateLimitKey(t *testing.T) {
	for in, want := range map[string]string{
		"":                      "local",
		"::1":                   "127.0.0.1",
		"2001:db8:abcd:1234::1": "2001:0db8:abcd:1234::/64",
		"1.2.3.4:8080, 5.6.7.8": "1.2.3.4",
		"not-an-ip":             "not-an-ip",
	} {
		payload, _ := json.Marshal(map[string]string{"text": in})
		out, handled, err := handleTraceRPC("rate_limit_key", payload)
		if err != nil || !handled {
			t.Fatalf("rate_limit_key(%q) err=%v handled=%v", in, err, handled)
		}
		if got := out.(map[string]any)["text"]; got != want {
			t.Errorf("rate_limit_key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrubSecretsFromTextBoundsAndTrims(t *testing.T) {
	meta := []byte(`{"op":"scrub_secrets_from_text","meta":{"secrets":["EXTRA_SECRET"]}}`)
	got, _, err := dispatchWasmRawStrRPC(meta, "   token=CANARY EXTRA_SECRET "+strings.Repeat("z", 400)+"   ")
	if err != nil {
		t.Fatalf("scrub_secrets_from_text err=%v", err)
	}
	if !strings.HasPrefix(got, "token=[REDACTED] [redacted] ") || strings.Contains(got, "CANARY") || strings.Contains(got, "EXTRA_SECRET") || len(got) != 256 {
		t.Errorf("scrub_secrets_from_text = %q (len=%d), want trimmed 256-byte redacted text", got, len(got))
	}
}
