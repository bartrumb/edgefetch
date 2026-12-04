package classify

import "testing"

// TestClassifyContentStateNSFServiceNotificationEnvelope: the NSF Awards API reports bad requests as
// HTTP 200 {"response":{"serviceNotification":[...]}}. That envelope is an API error, not active
// content, while a response that carries awards stays active.
func TestClassifyContentStateNSFServiceNotificationEnvelope(t *testing.T) {
	const u = "https://api.nsf.gov/services/v1/awards.json?keyword=synthetic"
	errBody := `{"response":{"serviceNotification":[{"notificationType":"ERROR","notificationMessage":"Invalid parameter: rpp"}]}}`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: u, RawHTML: errBody}); cs.State == "active" {
		t.Fatalf("NSF serviceNotification envelope classified active (%s)", cs.Reason)
	}
	dataBody := `{"response":{"award":[{"id":"2400101","title":"Synthetic Award"}]}}`
	if cs := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: u, RawHTML: dataBody}); cs.State != "active" {
		t.Fatalf("NSF award list got %q (%s), want active", cs.State, cs.Reason)
	}
}
