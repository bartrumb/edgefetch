// Package otlp builds the request that sends trace spans to an OpenTelemetry collector (OTLP over HTTP with JSON), and
// keeps secrets out of it. It sends nothing itself: internal/otel does for the Go programs, and the Worker for its own.
package otlp

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Span is one finished piece of work.
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Name         string
	Kind         int // 1=INTERNAL, 2=SERVER, 3=CLIENT
	Start        time.Time
	End          time.Time
	StatusOK     bool
	ErrorMessage string
	Attributes   map[string]any
}

const (
	maxNameBytes = 128
	tracesPath   = "/v1/traces"
	// maxTimeMs (~year 2255) stays below int64 UnixNano overflow (~year 2262).
	maxTimeMs = 9_000_000_000_000
)

// TracesURL returns the address that OTEL_EXPORTER_OTLP_ENDPOINT stands for, or "" if it is not an HTTP address.
func TracesURL(endpoint string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	if !strings.HasSuffix(u.Path, tracesPath) {
		u.Path = strings.TrimRight(u.Path, "/") + tracesPath
	}
	return u.String()
}

var reHeaderName = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")
})

// forbiddenHeaders belong to the connection, or would send the request somewhere else.
var forbiddenHeaders = map[string]bool{
	"__proto__": true, "constructor": true, "prototype": true,
	"host": true, "content-length": true, "transfer-encoding": true, "connection": true, "keep-alive": true,
	"upgrade": true, "te": true, "trailer": true, "proxy-connection": true,
}

// Headers reads OTEL_EXPORTER_OTLP_HEADERS: `name=value,name=value`, with values that may be URL-encoded.
func Headers(raw string) map[string]string {
	out := make(map[string]string)
	for _, item := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(item, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !reHeaderName().MatchString(name) || forbiddenHeaders[strings.ToLower(name)] {
			continue
		}
		if decoded, err := url.PathUnescape(value); err == nil {
			value = decoded
		}
		if !strings.ContainsAny(value, "\r\n\x00") {
			out[name] = value
		}
	}
	return out
}

// Body writes spans as an ExportTraceServiceRequest. It does not redact them: see [Redact].
func Body(serviceName, version string, spans []Span) ([]byte, error) {
	items := make([]map[string]any, 0, len(spans))
	for _, s := range spans {
		items = append(items, spanJSON(s))
	}
	return json.Marshal(map[string]any{
		"resourceSpans": []any{map[string]any{
			"resource": map[string]any{"attributes": []any{
				stringAttribute("service.name", serviceName),
				stringAttribute("service.version", version),
				stringAttribute("telemetry.sdk.name", "edgefetch-otlp"),
			}},
			"scopeSpans": []any{map[string]any{
				"scope": map[string]any{"name": "edgefetch.tracer", "version": version},
				"spans": items,
			}},
		}},
	})
}

func spanJSON(s Span) map[string]any {
	attributes := make([]any, 0, len(s.Attributes))
	for key, value := range s.Attributes {
		if v := attributeValue(value); v != nil {
			attributes = append(attributes, map[string]any{"key": key, "value": v})
		}
	}
	start := clampTime(s.Start)
	end := clampTime(s.End)
	if end.Before(start) {
		end = start
	}
	status := map[string]any{"code": 1}
	if !s.StatusOK {
		status["code"] = 2
		if s.ErrorMessage != "" {
			status["message"] = truncate(s.ErrorMessage, maxErrorBytes)
		}
	}
	out := map[string]any{
		"traceId":           s.TraceID,
		"spanId":            s.SpanID,
		"name":              truncate(s.Name, maxNameBytes),
		"kind":              max(1, s.Kind),
		"startTimeUnixNano": strconv.FormatInt(start.UnixNano(), 10),
		"endTimeUnixNano":   strconv.FormatInt(end.UnixNano(), 10),
		"attributes":        attributes,
		"status":            status,
	}
	if s.ParentSpanID != "" {
		out["parentSpanId"] = s.ParentSpanID
	}
	return out
}

func clampTime(t time.Time) time.Time {
	minT := time.Unix(0, 0).UTC()
	if t.Before(minT) {
		return minT
	}
	maxT := time.UnixMilli(maxTimeMs).UTC()
	if t.After(maxT) {
		return maxT
	}
	return t
}

func stringAttribute(key, value string) map[string]any {
	return map[string]any{"key": key, "value": map[string]any{"stringValue": value}}
}

// attributeValue returns nil for a value that OTLP JSON cannot hold.
func attributeValue(value any) map[string]any {
	switch v := value.(type) {
	case string:
		return map[string]any{"stringValue": v}
	case bool:
		return map[string]any{"boolValue": v}
	case int:
		return map[string]any{"intValue": strconv.Itoa(v)}
	case int64:
		return map[string]any{"intValue": strconv.FormatInt(v, 10)}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		return map[string]any{"doubleValue": v}
	}
	return nil
}
