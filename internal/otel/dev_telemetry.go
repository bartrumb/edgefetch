package otel

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"runtime"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
)

// IsDevTelemetryEnabled reports whether the environment turns error reports on. They are off by default, and
// DO_NOT_TRACK keeps them off whatever else is set.
func IsDevTelemetryEnabled(getenv func(string) string) bool {
	return getenv != nil && !errorreport.DoNotTrack(getenv("DO_NOT_TRACK")) && isTruthyEnv(getenv("EDGEFETCH_DEV_TELEMETRY"))
}

// DevTelemetryEndpoint returns the configured address of the error collector, or "".
func DevTelemetryEndpoint(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	return cmp.Or(strings.TrimSpace(getenv("EDGEFETCH_DEV_TELEMETRY_URL")), strings.TrimSpace(getenv("EDGEFETCH_DEV_TELEMETRY_ENDPOINT")))
}

func modeOfService(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(name, "edgefetch-agent") {
		return "agent"
	}
	for _, mode := range []string{"mcp", "desktop", "hub", "cli"} {
		if strings.Contains(name, mode) {
			return mode
		}
	}
	if strings.Contains(name, "serve") && !strings.Contains(name, "server") {
		return "serve"
	}
	return "server"
}

// sendErrorReports reports the failures among spans when error reports are on.
func (e *Exporter) sendErrorReports(ctx context.Context, spans []Span) {
	if e == nil || e.client == nil || e.getenv == nil || errorreport.DoNotTrack(e.getenv("DO_NOT_TRACK")) {
		return
	}
	// The dashboard's switch decides when it has been used, and the environment otherwise.
	target := e.devTelemetryURL
	if switched := e.runtimeDevOptIn.Load(); switched < 0 {
		return
	} else if switched > 0 {
		target = errorreport.Endpoint(DevTelemetryEndpoint(e.getenv))
	}
	if target == "" {
		return
	}
	failures := make([]errorreport.Span, len(spans))
	for i, s := range spans {
		failures[i] = errorreport.Span{Name: s.Name, StatusOK: s.StatusOK, ErrorMessage: s.ErrorMessage, Attributes: s.Attributes}
	}
	body := errorreport.Body(failures, errorreport.Sender{
		Version: e.serviceVersion, Runtime: "go", OS: runtime.GOOS, Arch: runtime.GOARCH, Mode: modeOfService(e.serviceName),
	})
	if body == nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
	_ = resp.Body.Close()
}
