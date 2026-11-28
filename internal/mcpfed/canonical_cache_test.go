package mcpfed

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestCanonicalizeJSONBytesAndValues(t *testing.T) {
	a := `{"b": 2, "a": 1, "nested": {"z": [true, false, null, "x&y<z>"], "a": -0.0}}`
	b := `{ "nested" : { "a" : 0 , "z" : [ true , false , null , "x&y<z>" ] } , "a" : 1.0 , "b" : 2 }`
	ca, err := CanonicalizeJSONBytes([]byte(a))
	if err != nil {
		t.Fatalf("CanonicalizeJSONBytes(a) failed: %v", err)
	}
	cb, err := CanonicalizeJSONBytes([]byte(b))
	if err != nil {
		t.Fatalf("CanonicalizeJSONBytes(b) failed: %v", err)
	}
	want := `{"a":1,"b":2,"nested":{"a":0,"z":[true,false,null,"x&y<z>"]}}`
	if string(ca) != want || string(cb) != want {
		t.Fatalf("canonical mismatch:\ngot a: %s\ngot b: %s\nwant : %s", ca, cb, want)
	}

	// Negative zero float64 value
	negZero := math.Copysign(0, -1)
	cz, err := CanonicalizeJSONValue(map[string]any{"n": negZero, "arr": []any{negZero, 1e2}})
	if err != nil {
		t.Fatalf("CanonicalizeJSONValue(-0) failed: %v", err)
	}
	if string(cz) != `{"arr":[0,100],"n":0}` {
		t.Fatalf("expected -0 normalized to 0, got %s", cz)
	}

	// Non-finite float must error
	if _, err := CanonicalizeJSONValue(math.NaN()); err == nil {
		t.Fatal("expected NaN to return error")
	}
	if _, err := CanonicalizeJSONValue(math.Inf(1)); err == nil {
		t.Fatal("expected +Inf to return error")
	}
}

func TestCanonicalizeJSONUTF16KeyOrdering(t *testing.T) {
	// In UTF-16 (JS): U+1F600 encodes as 0xD83D 0xDE00 < 0xE000 (U+E000).
	// In UTF-8 bytes: U+1F600 starts with 0xF0 > 0xEE (U+E000).
	raw := `{"\uE000":1,"😀":2,"\uD7FF":0}`
	got, err := CanonicalizeJSONBytes([]byte(raw))
	if err != nil {
		t.Fatalf("CanonicalizeJSONBytes UTF-16 failed: %v", err)
	}
	want := "{\"\uD7FF\":0,\"😀\":2,\"\uE000\":1}"
	if string(got) != want {
		t.Fatalf("expected UTF-16 key order %q, got %q", want, string(got))
	}
}

func TestCanonicalizeJSONDepthCap32(t *testing.T) {
	depth32 := strings.Repeat(`{"a":`, 31) + `{"leaf":1}` + strings.Repeat(`}`, 31)
	if _, err := CanonicalizeJSONBytes([]byte(depth32)); err != nil {
		t.Fatalf("expected depth 32 to succeed, got %v", err)
	}

	depth33 := strings.Repeat(`{"a":`, 32) + `{"leaf":1}` + strings.Repeat(`}`, 32)
	if _, err := CanonicalizeJSONBytes([]byte(depth33)); err == nil {
		t.Fatal("expected depth 33 to fail depth cap")
	}

	// Also test CanonicalizeJSONValue directly at depth 33
	var val any = 1
	for i := 0; i < 33; i++ {
		val = OrderedObject{{Key: "k", Value: val}}
	}
	if _, err := CanonicalizeJSONValue(val); err == nil {
		t.Fatal("expected CanonicalizeJSONValue depth 33 to fail")
	}
}

func TestBuildFederatedMCPCacheKeyIsolationAndDeterminism(t *testing.T) {
	k1, err := BuildFederatedMCPCacheKey("alice", "github", "search_code", json.RawMessage(`{"b":2,"a":1}`))
	if err != nil {
		t.Fatalf("BuildFederatedMCPCacheKey k1 failed: %v", err)
	}
	k2, err := BuildFederatedMCPCacheKey("alice", "GITHUB", "search_code", json.RawMessage(`{ "a" : 1 , "b" : 2 }`))
	if err != nil {
		t.Fatalf("BuildFederatedMCPCacheKey k2 failed: %v", err)
	}
	if k1.Visibility != "private" || k2.Visibility != "private" {
		t.Fatalf("expected visibility=private, got %q / %q", k1.Visibility, k2.Visibility)
	}
	if k1.Preimage != k2.Preimage {
		t.Fatalf("expected deterministic preimage match:\nk1=%s\nk2=%s", k1.Preimage, k2.Preimage)
	}
	wantPre := "mcpfed:v1|5:alice|6:github|11:search_code|13:{\"a\":1,\"b\":2}"
	if k1.Preimage != wantPre {
		t.Fatalf("unexpected preimage:\ngot : %s\nwant: %s", k1.Preimage, wantPre)
	}

	// Different args must not collide
	kDiffArgs, err := BuildFederatedMCPCacheKey("alice", "github", "search_code", json.RawMessage(`{"a":1,"b":3}`))
	if err != nil {
		t.Fatalf("kDiffArgs failed: %v", err)
	}
	if kDiffArgs.Preimage == k1.Preimage {
		t.Fatal("different args must produce distinct cache keys")
	}

	// Different users must not collide
	kBob, err := BuildFederatedMCPCacheKey("bob", "github", "search_code", json.RawMessage(`{"a":1,"b":2}`))
	if err != nil {
		t.Fatalf("kBob failed: %v", err)
	}
	if kBob.Preimage == k1.Preimage {
		t.Fatal("different userIds must produce distinct cache keys")
	}

	// Length-prefix prevents delimiter collision (e.g. "a|b" + "c" vs "a" + "b|c")
	kDelim1, _ := BuildFederatedMCPCacheKey("a|6:github", "github", "get_issue", nil)
	kDelim2, _ := BuildFederatedMCPCacheKey("a", "github", "get_issue", nil)
	if kDelim1.Preimage == kDelim2.Preimage || kDelim2.CanonicalArgs != "{}" {
		t.Fatalf("delimiter collision or empty args failure: %+v vs %+v", kDelim1, kDelim2)
	}

	// Validation errors
	if _, err := BuildFederatedMCPCacheKey("   ", "github", "get_issue", nil); err == nil {
		t.Fatal("expected empty userId to fail")
	}
	if _, err := BuildFederatedMCPCacheKey("alice", "bad__slug", "get_issue", nil); err == nil {
		t.Fatal("expected invalid serverSlug to fail")
	}
	if _, err := BuildFederatedMCPCacheKey("alice", "github", "__proto__", nil); err == nil {
		t.Fatal("expected unsafe toolName to fail")
	}
	if _, err := BuildFederatedMCPCacheKey("alice", "github", "get_issue", json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected malformed args JSON to fail")
	}
}
