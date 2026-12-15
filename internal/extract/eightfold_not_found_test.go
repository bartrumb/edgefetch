package extract

import (
	"strings"
	"testing"
)

// Captured from nvidia.eightfold.ai on 2026-12-15 for a posting that had been taken down.
const eightfoldPositionNotFoundBody = `{"status": 404, "error": {"message": "Position not found"}, "data": {}, "metadata": null}` + "\n"

func TestEightfoldRemovedPostingIsAFinalNotFound(t *testing.T) {
	tw, ok := ResolveDeclarativeTwin("https://nvidia.eightfold.ai/careers/job/893391708161")
	if !ok || tw.AdapterID != "enterprise-ats-full" {
		t.Fatalf("expected the enterprise-ats-full twin, got ok=%v match=%+v", ok, tw)
	}
	if want := "https://nvidia.eightfold.ai/api/pcsx/position_details?position_id=893391708161"; tw.FetchURL != want {
		t.Fatalf("fetch %q, want %q", tw.FetchURL, want)
	}
	nt := tw.NotFoundText()
	if !IsTwinNotFoundAnswer(404, eightfoldPositionNotFoundBody, nt) {
		t.Fatalf("a removed posting must be a final not-found answer (notFoundText=%q)", nt)
	}
	// Other 404s (a gateway page, a moved API) still fall back to reading the page.
	for _, body := range []string{`<html><body>Not Found</body></html>`, `{"status": 404, "error": {"message": "Route not found"}}`} {
		if IsTwinNotFoundAnswer(404, body, nt) {
			t.Fatalf("%q must not count as a removed posting", body)
		}
	}
	// A 200 counts only as a short error document; a real document that quotes the text is not one.
	long := `{"title": "Analyst", "description": "` + strings.Repeat("x", 2000) + ` Position not found "}`
	if IsTwinNotFoundAnswer(200, long, nt) {
		t.Fatal("a long 200 document is not a not-found answer")
	}
	if IsTwinNotFoundAnswer(500, eightfoldPositionNotFoundBody, nt) {
		t.Fatal("only a 404 or a short 200 is a not-found answer")
	}
}
