package hubauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminTelemetryGetRequiresOwner(t *testing.T) {
	mgr, err := NewManager(Config{DataDir: t.TempDir(), CallerToken: "test-owner-token"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/api/telemetry", nil)
	mgr.HandleAdminTelemetry(rec, req, verifiedSession{
		Principal: Principal{Authenticated: true, Kind: "github", UserID: "gh_member", Role: "member", IsOwner: false},
	}, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member GET /admin/api/telemetry, got %d (%s)", rec.Code, rec.Body.String())
	}
}
