package inlinebody

import (
	"slices"
	"testing"
)

func TestChoose(t *testing.T) {
	load, left := Choose([]Result{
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
	if load, _ = Choose([]Result{{Missing: true, ContentBytes: 100}}, 100, 0); len(load) != 1 {
		t.Error("without a limit per body only the budget counts")
	}
}
