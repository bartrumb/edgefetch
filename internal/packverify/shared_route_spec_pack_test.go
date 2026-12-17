package packverify

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// sharedSpecPackManifestJSON is a manifest whose nine routes inherit one top-level dslV2 (PRIMITIVES-RFC P35): a
// 198-byte defaults bullet label plus `variants` titles of `branchLen` bytes. Authored literal bytes:
// 198 + variants*branchLen. Merged into every variant on every route (the pre-P35 count): 9*variants*(198+branchLen).
func sharedSpecPackManifestJSON(variants, branchLen int) json.RawMessage {
	label := strings.Repeat("Label ", 33)[:198]
	branch := strings.Repeat("Branch ", 40)[:branchLen]
	var vs, rs []string
	for i := 0; i < variants; i++ {
		vs = append(vs, fmt.Sprintf(`{"when":{"hasPath":"k%d"},"extract":{"emit":{"titleTemplate":%q}}}`, i, branch+"{t}"))
	}
	for i := 0; i < 9; i++ {
		rs = append(rs, fmt.Sprintf(`{"match":{"pathPrefix":"/r%d/"},"twin":{"fetchUrl":"{requestUrl}","kind":"json","accept":"application/json"}}`, i))
	}
	return json.RawMessage(fmt.Sprintf(`{"id":"shared-spec-pack","name":"Shared Spec Pack","category":"developer","dsl":2,`+
		`"description":"Synthetic test adapter whose routes share one dslV2 spec.","domains":["shared-spec-pack.example.org"],`+
		`"exampleUrls":["https://shared-spec-pack.example.org/r0/widget"],`+
		`"dslV2":{"defaults":{"source":{"kind":"json"},"vars":{"t":{"paths":["t"]}},"emit":{"bullets":[{"label":%q,"template":"{t}"}]}},"variants":[%s]},`+
		`"routes":[%s]}`, label, strings.Join(vs, ","), strings.Join(rs, ",")))
}

// candidateWithRawManifest appends a raw manifest to the embedded baseline without re-marshalling the baseline:
// a decoded dslV2 spec marshals in its merged form, and a pack is signed over the compiled.json bytes as authored.
func candidateWithRawManifest(t *testing.T, rawBase []byte, extra json.RawMessage) []byte {
	t.Helper()
	var b struct {
		Version   int               `json:"version"`
		Manifests []json.RawMessage `json:"manifests"`
	}
	if err := json.Unmarshal(rawBase, &b); err != nil {
		t.Fatal(err)
	}
	b.Manifests = append(b.Manifests, extra)
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestSharedRouteSpecPackCountsAuthoredLiterals runs the pack builder and the loader on a shared-spec manifest whose
// literals exceed MaxPackManifestLiteralBytes only when expanded: it builds, activates and resolves on every
// inheriting route. A shared spec whose authored literals exceed the cap is still refused by the builder.
func TestSharedRouteSpecPackCountsAuthoredLiterals(t *testing.T) {
	activePub, activePriv := deterministicTestKeypair("edgefetch-test-only-adapter-pack-ed25519-seed-active-v1")
	restoreKeys := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{{
		Kid:                "test-ef-pack-shared",
		Alg:                "Ed25519",
		PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(activePub),
		NotBeforeSeq:       1,
	}})
	defer restoreKeys()
	extract.ResetAdapterPackStateForTests()
	defer extract.ResetAdapterPackStateForTests()

	rawBase, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	opts := BuildOptions{
		PackVersion:      "2026.12.06.1",
		PackSeq:          2050,
		IssuedAt:         time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC),
		ExpiresAt:        time.Date(2027, 3, 2, 6, 0, 0, 0, time.UTC),
		MinEngineVersion: extract.DefaultEngineVersion,
		MaxDSLVersion:    2,
		BaselineJSON:     rawBase,
	}

	// 198 + 7*200 = 1,598 authored bytes; 25,074 when merged into every variant of every route.
	gz, env, _, err := BuildUnsignedPack(candidateWithRawManifest(t, rawBase, sharedSpecPackManifestJSON(7, 200)), opts)
	if err != nil {
		t.Fatalf("BuildUnsignedPack(shared spec): %v", err)
	}
	if err := SignPackEnvelope(&env, "test-ef-pack-shared", activePriv); err != nil {
		t.Fatal(err)
	}
	res := VerifyAndLoadAdapterPack(gz, []byte(marshalCompactJSON(t, env)), time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC))
	if !res.OK || res.Status != "activated" {
		t.Fatalf("shared-spec pack did not activate: %+v", res)
	}
	for _, u := range []string{"https://shared-spec-pack.example.org/r0/widget", "https://shared-spec-pack.example.org/r8/widget"} {
		twin, ok := extract.ResolveDeclarativeTwin(u)
		if !ok || twin == nil || twin.FetchURL != u {
			t.Fatalf("%s did not resolve through the inherited spec (ok=%v twin=%+v)", u, ok, twin)
		}
		doc, ok := twin.Format(`{"k3":1,"t":"Widget"}`)
		if !ok || !strings.HasSuffix(doc.Title, "Widget") || !strings.Contains(doc.Markdown, "Label") {
			t.Fatalf("%s: inherited spec did not format: %v %+v", u, ok, doc)
		}
	}

	// 198 + 8*240 = 2,118 authored bytes: over the unchanged cap.
	opts.PackSeq = 2051
	if _, _, _, err := BuildUnsignedPack(candidateWithRawManifest(t, rawBase, sharedSpecPackManifestJSON(8, 240)), opts); err == nil ||
		!strings.Contains(err.Error(), "ValidatePackTemplates") || !strings.Contains(err.Error(), "exceed 2048 byte cap") {
		t.Fatalf("a shared spec over the cap must be refused, got %v", err)
	}
}
