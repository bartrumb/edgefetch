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
