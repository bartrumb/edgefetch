package crawljob

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

// The events of a crawl.
const (
	Started   = "crawl.started"
	Page      = "crawl.page"
	Completed = "crawl.completed"
	Failed    = "crawl.failed"
)

var crawlEvents = []string{Started, Page, Completed, Failed}

func readWebhook(raw any, address Address) (*Webhook, *callerinput.Refusal) {
	given, ok := raw.(map[string]any)
	if !ok {
		return nil, nil
	}
	target, problem := address(given["url"])
	if target == nil {
		return nil, callerinput.Refuse("invalid_webhook_url", problem)
	}
	hook := &Webhook{URL: target.String(), Secret: callerinput.Text(given["secret"])}
	events, isList := given["events"].([]any)
	if given["events"] != nil && !isList {
		return nil, unknownEvent(given["events"])
	}
	for _, raw := range events {
		event := "crawl." + strings.TrimPrefix(callerinput.Text(raw), "crawl.")
		if !slices.Contains(crawlEvents, event) {
			return nil, unknownEvent(raw)
		}
		hook.Events = append(hook.Events, event)
	}
	if metadata, isObject := given["metadata"].(map[string]any); isObject {
		hook.Metadata, _ = json.Marshal(metadata)
	}
	return hook, nil
}

func truncateUTF8Bytes(b []byte, maxBytes int) string {
	if len(b) <= maxBytes {
		return string(b)
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return string(b[:cut])
}

func unknownEvent(raw any) *callerinput.Refusal {
	given, _ := json.Marshal(raw)
	return callerinput.Refuse("invalid_webhook_events",
		fmt.Sprintf("webhook.events must be a list of %s; got %s", strings.Join(crawlEvents, ", "), truncateUTF8Bytes(given, 80)))
}

// Delivery is one webhook request. Signed is the text to sign with HMAC-SHA256 under the webhook's secret; the header
// SignatureHeader then carries "sha256=" and the signature in hex.
type Delivery struct {
	Body    string            `json:"body"`
	Headers map[string]string `json:"headers"`
	Signed  string            `json:"signed"`
}

// SignatureHeader is the header with the signature of a delivery.
const SignatureHeader = "X-EdgeFetch-Signature"

// Deliver builds the request that reports an event of a job, or returns nil if the caller did not ask for the event.
func Deliver(hook Webhook, event, jobID string, data json.RawMessage, unixSeconds int64) *Delivery {
	if len(hook.Events) > 0 && !slices.Contains(hook.Events, event) {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Event     string          `json:"event"`
		JobID     string          `json:"crawlId"`
		Timestamp int64           `json:"timestamp"`
		Metadata  json.RawMessage `json:"metadata,omitempty"`
		Data      json.RawMessage `json:"data"`
	}{event, jobID, unixSeconds, hook.Metadata, data}); err != nil {
		return nil
	}
	stamp, text := strconv.FormatInt(unixSeconds, 10), strings.TrimSuffix(body.String(), "\n")
	return &Delivery{
		Body: text,
		Headers: map[string]string{
			"Content-Type": "application/json", "User-Agent": "EdgeFetch-Webhook/2.0",
			"X-EdgeFetch-Event": event, "X-EdgeFetch-Timestamp": stamp,
		},
		Signed: stamp + "." + text,
	}
}
