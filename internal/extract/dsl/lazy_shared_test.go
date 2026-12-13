package dsl

import (
	"encoding/json"
	"testing"
)

func TestUnmarshalSharingRawPointsIntoTheBuffer(t *testing.T) {
	type bundle struct {
		Name  string               `json:"name"`
		Specs []*LazySpec          `json:"specs"`
		ByID  map[string]*LazySpec `json:"byId"`
	}
	data := []byte(`{"name":"x","specs":[{"dsl":2},{"dsl": 2, "guard":{}}],"byId":{"a":{"dsl":2}}}`)
	var shared, copied bundle
	if err := UnmarshalSharingRaw(data, &shared); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &copied); err != nil {
		t.Fatal(err)
	}
	pairs := [][2]*LazySpec{{shared.Specs[0], copied.Specs[0]}, {shared.Specs[1], copied.Specs[1]}, {shared.ByID["a"], copied.ByID["a"]}}
	for i, p := range pairs {
		if string(p[0].raw) != string(p[1].raw) {
			t.Errorf("spec %d = %s, want %s", i, p[0].raw, p[1].raw)
		}
		if cap(p[0].raw) != len(p[0].raw) {
			t.Errorf("spec %d: appending to it could overwrite the buffer", i)
		}
		if isPartOf(p[1].raw, data) {
			t.Errorf("spec %d: a plain json.Unmarshal must copy", i)
		}
	}
	// A changed buffer shows in the specs that share it, and only there.
	at := 0
	for i := range data {
		if data[i] == '2' {
			at = i
			break
		}
	}
	data[at] = '9'
	if string(shared.Specs[0].raw) != `{"dsl":9}` || string(copied.Specs[0].raw) != `{"dsl":2}` {
		t.Errorf("shared %s, copied %s: the first must point into the buffer", shared.Specs[0].raw, copied.Specs[0].raw)
	}
	if sharedRaw.Load() != nil {
		t.Error("the buffer is still registered")
	}
	if isPartOf(nil, data) || isPartOf([]byte("{"), data) || isPartOf(data, data[:3]) {
		t.Error("foreign bytes taken for a part of the buffer")
	}
}
