package fetchtool

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
)

// RawAsk is a request to POST /fetch or /fetch/batch, which take a fetch call as a node gets it. Its parameters are the
// ones of the address.
type RawAsk struct {
	Batch     bool   `json:"batch"`
	Target    string `json:"target"`
	Site      string `json:"site"`
	Artifacts string `json:"artifacts"`
	Hydrate   string `json:"hydrate"`
	// HasCookie is set when the request itself has a Cookie header.
	HasCookie bool `json:"hasCookie"`
	// OwnCrawler is set for a hub that can fetch pages itself, when the target "container" asks it to.
	OwnCrawler bool `json:"ownCrawler"`
}

// RawCall is the call to send.
type RawCall struct {
	Target string `json:"target"`
	Site   string `json:"site,omitempty"`
	// Body replaces the body of the request, or is "" when that is a call already.
	Body string `json:"body,omitempty"`
	// Retention is "stored", "transient", "off" or "" when the caller does not say.
	Retention string `json:"retention,omitempty"`
	Hydrate   bool   `json:"hydrate"`
}

// RawRefusal is the answer to a request that asks for nothing that can be sent.
type RawRefusal struct {
	Status        int            `json:"status"`
	Body          map[string]any `json:"body"`
	RetryAfterSec int            `json:"retryAfterSec,omitempty"`
}

// ReadRaw reads such a request.
func ReadRaw(ask RawAsk, body string, now time.Time) (RawCall, *RawRefusal) {
	refuse := func(body map[string]any) (RawCall, *RawRefusal) {
		return RawCall{}, &RawRefusal{Status: 400, Body: body}
	}

	call := RawCall{Target: strings.ToLower(strings.TrimSpace(ask.Target)), Site: strings.ToLower(strings.TrimSpace(ask.Site))}
	switch call.Target {
	case "auto", "agent":
	case "", "container":
		if !ask.OwnCrawler || call.Target == "" {
			call.Target = "auto"
		}
	default:
		return refuse(map[string]any{"error": "bad_target", "message": fmt.Sprintf("unsupported target '%s' (expected auto or agent)", call.Target)})
	}
	if call.Site != "" && !hubrules.ValidSiteID(call.Site) {
		return refuse(map[string]any{"error": "bad_target", "message": fmt.Sprintf("invalid site '%s'", call.Site)})
	}

	var payload map[string]any
	if json.Unmarshal([]byte(body), &payload) != nil || payload == nil {
		return refuse(map[string]any{"error": "bad_json"})
	}
	sendsCookies := func(item map[string]any) bool {
		options, _ := item["options"].(map[string]any)
		return callerinput.HasCookies(item) || callerinput.HasCookies(options)
	}
	if ask.HasCookie || sendsCookies(payload) {
		return refuse(callerinput.CookiesRefused(false))
	}
	var addresses []any
	urls, hasURLs := payload["urls"].([]any)
	if requests, ok := payload["requests"].([]any); ok {
		addresses, hasURLs = requests, false
		if !ask.Batch && payload["url"] != nil {
			addresses = append([]any{payload["url"]}, addresses...)
		}
	} else if ask.Batch {
		addresses = urls
	} else {
		addresses = []any{payload["url"]}
	}
	for _, address := range addresses {
		if item, ok := address.(map[string]any); ok {
			if sendsCookies(item) {
				return refuse(callerinput.CookiesRefused(false))
			}
			address = item["url"]
		}
		raw, _ := address.(string)
		if refusal := TakeArticle(raw, "owner", now); refusal != nil {
			return RawCall{}, &RawRefusal{Status: 429, Body: refusal, RetryAfterSec: 60}
		}
	}
	if ask.Batch && hasURLs {
		call.Body = callForURLs(payload, urls)
	}
	if slices.Contains([]string{"stored", "transient", "off"}, ask.Artifacts) {
		call.Retention = ask.Artifacts
	}
	call.Hydrate = ask.Hydrate != "false" && ask.Hydrate != "0"
	return call, nil
}

// callForURLs is the call for a batch that only lists addresses.
func callForURLs(payload map[string]any, urls []any) string {
	seconds, ok := payload["maxSeconds"].(float64)
	if !ok {
		seconds = 60
	}
	options := map[string]any{"includeBody": true, "respectRobots": true, "concurrency": 4}
	if given, ok := payload["options"].(map[string]any); ok {
		maps.Copy(options, given)
	}
	if pause, ok := options["pauseMs"].(float64); ok && !math.IsNaN(pause) && !math.IsInf(pause, 0) {
		options["pauseMs"] = nodecall.EffectivePauseMs(int(min(max(pause, 0), nodecall.MaxPauseMs)))
	}
	requests := make([]map[string]any, len(urls))
	for i, address := range urls {
		requests[i] = map[string]any{"id": fmt.Sprintf("b-%d", i+1), "url": fmt.Sprint(address), "kind": "page"}
	}
	body, _ := json.Marshal(map[string]any{"maxSeconds": seconds, "options": options, "requests": requests}) // it came from JSON
	return string(body)
}
