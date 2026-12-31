package crawljob

import "testing"

func TestStepStorageBounds(t *testing.T) {
	maxPages, maxErrors := StepStorageBounds(10, 7)
	if maxPages != 3 || maxErrors != MinStepErrorsToStore {
		t.Fatalf("StepStorageBounds(10, 7) = (%d, %d), want (3, %d)", maxPages, maxErrors, MinStepErrorsToStore)
	}
	maxPages, maxErrors = StepStorageBounds(10, 12)
	if maxPages != 0 || maxErrors != MinStepErrorsToStore {
		t.Fatalf("StepStorageBounds(10, 12) = (%d, %d), want (0, %d)", maxPages, maxErrors, MinStepErrorsToStore)
	}
	maxPages, maxErrors = StepStorageBounds(120, 10)
	if maxPages != 110 || maxErrors != 120 {
		t.Fatalf("StepStorageBounds(120, 10) = (%d, %d), want (110, 120)", maxPages, maxErrors)
	}
	maxPages, maxErrors = StepStorageBounds(0, 5)
	if maxPages != -1 || maxErrors != MinStepErrorsToStore {
		t.Fatalf("StepStorageBounds(0, 5) = (%d, %d), want (-1, %d)", maxPages, maxErrors, MinStepErrorsToStore)
	}
}
