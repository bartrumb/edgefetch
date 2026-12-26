package extract

import "testing"

func TestGitHubRepoReadmeTwinAccept(t *testing.T) {
	twin, ok := ResolveDeclarativeTwin("https://github.com/golang/go")
	if !ok || twin == nil {
		t.Fatalf("expected github-repo twin for https://github.com/golang/go")
	}
	if twin.ID != "github-repo" {
		t.Fatalf("twin.ID = %q, want %q", twin.ID, "github-repo")
	}
	const wantURL = "https://api.github.com/repos/golang/go/readme"
	if twin.FetchURL != wantURL {
		t.Fatalf("twin.FetchURL = %q, want %q", twin.FetchURL, wantURL)
	}
	const wantAccept = "application/vnd.github.raw+json"
	if twin.Accept != wantAccept {
		t.Fatalf("twin.Accept = %q, want %q", twin.Accept, wantAccept)
	}
}
