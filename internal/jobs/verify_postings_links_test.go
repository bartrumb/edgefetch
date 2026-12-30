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

	// Generic nav/footer links on an ATS domain must not count as open postings or clear b.partial.
	total := 5
	c := &call{}
	board := c.readOpenBoard("https://job-boards.greenhouse.io/acme", "greenhouse", &PageReply{
		OK: true, Status: 200, Truncated: true, Total: &total, ExtractorID: "greenhouse-board",
		Jobs: []StructuredJobRecord{{Title: "Backend Engineer", URL: "https://job-boards.greenhouse.io/acme/jobs/101"}},
		Links: []string{
			"https://job-boards.greenhouse.io/acme/jobs/101",
			"https://job-boards.greenhouse.io/privacy",
			"https://job-boards.greenhouse.io/terms",
			"https://job-boards.greenhouse.io/acme",
			"https://job-boards.greenhouse.io/otherco/jobs/202",
			"https://acme.com/about",
		},
	})
	if !board.partial {
		t.Fatalf("expected board.partial=true when generic nav/footer links pad r.Links past Total=%d", total)
	}
	emptyBoard := c.readOpenBoard("https://jobs.ashbyhq.com/acme", "ashby", &PageReply{
		OK: true, Status: 200, ExtractorID: "ashby-board",
		Links: []string{
			"https://jobs.ashbyhq.com/acme/privacy",
			"https://jobs.ashbyhq.com/acme/login",
			"https://jobs.ashbyhq.com/acme/terms",
		},
	})
	if emptyBoard.status != BoardStatusEmptyBoard {
		t.Fatalf("expected BoardStatusEmptyBoard when only nav/footer links exist, got %q", emptyBoard.status)
	}
}
