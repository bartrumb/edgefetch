package main

import (
	"encoding/json"
	"math"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otlp"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const maxTraceTimeMs = 9_000_000_000_000

func msToTime(ms float64) time.Time {
	if math.IsNaN(ms) || ms <= 0 {
		return time.Unix(0, 0).UTC()
	}
	if ms >= maxTraceTimeMs {
		return time.UnixMilli(maxTraceTimeMs).UTC()
	}
	return time.UnixMilli(int64(ms)).UTC()
}

// traceSpan is a span as the Worker holds it.
type traceSpan struct {
	TraceID      string         `json:"traceId"`
	SpanID       string         `json:"spanId"`
	ParentSpanID string         `json:"parentSpanId,omitempty"`
	Name         string         `json:"name"`
	Kind         int            `json:"kind,omitempty"`
	StartTimeMs  float64        `json:"startTimeMs"`
	EndTimeMs    float64        `json:"endTimeMs"`
	StatusOK     *bool          `json:"statusOk,omitempty"`
	ErrorMessage string         `json:"errorMessage,omitempty"`
	Attributes   map[string]any `json:"attributes"`
}

func (s traceSpan) toSpan() otlp.Span {
	attributes := make(map[string]any, len(s.Attributes))
	for key, value := range s.Attributes {
		if number, ok := value.(float64); ok && number == math.Trunc(number) && math.Abs(number) < 1<<53 {
			value = int64(number)
		}
		if value != nil {
			attributes[key] = value
		}
	}
	return otlp.Span{
		TraceID: s.TraceID, SpanID: s.SpanID, ParentSpanID: s.ParentSpanID, Name: s.Name, Kind: s.Kind,
		Start: msToTime(s.StartTimeMs), End: msToTime(s.EndTimeMs),
		StatusOK: s.StatusOK == nil || *s.StatusOK, ErrorMessage: s.ErrorMessage, Attributes: attributes,
	}
}

// handleTraceRPC serves the operations on traces, and the one that tells callers apart by address.
func handleTraceRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "otlp_prepare": // the spans without secrets, whose they are, and the request that exports them (url "" when none is set up)
		var in struct {
			Endpoint      string      `json:"endpoint"`
			Headers       string      `json:"headers"`
			Service       string      `json:"service"`
			Version       string      `json:"version"`
			Authenticated bool        `json:"authenticated"`
			Spans         []traceSpan `json:"spans"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		spans := make([]otlp.Span, len(in.Spans))
		errSpans := make([]errorreport.Span, len(in.Spans))
		for i, s := range in.Spans {
			spans[i] = otlp.Redact(s.toSpan())
			in.Spans[i].Attributes, in.Spans[i].ErrorMessage = spans[i].Attributes, spans[i].ErrorMessage
			errSpans[i] = errorreport.Span{
				Name: spans[i].Name, StatusOK: spans[i].StatusOK, ErrorMessage: spans[i].ErrorMessage, Attributes: spans[i].Attributes,
			}
		}
		audience := otlp.AudienceOf(spans)
		if in.Authenticated {
			audience = otlp.Authenticated
		}
		url := otlp.TracesURL(in.Endpoint)
		out := map[string]any{
			"spans":     in.Spans,
			"audience":  audience,
			"mayReport": errorreport.MayReport(errSpans),
			"url":       url,
		}
		if audience != otlp.UnauthRejected {
			out["nativeSpans"] = otlp.NativeSpans(spans)
		}
		if url == "" || audience == otlp.UnauthRejected {
			return out, true, nil
		}
		body, err := otlp.Body(in.Service, in.Version, spans)
		out["headers"], out["body"] = otlp.Headers(in.Headers), string(body)
		return out, true, err

	case "fetch_spans": // the requests in a node's reply, as spans without IDs
		var in struct {
			Results   []json.RawMessage `json:"results"`
			Via       string            `json:"via"`
			EndTimeMs float64           `json:"endTimeMs"`
			Source    string            `json:"source"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		var missFn func(status int, contentType, body string) bool
		if specID := otlp.WorkdaySpecFromSource(in.Source); specID != "" {
			missFn = func(status int, contentType, body string) bool {
				return jobs.IsWorkdayDefinitiveMiss(specID, status, contentType, body)
			}
		}
		spans := []traceSpan{}
		for _, s := range otlp.FetchSpans(in.Results, in.Via, msToTime(in.EndTimeMs), missFn) {
			spans = append(spans, traceSpan{
				Name: s.Name, Kind: s.Kind, StatusOK: &s.StatusOK, Attributes: s.Attributes,
				StartTimeMs: float64(s.Start.UnixMilli()), EndTimeMs: float64(s.End.UnixMilli()),
			})
		}
		return map[string]any{"spans": spans}, true, nil

	case "redact_url":
		return changeText(payload, otlp.URL)
	case "redact_text":
		return changeText(payload, otlp.ErrorText)

	case "rate_limit_key": // what the attempts of this caller are counted under
		return changeText(payload, publichost.ClientRateLimitKey)
	}
	return nil, false, nil
}

func changeText(payload json.RawMessage, f func(string) string) (any, bool, error) {
	var in struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, true, err
	}
	return map[string]any{"text": f(in.Text)}, true, nil
}
