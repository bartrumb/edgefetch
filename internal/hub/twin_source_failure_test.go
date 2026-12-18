package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const ofacListURL = "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML"

// When the caller names the address an adapter reads, a refusal is the answer: asking again as "the page" would only repeat
// the request.
func TestARefusedSourceIsNotAskedAgainAsThePage(t *testing.T) {
	const api = "https://api.nhtsa.gov/recalls/recallsByVehicle?make=blocked&model=test&modelYear=2024"
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		asked := 0
		h := NewRouteHandler(RouteDeps{DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			asked++
			return crawl.FetchReply{Results: []crawl.Result{{URL: api, FinalURL: api, Status: status, Outcome: "http_error"}}}, "agent:n", http.StatusOK, nil
		}})
		out, _, _ := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: api}, http.Header{}, "")
		if asked != 1 || out["ok"] != false || out["status"] != status {
			t.Errorf("HTTP %d: asked %d times, answer %v", status, asked, out)
		}
	}
}

// The sanctions list may be read from the Treasury's own bucket and from nowhere else.
func TestSourceIsReadOnlyWhereItsAdapterSays(t *testing.T) {
	const bucket = "https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com"
	raw, err := os.ReadFile("../extract/adapters/public-records/ofac-sdn/fixtures/default.json")
	var fixture struct {
		MockPayload string `json:"mockPayload"`
	}
	if err != nil || json.Unmarshal(raw, &fixture) != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		final   string
		trusted bool
	}{
		{bucket + "/Published/Current/SDN.XML", true},
		{bucket + "/exports/SDN.XML", true},
		{bucket + "/exports/error/SDN.XML", false},
		{bucket + "/Published/maintenance/SDN.XML", false},
		{"https://other-bucket.s3.us-gov-west-1.amazonaws.com/Published/Current/SDN.XML", false},
		{"https://sanctionslistservice.ofac.treas.gov/error/SDN.XML", false},
	} {
		asked := 0
		h := NewRouteHandler(RouteDeps{DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			asked++
			return crawl.FetchReply{Results: []crawl.Result{{URL: ofacListURL, FinalURL: tc.final, Status: http.StatusOK, Outcome: classify.OutcomeOK,
				ContentType: "application/xml", Body: fixture.MockPayload}}}, "agent:n", http.StatusOK, nil
		}})
		out, _, _ := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: ofacListURL}, http.Header{}, "")
		if asked != 1 {
			t.Errorf("%s: asked %d times", tc.final, asked)
		}
		if tc.trusted && (out["contentState"] != "active" || out["extractorId"] != "ofac-sdn") {
			t.Errorf("%s: state %v from %v", tc.final, out["contentState"], out["extractorId"])
		}
		if !tc.trusted && (out["contentState"] != "soft_404" || strField(out["markdown"]) != "") {
			t.Errorf("%s: state %v, %d bytes of Markdown", tc.final, out["contentState"], len(strField(out["markdown"])))
		}
	}
}
