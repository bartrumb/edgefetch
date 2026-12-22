package catalog

import "testing"

func TestReadCallAcceptsStringTrueFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   map[string]any
		want bool
	}{
		{"availableOnly string true", map[string]any{"catalogId": "cat-1", "availableOnly": "true"}, true},
		{"availableOnly string 1", map[string]any{"catalogId": "cat-1", "availableOnly": "1"}, true},
		{"inStockOnly string true", map[string]any{"catalogId": "cat-1", "inStockOnly": "true"}, true},
		{"availableOnly string false", map[string]any{"catalogId": "cat-1", "availableOnly": "false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ReadCall(tc.in)
			if got.Filter.AvailableOnly != tc.want {
				t.Fatalf("AvailableOnly = %v, want %v", got.Filter.AvailableOnly, tc.want)
			}
			if !got.WantsRecords {
				t.Fatal("expected WantsRecords = true when flag param is present")
			}
		})
	}
}
