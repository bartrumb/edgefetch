package jobs

import (
	"strings"
	"testing"
)

func TestPostingLinkBoundaryAndClosedBoardClassification(t *testing.T) {
	for _, st := range []string{"closed_posting", "soft_404", "temporarily_unavailable", "login_wall", "empty_shell"} {
		if isLiveContentState(st) {
			t.Errorf("isLiveContentState(%q) = true, want false", st)
		}
	}
	if !isLiveContentState("") || !isLiveContentState("article") {
		t.Error("expected normal content states to be live")
	}
	if matchesPostingLink("https://jobs.example.com/123456", "https://jobs.example.com/123", "123") {
		t.Error("matchesPostingLink matched prefix substring 123 inside 123456")
	}
	if !matchesPostingLink("https://jobs.example.com/role/123?utm=x", "https://jobs.example.com/role/123", "123") {
		t.Error("matchesPostingLink missed exact segment boundary 123")
	}
	for _, st := range []string{"temporarily_unavailable", "login_wall", "closed_posting"} {
		got := ClassifyATSBoardStatus(ClassifyBoardStatusParams{HTTPStatus: 200, ContentState: st})
		if got != BoardStatusBlockedOrDown {
			t.Errorf("ClassifyATSBoardStatus(%q) = %q, want %q", st, got, BoardStatusBlockedOrDown)
		}
	}
	// Negative Content-Length must not panic sb.Grow(-1).
	spec := &ATSPreFetchSpec{ID: "greenhouse-board"}
	_ = spec.FormatReader(strings.NewReader(""), -1, "https://boards.greenhouse.io/acme", nil)
}
