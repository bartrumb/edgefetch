package hubstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
)

func setFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "sets", "*", "*", "*", "*.gz"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestArtifactSetsExpireAndRenewTogether(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("0123456789 line\n", 100_000)
	put := func() string {
		sum, first, err := s.StoreSet(context.Background(), "owner", "text/plain", strings.NewReader(text))
		if err != nil || !strings.HasPrefix(text, first) || first == "" {
			t.Fatalf("store: %v", err)
		}
		return strings.TrimPrefix(sum.ID, "set:")
	}
	sha := put()
	files := setFiles(t, dir)
	if len(files) != 3 { // two blocks and the index
		t.Fatalf("files: %v", files)
	}
	age := func(d time.Duration) {
		at := time.Now().Add(-d)
		for _, f := range files {
			if err := os.Chtimes(f, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Storing the same download again renews every part of it.
	age(artifactSetTTL - time.Minute)
	if again := put(); again != sha {
		t.Fatalf("same text, other set: %s", again)
	}
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || time.Since(st.ModTime()) > time.Hour {
			t.Fatalf("%s was not renewed: %v", f, err)
		}
	}

	age(artifactSetTTL + time.Minute)
	if _, ok := s.OpenSet("owner", true, false, sha); ok {
		t.Fatal("expired set still opens")
	}
	s.pruneSets(time.Now().Add(2 * time.Minute))
	if left := setFiles(t, dir); len(left) != 0 {
		t.Fatalf("expired files left: %v", left)
	}
}

func TestArtifactSetEdges(t *testing.T) {
	mem, err := NewStore("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mem.StoreSet(context.Background(), "owner", "", strings.NewReader("x")); err == nil {
		t.Fatal("stored a set in memory")
	}
	s, err := NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("ab😀\n", 250_000)
	sum, _, err := s.StoreSet(context.Background(), "gh:1", "", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	set, ok := s.OpenSet("gh:1", false, true, strings.TrimPrefix(sum.ID, "set:"))
	if !ok {
		t.Fatal("not found")
	}
	for _, tc := range []struct {
		off, limit, start int
		want              string
	}{
		{-5, 3, 0, "ab"}, {3, 1, 2, "😀"}, {2, 5, 2, "😀\n"}, {len(text), 10, len(text), ""}, {len(text) + 50, 10, len(text), ""}, {len(text) - 1, 10, len(text) - 1, "\n"},
	} {
		got, start, ok := set.Page(tc.off, tc.limit)
		if !ok || got != tc.want || start != tc.start {
			t.Errorf("Page(%d,%d) = %q at %d, %v", tc.off, tc.limit, got, start, ok)
		}
	}

	// A stored index cannot list blocks of another tenant.
	idx := set.Index
	if _, ok := s.OpenSet("gh:2", false, false, strings.TrimPrefix(sum.ID, "set:")); ok || idx == nil {
		t.Fatal("another tenant opened the set")
	}
	gz, _ := os.ReadFile(s.setPath(setScope("gh:1"), setIndexDir, strings.TrimPrefix(sum.ID, "set:")))
	if err := s.PutSetIndex("gh:2", strings.TrimPrefix(sum.ID, "set:"), gz); !errors.Is(err, ErrSetBlockMissing) {
		t.Fatalf("index over another tenant's blocks: %v", err)
	}

	q, qErr := artifactsearch.ParseQuery(map[string]any{"text": "nothing like this"}, "x")
	if qErr != nil {
		t.Fatal(qErr)
	}
	res, sErr := set.Search(q, sum.ID, 40_000)
	if sErr != nil || !res.TotalMatchesComplete || len(res.Matches) != 0 || res.Format != "raw" {
		t.Fatalf("search: %+v %v", res, sErr)
	}
}
