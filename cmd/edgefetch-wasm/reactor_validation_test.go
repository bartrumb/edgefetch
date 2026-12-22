package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/trackerlist"
)

func TestReactorEmptyRawMetaAndEmptyCollectionIDRejected(t *testing.T) {
	var b strings.Builder
	for i := range trackerlist.MinHosts {
		fmt.Fprintf(&b, "t%d.example\n", i)
	}
	hosts := b.String()
	meta := json.RawMessage(`{"rawMeta":"","actualSha256":"` + strings.Repeat("a", 64) + `"}`)
	out, handled, err := handleTrackerListRawRPC("validate_stored_tracker_list", meta, hosts)
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m, _ := out.(map[string]any)
	if m["ok"] != false {
		t.Fatalf("empty rawMeta must fail validation, got %#v", m)
	}

	out2, handled2, err2 := handleCollectionRPC("collection_terms", json.RawMessage(`{"collectionId":"","query":"hello"}`))
	if !handled2 || err2 != nil {
		t.Fatalf("collection_terms handled=%v err=%v", handled2, err2)
	}
	m2, _ := out2.(map[string]any)
	if m2["validKey"] != false {
		t.Fatalf("explicit empty collectionId must have validKey=false, got %#v", m2)
	}

	out3, handled3, err3 := handleCollectionRPC("collection_terms", json.RawMessage(`{"query":"hello"}`))
	if !handled3 || err3 != nil {
		t.Fatalf("collection_terms omitted id handled=%v err=%v", handled3, err3)
	}
	m3, _ := out3.(map[string]any)
	if m3["validKey"] != true {
		t.Fatalf("omitted collectionId should remain validKey=true, got %#v", m3)
	}
}
