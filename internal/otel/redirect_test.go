package otel

import (
	"errors"
	"net/http"
	"testing"
)

func TestExporterClientsRefuseRedirects(t *testing.T) {
	e := NewStandbyDevTelemetryExporter(nil, "edgefetch", "2.9.32", nil)
	defer e.Close()
	if e.client.CheckRedirect == nil {
		t.Fatal("NewStandbyDevTelemetryExporter client missing CheckRedirect")
	}
	if err := e.client.CheckRedirect(&http.Request{}, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected ErrUseLastResponse, got %v", err)
	}
	getenv := func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
			return "http://127.0.0.1:4318"
		}
		return ""
	}
	e2 := newExporterFromEnv(getenv, "edgefetch", "2.9.32", nil, nil, 0)
	if e2 == nil {
		t.Fatal("expected exporter from env")
	}
	defer e2.Close()
	if e2.client.CheckRedirect == nil {
		t.Fatal("newExporterFromEnv client missing CheckRedirect")
	}
	if err := e2.client.CheckRedirect(&http.Request{}, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected ErrUseLastResponse, got %v", err)
	}
}
