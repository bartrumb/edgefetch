package otlp

import (
	"maps"
	"slices"
)

// MaxNativeSpansPerFlush bounds how many spans are re-emitted into a host's native tracer per flush.
const MaxNativeSpansPerFlush = 128

// MaxNativeAttributes bounds how many custom attributes are copied onto each native span.
const MaxNativeAttributes = 64

var nativelyEmittedSpanNames = map[string]bool{
	"edgefetch.dispatch": true,
}

// NativeSpan is a redacted span projected for re-emission into a host's native tracing sink.
type NativeSpan struct {
	Name       string         `json:"name"`
	Attributes map[string]any `json:"attributes"`
}

// NativeSpanAttributes builds the attribute map for re-emitting s into a host's native tracer.
func NativeSpanAttributes(s Span) map[string]any {
	status := "ok"
	if !s.StatusOK {
		status = "error"
	}
	start := clampTime(s.Start)
	end := clampTime(s.End)
	if end.Before(start) {
		end = start
	}
	startMs := start.UnixMilli()
	durationMs := max(int64(0), end.UnixMilli()-startMs)
	out := map[string]any{
		"edgefetch.span.start_ms":    startMs,
		"edgefetch.span.duration_ms": durationMs,
		"edgefetch.span.status":      status,
		"edgefetch.trace_id":         s.TraceID,
		"edgefetch.span_id":          s.SpanID,
	}
	if s.ParentSpanID != "" {
		out["edgefetch.parent_span_id"] = s.ParentSpanID
	}
	if s.ErrorMessage != "" {
		out["edgefetch.span.error"] = s.ErrorMessage
	}
	added := 0
	for _, key := range slices.Sorted(maps.Keys(s.Attributes)) {
		if added >= MaxNativeAttributes {
			break
		}
		if _, reserved := out[key]; reserved {
			continue
		}
		value := s.Attributes[key]
		if value == nil {
			continue
		}
		out[key] = value
		added++
	}
	return out
}

// NativeSpans filters out spans already emitted natively by the host, enforces MaxNativeSpansPerFlush,
// and projects each kept span into its native name and attributes.
func NativeSpans(spans []Span) []NativeSpan {
	out := make([]NativeSpan, 0, min(len(spans), MaxNativeSpansPerFlush))
	for _, s := range spans {
		if len(out) >= MaxNativeSpansPerFlush {
			break
		}
		if nativelyEmittedSpanNames[s.Name] {
			continue
		}
		name := s.Name
		if name == "" {
			name = "edgefetch.span"
		}
		out = append(out, NativeSpan{
			Name:       name,
			Attributes: NativeSpanAttributes(s),
		})
	}
	return out
}
