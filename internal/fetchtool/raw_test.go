package fetchtool

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestReadRaw(t *testing.T) {
	for name, tc := range map[string]struct {
		ask  RawAsk
		body string
		want RawCall
		code string
	}{
		"nothing said":               {RawAsk{}, `{}`, RawCall{Target: "auto", Hydrate: true}, ""},
		"a node":                     {RawAsk{Target: " Agent ", Site: "HOME", Hydrate: "0", Artifacts: "stored"}, `{}`, RawCall{Target: "agent", Site: "home", Retention: "stored"}, ""},
		"another retention":          {RawAsk{Artifacts: "forever", Hydrate: "false"}, `{}`, RawCall{Target: "auto"}, ""},
		"no crawler":                 {RawAsk{Target: "container"}, `{}`, RawCall{Target: "auto", Hydrate: true}, ""},
		"its own crawler":            {RawAsk{Target: "container", OwnCrawler: true}, `{}`, RawCall{Target: "container", Hydrate: true}, ""},
		"another target":             {RawAsk{Target: "bogus"}, `{}`, RawCall{}, "bad_target"},
		"a bad site":                 {RawAsk{Site: "BAD!"}, `{}`, RawCall{}, "bad_target"},
		"not JSON":                   {RawAsk{}, `{bad`, RawCall{}, "bad_json"},
		"a list":                     {RawAsk{}, `[]`, RawCall{}, "bad_json"},
		"null":                       {RawAsk{}, `null`, RawCall{}, "bad_json"},
		"a Cookie header":            {RawAsk{HasCookie: true}, `{}`, RawCall{}, "session_cookies_not_supported"},
		"cookies":                    {RawAsk{}, `{"cookies":"a=b"}`, RawCall{}, "session_cookies_not_supported"},
		"cookies as an option":       {RawAsk{}, `{"options":{"headers":{"Cookie":"a=b"}}}`, RawCall{}, "session_cookies_not_supported"},
		"cookies of one page":        {RawAsk{Batch: true}, `{"requests":[{"url":"https://a.example/"},{"options":{"cookies":"a=b"}}]}`, RawCall{}, "session_cookies_not_supported"},
		"non-batch requests cookies": {RawAsk{}, `{"requests":[{"id":"1","url":"https://a.example/","headers":{"Cookie":"sid=1"}}]}`, RawCall{}, "session_cookies_not_supported"},
		"a list of requests":         {RawAsk{Batch: true}, `{"urls":["https://b.example/"],"requests":[{"url":"https://a.example/"}]}`, RawCall{Target: "auto", Hydrate: true}, ""},
	} {
		got, refusal := ReadRaw(tc.ask, tc.body, time.Unix(1_700_000_000, 0))
		code := ""
		if refusal != nil {
			code, _ = refusal.Body["error"].(string)
		}
		if got != tc.want || code != tc.code {
			t.Errorf("%s: %+v %q, want %+v %q", name, got, code, tc.want, tc.code)
		}
	}
}

func TestReadRawListOfAddresses(t *testing.T) {
	body := `{"maxSeconds":9,"options":{"concurrency":2,"pauseMs":5},"urls":["https://a.example/","https://b.example/"]}`
	call, refusal := ReadRaw(RawAsk{Batch: true}, body, time.Unix(1_700_000_000, 0))
	if refusal != nil {
		t.Fatal(refusal)
	}
	var got, want map[string]any
	_ = json.Unmarshal([]byte(call.Body), &got)
	_ = json.Unmarshal([]byte(`{"maxSeconds":9,"options":{"includeBody":true,"respectRobots":true,"concurrency":2,"pauseMs":1000},
		"requests":[{"id":"b-1","url":"https://a.example/","kind":"page"},{"id":"b-2","url":"https://b.example/","kind":"page"}]}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s", call.Body)
	}
	if call, _ := ReadRaw(RawAsk{}, body, time.Unix(1_700_000_000, 0)); call.Body != "" {
		t.Errorf("/fetch takes calls only: %s", call.Body)
	}
}

func TestReadRawCountsArticles(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for range 1_000 {
		if _, refusal := ReadRaw(RawAsk{Batch: true}, `{"urls":["https://en.wikipedia.org/wiki/Bicycle"]}`, now); refusal != nil {
			if refusal.Status != 429 || refusal.RetryAfterSec != 60 {
				t.Errorf("%+v", refusal)
			}
			return
		}
	}
	t.Error("no limit")
}

func TestReadRawNonBatchCountsArticlesInRequests(t *testing.T) {
	now := time.Unix(1_900_000_000, 0)
	for range 1_000 {
		if _, refusal := ReadRaw(RawAsk{}, `{"requests":[{"id":"1","url":"https://zu.wikipedia.org/wiki/Bicycle"}]}`, now); refusal != nil {
			if refusal.Status != 429 || refusal.RetryAfterSec != 60 {
				t.Errorf("%+v", refusal)
			}
			return
		}
	}
	t.Error("no limit on non-batch requests[]")
}
