package otlp

import (
	"encoding/json"
	"maps"
	"math"
	"strings"
	"testing"
	"time"
)

func TestTracesURL(t *testing.T) {
	for _, tc := range [][2]string{
		{"", ""},
		{"   ", ""},
		{"://bad", ""},
		{"not a url", ""},
		{"ftp://otel.example.com", ""},
		{"https:///nohost", ""},
		{"https://:4318", ""},
		{"http://:80/otlp", ""},
		{"https://user:pass@otel.example.com", ""},
		{"https://user@otel.example.com/otlp", ""},
		{"https://otel.example.com/#part", ""},
		{"https://otel.example.com", "https://otel.example.com/v1/traces"},
		{"https://otel.example.com/collector/", "https://otel.example.com/collector/v1/traces"},
		{"https://otel.example.com/custom/v1/traces", "https://otel.example.com/custom/v1/traces"},
	} {
		if got := TracesURL(tc[0]); got != tc[1] {
			t.Errorf("TracesURL(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestHeaders(t *testing.T) {
	for raw, want := range map[string]map[string]string{
		"   ": {},
		"noequals,=emptykey,bad\nkey=val,k=bad\rval,k2=ok%20val,k3=%ZZ":                                 {"k2": "ok val", "k3": "%ZZ"},
		"Authorization=Bearer%20tok,x-crlf=val%0d%0aX-Evil:%201,__proto__=bad,host=evil.test,bad key=v": {"Authorization": "Bearer tok"},
		"Content-Length=99,Transfer-Encoding=chunked,Connection=close,x-team=a=b":                       {"x-team": "a=b"},
	} {
		if got := Headers(raw); !maps.Equal(got, want) {
			t.Errorf("Headers(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestBody(t *testing.T) {
	start := time.UnixMilli(1_700_000_000_000)
	raw, err := Body("svc", "1.0", []Span{{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "1122334455667788", ParentSpanID: "8877665544332211",
		Name: strings.Repeat("n", 200), Start: start, End: start.Add(-time.Second), ErrorMessage: "boom",
		Attributes: map[string]any{"i": 42, "f": 3.5, "b": true, "s": "x", "nan": math.NaN(), "other": struct{}{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		ResourceSpans []struct {
			ScopeSpans []struct {
				Spans []struct {
					Name, ParentSpanID, StartTimeUnixNano, EndTimeUnixNano string
					Kind                                                   int
					Attributes                                             []struct {
						Key   string
						Value map[string]any
					}
					Status struct {
						Code    int
						Message string
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	span := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
	if len(span.Name) != maxNameBytes || span.Kind != 1 || span.ParentSpanID != "8877665544332211" {
		t.Errorf("span = %+v", span)
	}
	if span.StartTimeUnixNano != "1700000000000000000" || span.EndTimeUnixNano != span.StartTimeUnixNano {
		t.Errorf("a span may not end before it starts: %s to %s", span.StartTimeUnixNano, span.EndTimeUnixNano)
	}
	if span.Status.Code != 2 || span.Status.Message != "boom" {
		t.Errorf("status = %+v", span.Status)
	}
	longErrRaw, err := Body("svc", "1.0", []Span{{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "1122334455667788",
		Name: "err", Start: start, End: start, ErrorMessage: strings.Repeat("e", 600),
	}})
	if err != nil {
		t.Fatal(err)
	}
	var longErrGot struct {
		ResourceSpans []struct {
			ScopeSpans []struct {
				Spans []struct {
					Status struct{ Message string }
				}
			}
		}
	}
	if err := json.Unmarshal(longErrRaw, &longErrGot); err != nil {
		t.Fatal(err)
	}
	if msg := longErrGot.ResourceSpans[0].ScopeSpans[0].Spans[0].Status.Message; len(msg) != maxErrorBytes {
		t.Errorf("unredacted ErrorMessage length = %d, want %d", len(msg), maxErrorBytes)
	}
	values := map[string]any{}
	for _, a := range span.Attributes {
		for _, v := range a.Value {
			values[a.Key] = v
		}
	}
	if want := map[string]any{"i": "42", "f": 3.5, "b": true, "s": "x"}; !maps.Equal(values, want) {
		t.Errorf("attributes = %v, want %v", values, want)
	}
}

func TestURL(t *testing.T) {
	for in, want := range map[string]string{
		"": "",
		"https://user:pass@api.example.com/v1/items?api_key=SECRET#frag": "https://api.example.com/v1/items",
		"http://127.0.0.1:8787/v1/scrape?token=abc#sec":                  "http://127.0.0.1:8787/v1/scrape",
		"/v1/scrape?secret=xyz#top":                                      "/v1/scrape",
		"https://u:p@[bad/p?tok=1#f":                                     "https://[bad/p",
		"https://user:pass@bad host/path?token=1#frag":                   "https://bad host/path",
		"blob:https://h.example/uuid?token=SECRET":                       "blob:https://h.example/uuid",
		"ht!tp://user:p@ss@evil.com/path?token=SECRET#frag":              "ht!tp://evil.com/path",
		"api_key=CANARY_SCHEMELESS":                                      "api_key=[REDACTED]",
		"/v1/scrape/token=CANARY_PATH_TOK":                               "/v1/scrape/token=[REDACTED]",
		"https://bad host/path/api_key=CANARY_BADHOST":                   "https://bad host/path/api_key=[REDACTED]",
	} {
		if got := URL(in); got != want {
			t.Errorf("URL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := URL(strings.Repeat("blob:", 2000) + "https://h.example/uuid?token=SECRET"); got != "blob:https://h.example/uuid" {
		t.Errorf("repeated blob: URL = %q, want %q", got, "blob:https://h.example/uuid")
	}
	if got := URL("https://user:" + strings.Repeat("S", 5000) + "@api.example.com/v1/items?token=SECRET"); got != "https://api.example.com/v1/items" {
		t.Errorf(">4KiB userinfo URL = %q, want %q", got, "https://api.example.com/v1/items")
	}
	if got := URL("https://h.example/reset/CANARY_0123456789abcdef"); strings.Contains(got, "CANARY") {
		t.Errorf("a one-time token in the path stayed: %q", got)
	}
	if got := URL("https://h.example/" + strings.Repeat("a", 5000)); len(got) != maxAttributeBytes {
		t.Errorf("length = %d", len(got))
	}
}

func TestTextHidesSecrets(t *testing.T) {
	for _, text := range []string{
		`Get "https://user:CANARY@api.example.com/p?api_key=CANARY#CANARY": dial tcp timeout https://other.example/x?tok=CANARY`,
		`HTTP 429 at https://user:CANARY@h.example/res?q=CANARY&api_key=CANARY with Bearer CANARY_BEARER_TOK`,
		`HTTP 401 apiKey=CANARY_1 api_key=CANARY_2 token=CANARY_3 secret=CANARY_4 access_token="CANARY_5"`,
		`payload={"apikey": "CANARY_1", "x-api-key": "CANARY_2"} url=https://ex.example/?apikey%3DCANARY_3`,
		`"token":"CANARY_4" & access_token%3DCANARY_5`,
		`Failed with api_key=CANARY999 and webKey=CANARY123`,
		`upstream failed with UserID=CANARY_BEA for admin.user_id=bob_456`,
		`header subscription-key: CANARY_sub_9999`,
		`client_secret=CANARY refresh_token=CANARY signature=CANARY`,
		`WebSocket dial failed wss://agent:CANARY_123@hub.example.com/agent/ws?token=CANARY_456`,
		`connect ws://user:CANARY_123@198.51.100.10:8080/ws?sig=CANARY_456 refused`,
		`proxy connect user:CANARY_123@proxy.example.com:8080 failed`,
		`upstream body: {"url":"https:\/\/user:CANARY_123@example.com\/cb?code=CANARY_456"}`,
		`auth header rejected: api_key: CANARY_123, access_token: "CANARY_456"`,
		`login error password=CANARY_123`,
		`exchange failed for code=CANARY_0123456789`,
		`using Bearer CANARYabcdefghij and efc_CANARY1234567890`,
		`Bearer:CANARY123`,
		`Bearer : CANARY123`,
		`Authorization: Basic dXNlcjpwYXNz`,
		`Authorization: Basic YWRtaW46cGFzcw`,
		`Basic : CANARY123`,
		`auth_code=CANARY_1 oauth_code=123456 device_code=CANARY_2 verification_code=654321`,
		`Bearer [REDACTED]CANARY_BYPASS token=[REDACTED_CANARY_BYPASS token=[REDACTED]CANARY_BYPASS2 token=[REDACTED]]CANARY_DBL`,
		`Get "https://user:` + strings.Repeat("S", 5000) + `@api.example.com/v1": EOF`,
	} {
		got := Text(text)
		if strings.Contains(got, "CANARY") || strings.Contains(got, "SSSS") || strings.Contains(got, "dXNlcjpwYXNz") || strings.Contains(got, "YWRtaW46cGFzcw") || strings.Contains(got, "123456") || strings.Contains(got, "654321") {
			t.Errorf("Text(%q) = %q", text, got)
		}
	}
}

func TestTextKeepsDiagnostics(t *testing.T) {
	for in, want := range map[string]string{
		"HTTP 403": "HTTP 403",
		"process exited with code: 1, status code: 403":      "process exited with code: 1, status code: 403",
		"upstream failed for userId=alice_123":               "upstream failed for userId=alice_123",
		"apiKey=CANARY_1 next":                               "apiKey=[REDACTED] next",
		`access_token="CANARY_5"`:                            `access_token="[REDACTED]"`,
		"Bearer mysecret123":                                 "Bearer [REDACTED]",
		"[token=[REDACTED]] next":                            "[token=[REDACTED]] next",
		`{"token":"[REDACTED]"}`:                             `{"token":"[REDACTED]"}`,
		"token=abcdef0123456789 then token=abcdef0123456789": "token=[REDACTED] then token=[REDACTED]", // gitleaks:allow
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorText(t *testing.T) {
	got := ErrorText("  api_key=CANARY " + strings.Repeat("x", 400) + "  ")
	if !strings.HasPrefix(got, "api_key=[REDACTED] ") || strings.Contains(got, "CANARY") || len(got) != maxErrorBytes {
		t.Errorf("ErrorText = %q (len=%d)", got, len(got))
	}
}

func TestRedactSpan(t *testing.T) {
	attributes := map[string]any{
		"url.full": "https://a:b@docs.example.com/api?code=123", "authorization": "Bearer top", "x-api-key": "k", "apikey": "k", "private-key": "k",
		"api.key": "k", "webKey": "k", "Authorization-Key": "k", "subscription-key": "k", "session_id": "k", "sessionId": "k", "x-session-id": "k",
		"UserID": "k", "bea.UserID": "k",
		"userId": "alice", "admin.user_id": "bob", "edgefetch.user_id": "u_1", "edgefetch.interact.session_hash": "abc", "oauth.token_present": true, "tokens": 12, "llm.input_tokens": 50,
		"note": "api_key=CANARY", "long": strings.Repeat("é", 400),
		"arr": []any{1, 2}, "obj": map[string]any{"k": "v"}, "nan": math.NaN(), "inf": math.Inf(1),
		"token": []any{"CANARY_SLICE"}, "secret": map[string]any{"k": "CANARY"}, "password": 123456, "api_key": 987654,
	}
	in := Span{ErrorMessage: strings.Repeat("x", 5000), Attributes: attributes}
	out := Redact(in)
	for _, dropped := range []string{"arr", "obj", "nan", "inf"} {
		if _, exists := out.Attributes[dropped]; exists {
			t.Errorf("non-primitive attribute %q survived Redact: %v", dropped, out.Attributes[dropped])
		}
	}
	if len(out.ErrorMessage) != maxErrorBytes {
		t.Errorf("error length = %d", len(out.ErrorMessage))
	}
	for _, key := range []string{"authorization", "x-api-key", "apikey", "private-key", "api.key", "webKey", "Authorization-Key", "subscription-key", "session_id", "sessionId", "x-session-id", "UserID", "bea.UserID", "token", "secret", "password", "api_key"} {
		if out.Attributes[key] != redacted {
			t.Errorf("%s = %v, want %q", key, out.Attributes[key], redacted)
		}
	}
	nonStringSecrets := Redact(Span{Attributes: map[string]any{"UserID": 55555, "tokens": []any{"CANARY_TOKENS_SLICE"}}})
	for _, key := range []string{"UserID", "tokens"} {
		if nonStringSecrets.Attributes[key] != redacted {
			t.Errorf("non-string %s = %v, want %q", key, nonStringSecrets.Attributes[key], redacted)
		}
	}
	for key, want := range map[string]any{
		"url.full": "https://docs.example.com/api", "userId": "alice", "admin.user_id": "bob", "edgefetch.user_id": "u_1", "edgefetch.interact.session_hash": "abc",
		"oauth.token_present": true, "tokens": 12, "llm.input_tokens": 50, "note": "api_key=[REDACTED]", "long": strings.Repeat("é", 256),
	} {
		if out.Attributes[key] != want {
			t.Errorf("%s = %v, want %v", key, out.Attributes[key], want)
		}
	}
	if attributes["note"] != "api_key=CANARY" {
		t.Error("Redact changed its input")
	}
}

func TestRedactionOfUnusualAddresses(t *testing.T) {
	for _, raw := range []string{
		"",
		"   ",
		"https://user:SECRET_PASS@api.example.com/v1/items?api_key=SECRET_Q#SECRET_FRAG",
		"ws://user:SECRET_WS@hub.example.com:8443/agent/ws?token=SECRET_TOK#SECRET_F",
		"wss://admin:SECRET_WSS@hub.example.com/ws;jsessionid=SECRET_MAT/sub",
		"https://user:p/a/s/s@api.example.com/v1/data?sig=SECRET_SIG",
		"user:SECRET_SCHEMELESS@api.example.com/path?tok=SECRET_Q",
		"https://auth.example.com/reset/SECRET_RESET_TOKEN_999",
	} {
		if got := URL(raw); strings.Contains(got, "SECRET_") {
			t.Errorf("URL(%q) = %q", raw, got)
		}
	}
	for _, raw := range []string{
		`dial wss://agent:SECRET-1@hub.example.com/ws?token=SECRET-2#SECRET-3 failed`,
		`ws://u:SECRET-4@127.0.0.1:9000/cdp?key=SECRET-5`,
		`json error {"url":"https:\/\/u:SECRET-6@api.example.com\/v1?api_key=SECRET-7#SECRET-8"}`,
		`encoded https%3A%2F%2Fu%3ASECRET-9%40api.example.com%2Fp%3Ftoken%3DSECRET-10`,
		`schemeless dial user:SECRET-11@internal.example.com:5432/db?password=SECRET-12`,
		`slash-in-pass https://admin:SEC/RET-13@api.example.com/v1/ok`,
		`matrix https://api.example.com/items;sid=SECRET-14/list and Authorization: Bearer SECRET-15 and Basic SECRET-16`,
		`ftp://u:SECRET-17@files.example.com/pub?k=SECRET-18 mailto:ops@example.com?token=SECRET-19#SECRET-22 //u:SECRET-20@cdn.example.com/x?q=SECRET-21`,
	} {
		if got := Text(raw); strings.Contains(got, "SECRET-") {
			t.Errorf("Text(%q) = %q", raw, got)
		}
	}
}

func TestBodyClampsNegativeAndOverflowTimestamps(t *testing.T) {
	raw, err := Body("svc", "1.0", []Span{{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "1122334455667788", Name: "neg",
		Start: time.UnixMilli(-5000), End: time.UnixMilli(-1000), StatusOK: true,
	}, {
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "2233445566778899", Name: "huge",
		Start: time.Unix(20_000_000_000, 0), End: time.Unix(20_000_000_001, 0), StatusOK: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"-`) {
		t.Fatalf("Body emitted negative UnixNano timestamp: %s", string(raw))
	}
	var got struct {
		ResourceSpans []struct {
			ScopeSpans []struct {
				Spans []struct {
					Name, StartTimeUnixNano, EndTimeUnixNano string
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	spans := got.ResourceSpans[0].ScopeSpans[0].Spans
	if spans[0].StartTimeUnixNano != "0" || spans[0].EndTimeUnixNano != "0" {
		t.Errorf("negative span timestamps = (%s, %s), want (0, 0)", spans[0].StartTimeUnixNano, spans[0].EndTimeUnixNano)
	}
	if spans[1].StartTimeUnixNano != "9000000000000000000" || spans[1].EndTimeUnixNano != "9000000000000000000" {
		t.Errorf("overflow span timestamps = (%s, %s), want (9000000000000000000, 9000000000000000000)", spans[1].StartTimeUnixNano, spans[1].EndTimeUnixNano)
	}
}

func TestNativeSpansAndAttributes(t *testing.T) {
	attrs := map[string]any{
		"edgefetch.trace_id": "hijacked",
		"search.provider":    "serper",
		"nil.attr":           nil,
	}
	for i := range MaxNativeAttributes + 10 {
		attrs[strings.Repeat("k", 2)+string(rune('a'+(i/26)))+string(rune('a'+(i%26)))] = i
	}
	s := Span{
		TraceID:      strings.Repeat("a", 32),
		SpanID:       strings.Repeat("b", 16),
		ParentSpanID: strings.Repeat("c", 16),
		Name:         "edgefetch.search.provider",
		Start:        time.UnixMilli(1_000),
		End:          time.UnixMilli(1_250),
		StatusOK:     false,
		ErrorMessage: "upstream 503",
		Attributes:   attrs,
	}
	gotAttrs := NativeSpanAttributes(s)
	if gotAttrs["edgefetch.span.start_ms"] != int64(1_000) || gotAttrs["edgefetch.span.duration_ms"] != int64(250) ||
		gotAttrs["edgefetch.span.status"] != "error" || gotAttrs["edgefetch.trace_id"] != strings.Repeat("a", 32) ||
		gotAttrs["edgefetch.parent_span_id"] != strings.Repeat("c", 16) || gotAttrs["edgefetch.span.error"] != "upstream 503" {
		t.Fatalf("unexpected reserved native attributes: %+v", gotAttrs)
	}
	// 7 reserved keys + at most MaxNativeAttributes custom keys
	if len(gotAttrs) != 7+MaxNativeAttributes {
		t.Fatalf("len(gotAttrs) = %d, want %d", len(gotAttrs), 7+MaxNativeAttributes)
	}

	batch := make([]Span, 0, MaxNativeSpansPerFlush+25)
	batch = append(batch, Span{Name: "edgefetch.dispatch", StatusOK: true})
	batch = append(batch, Span{Name: "", StatusOK: true})
	for range MaxNativeSpansPerFlush + 20 {
		batch = append(batch, Span{Name: "edgefetch.fetch.page", StatusOK: true})
	}
	native := NativeSpans(batch)
	if len(native) != MaxNativeSpansPerFlush {
		t.Fatalf("len(NativeSpans) = %d, want %d", len(native), MaxNativeSpansPerFlush)
	}
	if native[0].Name != "edgefetch.span" {
		t.Fatalf("empty span name fallback = %q, want edgefetch.span", native[0].Name)
	}
	for _, ns := range native {
		if ns.Name == "edgefetch.dispatch" {
			t.Fatal("edgefetch.dispatch must be skipped from NativeSpans")
		}
	}
	// Zero/negative timestamps in NativeSpanAttributes must clamp cleanly to >= 0.
	zeroAttrs := NativeSpanAttributes(Span{Name: "zero", StatusOK: true})
	if zeroAttrs["edgefetch.span.start_ms"] != int64(0) || zeroAttrs["edgefetch.span.duration_ms"] != int64(0) {
		t.Fatalf("zero timestamps must clamp to 0, got %+v", zeroAttrs)
	}
}
