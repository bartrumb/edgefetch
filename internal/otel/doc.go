// Package otel propagates W3C Trace Context headers (`traceparent`) and exports spans over
// OTLP/HTTP JSON (`POST <OTEL_EXPORTER_OTLP_ENDPOINT>/v1/traces`) without adding external SDK
// dependencies to `go.mod`.
//
// It reads standard OpenTelemetry environment variables (`OTEL_EXPORTER_OTLP_ENDPOINT`,
// `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_SERVICE_NAME`) and flushes span batches in the background
// so tracing never stalls fetches on server, node, or self-hosted hub processes.
package otel
