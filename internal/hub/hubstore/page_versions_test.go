package hubstore

import (
	"strconv"
	"testing"
)

func TestSwapLastVersion(t *testing.T) {
	const page = "https://example.com/a"
	for name, dir := range map[string]string{"memory": "", "disk": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			s, err := NewStore(dir, 0)
			if err != nil {
				t.Fatal(err)
			}
			swap := func(owner string, private bool, text, want string) {
				t.Helper()
				got := "none"
				if before := s.SwapLastVersion(owner, private, page, text); before != nil {
					got = *before
				}
				if got != want {
					t.Errorf("%s, private=%v: %q, want %q", owner, private, got, want)
				}
			}
			swap("owner", false, "one", "none")
			swap("gh_7", true, "mine", "none")
			swap("owner", false, "two", "one")
			swap("owner", true, "x", "none")
			swap("gh_8", true, "x", "none")
			swap("gh_7", true, "mine", "mine")
			swap("owner", false, "", "two")
			swap("owner", false, "three", "")
		})
	}

	s, _ := NewStore("", 0)
	for i := range 3 * maxVersionsInMemory {
		s.SwapLastVersion("owner", false, page+strconv.Itoa(i), "text")
	}
	if len(s.versions) != maxVersionsInMemory {
		t.Errorf("%d versions in memory", len(s.versions))
	}
}
