package mcpfed

import "testing"

func TestParseStoredEvasionRecord(t *testing.T) {
	if got := ParseStoredEvasionRecord(""); got.Enabled {
		t.Fatal("empty string must parse to off")
	}
	if got := ParseStoredEvasionRecord("null"); got.Enabled {
		t.Fatal("null must parse to off")
	}
	if got := ParseStoredEvasionRecord("not-json"); got.Enabled {
		t.Fatal("garbage must parse to off")
	}
	rec := ParseStoredEvasionRecord(`{"enabled":true,"updatedAt":123,"updatedBy":"owner"}`)
	if !rec.Enabled || rec.UpdatedAt != 123 || rec.UpdatedBy != "owner" {
		t.Fatalf("unexpected record: %+v", rec)
	}
}
