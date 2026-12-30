package inlinebody

import (
	"slices"
	"testing"
)

func TestChoose(t *testing.T) {
	load, _, left := PlanHydrate([]Result{
		{Bytes: 30},
		{Missing: true, ContentBytes: 10},
		{Missing: true, ContentBytes: 21},
		{Missing: true, ContentBytes: 21, Whole: true},
		{Missing: true, ContentBytes: 101, Whole: true},
		{Missing: true, Extracted: true},
		{Missing: true, Extracted: true, Whole: true},
		{Missing: true},
	}, 100, 20)
	if !slices.Equal(load, []int{1, 3, 6, 7}) || left != 70 {
		t.Errorf("load %v, %d bytes left", load, left)
	}
	if load, _, _ = PlanHydrate([]Result{{Missing: true, ContentBytes: 100}}, 100, 0); len(load) != 1 {
		t.Error("without a limit per body only the budget counts")
	}
}

func TestPlanHydrateFlagsAndPlanStore(t *testing.T) {
	load, omitted, left := PlanHydrate([]Result{
		{HasArtifactBlob: true, HasBodyString: false, HasBodyBase64: false, ContentBytes: 10},
		{HasArtifactBlob: true, HasBodyString: true, Bytes: 30, ContentBytes: 10},
	}, 100, 50)
	if !slices.Equal(load, []int{0}) || !slices.Equal(omitted, []int{0}) || left != 70 {
		t.Fatalf("load=%v omitted=%v left=%d", load, omitted, left)
	}
	pub := PlanStore([]StoreCandidate{
		{Outcome: "ok", HasBodyString: true, BodyNonEmpty: true},
		{Outcome: "ok", HasBodyString: true, BodyNonEmpty: true, HasArtifact: true},
		{Outcome: "ok", HasBodyString: true, BodyNonEmpty: true, Truncated: true},
	}, "stored", false, false)
	if !slices.Equal(pub.Store, []int{0}) || pub.StripBody || pub.MaxContentBytes != MaxContentBytes || pub.ArtifactMeta["visibility"] != nil {
		t.Fatalf("pub=%+v", pub)
	}
	priv := PlanStore([]StoreCandidate{
		{Outcome: "ok", HasBodyString: true, HasArtifact: true},
		{Outcome: "ok", HasBodyString: true, HasArtifactSet: true},
	}, "transient", true, false)
	if !slices.Equal(priv.Store, []int{0}) || !priv.StripBody || priv.ArtifactMeta["visibility"] != "private" {
		t.Fatalf("priv=%+v", priv)
	}
}

func TestPlanHydrateClampsLeftAndBoundsByRemainingBudget(t *testing.T) {
	// Existing inline bytes (including base64) exceeding total budget clamp left to 0 and prevent further loads.
	load, omitted, left := PlanHydrate([]Result{
		{Bytes: 150, HasBodyBase64: true},
		{HasArtifactBlob: true, ContentBytes: 10},
		{HasArtifactBlob: true, ContentBytes: 0},
	}, 100, 50)
	if left != 0 {
		t.Fatalf("left = %d, want 0", left)
	}
	if !slices.Equal(omitted, []int{1, 2}) {
		t.Fatalf("omitted = %v, want [1 2]", omitted)
	}
	if !slices.Equal(load, []int{2}) {
		t.Fatalf("load = %v, want [2] (only 0-byte content fits when left == 0)", load)
	}

	// Remaining budget (left=40) caps loads even when overall budget is 100.
	load, _, left = PlanHydrate([]Result{
		{Bytes: 60},
		{Missing: true, ContentBytes: 50, Whole: true},
		{Missing: true, ContentBytes: 35, Whole: true},
		{Missing: true, ContentBytes: 35, Whole: false},
	}, 100, 20)
	if left != 40 || !slices.Equal(load, []int{2}) {
		t.Fatalf("left=%d load=%v, want left=40 load=[2]", left, load)
	}
}
