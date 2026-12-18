package hubstore

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestSalaryLogSurvivesARestartAndStaysBounded(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewStore(dir, 0); err != nil {
		t.Fatal(err)
	}
	l := NewSalaryLog(dir)
	many := make([]jobs.SalaryObservation, maxSalaryObservations+10)
	for i := range many {
		many[i] = jobs.SalaryObservation{URL: fmt.Sprintf("https://jobs.example.com/%d", i), TitleFamily: "engineer", SeenAt: int64(i)}
	}
	if err := l.Record(many); err != nil {
		t.Fatal(err)
	}
	again := NewSalaryLog(dir)
	if len(again.byID) != maxSalaryObservations {
		t.Errorf("kept %d observations", len(again.byID))
	}
	if _, oldestKept := again.byID["https://jobs.example.com/0"]; oldestKept {
		t.Error("the oldest observation was kept")
	}
	got := again.Read("engineer", int64(len(many)-3))
	if len(got) != 3 || got[0].SeenAt != int64(len(many)-1) {
		t.Errorf("recent observations = %+v", got)
	}
	if len(again.Read("designer", 0)) != 0 {
		t.Error("another title family matched")
	}

	if err := os.WriteFile(filepath.Join(dir, "state", "salaries.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := NewSalaryLog(dir); l.Record(many[:1]) != nil || len(l.Read("engineer", 0)) != 1 {
		t.Error("a broken file must start an empty log")
	}
}
