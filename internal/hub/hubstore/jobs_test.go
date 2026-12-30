package hubstore

import (
	"fmt"
	"testing"
	"time"
)

const memberJobs = 16 // a member keeps at most this many

func TestStoredJobsAreLimited(t *testing.T) {
	s, err := NewStore("", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range memberJobs + 3 {
		s.PutJob("batch", fmt.Sprintf("a%02d", i), "alice", map[string]any{"n": i})
		s.state.Jobs[fmt.Sprintf("batch\x00a%02d", i)].UpdatedAt = time.Now().UnixMilli() - 1000 + int64(i)
	}
	s.PutJob("batch", "b1", "bob", map[string]any{})
	s.mu.Lock()
	s.dropOldJobsLocked(time.Now())
	s.mu.Unlock()
	count := map[string]int{}
	for _, rec := range s.state.Jobs {
		count[rec.OwnerID]++
	}
	if count["alice"] != memberJobs || count["bob"] != 1 {
		t.Fatalf("kept %v", count)
	}
	if s.state.Jobs["batch\x00a00"] != nil || s.state.Jobs[fmt.Sprintf("batch\x00a%02d", memberJobs+2)] == nil {
		t.Fatal("the oldest jobs must go first")
	}
	s.mu.Lock()
	s.dropOldJobsLocked(time.Now().Add(25 * time.Hour))
	s.mu.Unlock()
	if len(s.state.Jobs) != 0 {
		t.Fatalf("%d jobs outlived their day", len(s.state.Jobs))
	}
}

func TestCancelledJobCannotBeOverwrittenAndUpdatesPayload(t *testing.T) {
	s, err := NewStore("", 0)
	if err != nil {
		t.Fatal(err)
	}
	s.PutJob("agent", "agt_cancel", "alice", map[string]any{
		"status":  "processing",
		"payload": map[string]any{"id": "agt_cancel", "status": "processing"},
	})
	cancelled, ok := s.DeleteOrCancelJob("agent", "agt_cancel", "alice")
	if !ok || cancelled["status"] != "cancelled" {
		t.Fatalf("expected cancelled job, got ok=%v data=%+v", ok, cancelled)
	}
	if payload, _ := cancelled["payload"].(map[string]any); payload["status"] != "cancelled" {
		t.Fatalf("expected nested payload.status=cancelled, got %+v", cancelled["payload"])
	}
	s.PutJob("agent", "agt_cancel", "alice", map[string]any{
		"status":  "completed",
		"payload": map[string]any{"id": "agt_cancel", "status": "completed"},
	})
	got, ok := s.GetJob("agent", "agt_cancel", "alice")
	if !ok || got["status"] != "cancelled" {
		t.Fatalf("PutJob overwrote terminal cancelled status: %+v", got)
	}
}
