package extract

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var diffFuzzEdgeScalars = []any{
	"",
	"   ",
	"&#8203;",
	"<b>bold</b> &amp; &gt; [link](javascript:alert(1))",
	"javascript:alert(1)",
	"http://insecure.example.com/pkg",
	"https://example.com",
	"https://example.com/docs/item",
	"2026-11-20T08:00:00.123Z",
	"2026-02-30T00:00:00Z",
	"Mon, 02 Nov 2026 15:04:05 GMT",
	"not-a-date",
	"1.0.0",
	"v1.0",
	"1.2.0",
	"2.0.0-alpha.1",
	"2.0.0-rc.2",
	"2.0.0-rc.10",
	"2.6.0rc1",
	"not-a-version",
	"@scope%2Fpkg",
	"bad%ZZescape",
	float64(0),
	float64(2),
	float64(-1),
	float64(42.5),
	true,
	false,
	nil,
}

func cloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = cloneJSONValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = cloneJSONValue(val)
		}
		return out
	default:
		return t
	}
}

func diffFuzzMutateJSON(rng *rand.Rand, v any, depth int) any {
	if depth > 5 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := cloneJSONValue(t).(map[string]any)
		keys := make([]string, 0, len(out))
		for k := range out {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		switch rng.Intn(6) {
		case 0:
			// Mutate 1-2 existing fields recursively.
			if len(keys) > 0 {
				k := keys[rng.Intn(len(keys))]
				out[k] = diffFuzzMutateJSON(rng, out[k], depth+1)
			}
			if len(keys) > 1 && rng.Intn(2) == 0 {
				k2 := keys[rng.Intn(len(keys))]
				out[k2] = diffFuzzMutateJSON(rng, out[k2], depth+1)
			}
		case 1:
			// Delete a random key.
			if len(keys) > 0 {
				delete(out, keys[rng.Intn(len(keys))])
			}
		case 2:
			// Replace a random key with an edge scalar, empty array, or empty object.
			if len(keys) > 0 {
				k := keys[rng.Intn(len(keys))]
				switch rng.Intn(5) {
				case 0:
					out[k] = []any{}
				case 1:
					out[k] = map[string]any{}
				default:
					out[k] = diffFuzzEdgeScalars[rng.Intn(len(diffFuzzEdgeScalars))]
				}
			}
		case 3:
			// Inject a JSON error-envelope probe at root/nested level.
			switch rng.Intn(6) {
			case 0:
				out["error"] = "synthetic error"
			case 1:
				out["error"] = float64(0)
			case 2:
				out["code"] = float64(5)
				out["message"] = "Not Found"
			case 3:
				out["data"] = map[string]any{"status": float64(404)}
			case 4:
				out["error-list"] = []any{map[string]any{"code": "not-found"}}
			case 5:
				out["success"] = false
			}
		default:
			for _, k := range keys {
				if rng.Intn(3) == 0 {
					out[k] = diffFuzzMutateJSON(rng, out[k], depth+1)
				}
			}
		}
		return out

	case []any:
		switch rng.Intn(6) {
		case 0:
			return []any{}
		case 1:
			// Single-item boundary.
			if len(t) > 0 {
				return []any{diffFuzzMutateJSON(rng, cloneJSONValue(t[rng.Intn(len(t))]), depth+1)}
			}
			return []any{diffFuzzEdgeScalars[rng.Intn(len(diffFuzzEdgeScalars))]}
		case 2:
			// >25 truncation boundary with shuffled/mutated clones and non-object noise.
			if len(t) == 0 {
				return t
			}
			n := 26 + rng.Intn(5)
			out := make([]any, 0, n)
			for i := 0; i < n; i++ {
				if rng.Intn(10) == 0 {
					out = append(out, diffFuzzEdgeScalars[rng.Intn(len(diffFuzzEdgeScalars))])
					continue
				}
				el := cloneJSONValue(t[rng.Intn(len(t))])
				if rng.Intn(2) == 0 {
					el = diffFuzzMutateJSON(rng, el, depth+1)
				}
				out = append(out, el)
			}
			return out
		default:
			out := cloneJSONValue(t).([]any)
			for i := range out {
				if rng.Intn(2) == 0 {
					out[i] = diffFuzzMutateJSON(rng, out[i], depth+1)
				}
			}
			// Shuffle occasionally to test sort/aggregation order invariance and tie-breaks.
			if len(out) > 1 && rng.Intn(2) == 0 {
				rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
			}
			return out
		}

	default:
		return diffFuzzEdgeScalars[rng.Intn(len(diffFuzzEdgeScalars))]
	}
}

// runFixtureSeededJSONDiffFuzz mutates an adapter's recorded JSON twin fixtures across `trials` seeds and asserts
// byte-identical parity between a frozen legacy Go formatter and the live pure-data dslV2 manifest.
func runFixtureSeededJSONDiffFuzz(
	t *testing.T,
	manifest *DeclarativeAdapterManifest,
	adapterDir string,
	seed int64,
	trials int,
	legacyFn func(parsed any, origURL string) (*DeclarativeFormattedDoc, bool),
	acceptDiff func(rawJSON string, inURL string, legacyOK bool, legacyDoc *DeclarativeFormattedDoc, dslOK bool, dslDoc *DeclarativeFormattedDoc) bool,
) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		if p, ok := decodeJSONWithNumbers([]byte(fx.MockPayload)); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no JSON twin fixture seeds found", adapterDir)
	}

	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for i := 0; i < trials; i++ {
		sc := seeds[i%len(seeds)]
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(payloadBytes)
		reparsed, okDec := decodeJSONWithNumbers(payloadBytes)
		if !okDec {
			continue
		}

		u, err := url.Parse(sc.inURL)
		if err != nil {
			t.Fatal(err)
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(manifest, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}

		wantDoc, wantOK := legacyFn(reparsed, tw.FetchURL)
		gotDoc, gotOK := tw.Format(payload)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDiff != nil && acceptDiff(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
				adapterDir, i, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc, payload)
		}
		if !wantOK {
			continue
		}
		wantBytes, _ := json.Marshal(wantDoc)
		gotBytes, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wantBytes, gotBytes) {
			if acceptDiff != nil && acceptDiff(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
				adapterDir, i, tw.FetchURL, wantBytes, gotBytes, payload)
		}
	}
	if accepted == 0 {
		t.Fatalf("%s: 0/%d mutated payloads were accepted by legacyFn", adapterDir, trials)
	}
}
