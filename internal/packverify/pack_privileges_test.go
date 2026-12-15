package packverify

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// loadEditedPack signs the embedded manifests, after edit, as a valid pack and loads it.
func loadEditedPack(t *testing.T, expires time.Duration, edit func(b map[string]any)) (extract.PackLoadResult, string) {
	t.Helper()
	extract.ResetAdapterPackStateForTests()
	t.Cleanup(extract.ResetAdapterPackStateForTests)
	t.Setenv("EDGEFETCH_DISABLE_REMOTE_PACKS", "")
	pub, priv := deterministicTestKeypair("pack-privileges")
	restore := extract.SetTestAdapterPackKeys([]extract.PackSigningKey{{Kid: "k", Alg: "Ed25519", PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(pub)}})
	t.Cleanup(restore)
	raw, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	var b map[string]any
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	edit(b)
	issued := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	opts := BuildOptions{PackSeq: 9000, IssuedAt: issued, MaxDSLVersion: 2}
	if expires > 0 {
		opts.ExpiresAt = issued.Add(expires)
	}
	gz, env, _, err := BuildUnsignedPack([]byte(marshalCompactJSON(t, b)), opts)
	if err != nil {
		return extract.PackLoadResult{Status: "build_rejected"}, err.Error()
	}
	if err := SignPackEnvelope(&env, "k", priv); err != nil {
		t.Fatal(err)
	}
	res := VerifyAndLoadAdapterPack(gz, []byte(marshalCompactJSON(t, env)), issued.Add(24*time.Hour))
	return res, res.Reason
}

func addManifest(t *testing.T, yaml string) func(b map[string]any) {
	return func(b map[string]any) {
		m, err := extract.ParseDeclarativeYAMLManifest([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal([]byte(marshalCompactJSON(t, m)), &v); err != nil {
			t.Fatal(err)
		}
		b["manifests"] = append(b["manifests"].([]any), v)
	}
}

func editManifest(t *testing.T, id string, edit func(m map[string]any)) func(b map[string]any) {
	return func(b map[string]any) {
		for _, x := range b["manifests"].([]any) {
			if m := x.(map[string]any); m["id"] == id {
				edit(m)
				return
			}
		}
		t.Fatalf("no manifest %q", id)
	}
}

const packHead = `
name: Demo
category: developer
dsl: 2
description: x
domains:
  - pack-demo.com
exampleUrls:
  - https://pack-demo.com/a
`

const packTwinRoute = `
routes:
  - match:
      minSegments: 1
    twin:
      id: %ID%
      fetchUrl: "https://pack-demo.com/c"
      kind: json
      accept: application/json
    dslV2:
      source: {kind: json}
      vars:
        title: {paths: [title]}
      emit:
        titleTemplate: "{title}"
`

func packHTMLRoute(pattern string) string {
	return `
htmlRoutes:
  - mode: dsl_v2
    match:
      minSegments: 1
    dslV2:
      source: {kind: html}
      vars:
        title: {cssText: [title]}
        x:
          cssText: [h1]
          steps:
            - op: regex
              pattern: '` + pattern + `'
      emit:
        titleTemplate: "{title}"
        bullets:
          - label: Note
            template: "{x}"
`
}

func TestPackCannotGrantItselfPrivileges(t *testing.T) {
	twin := strings.ReplaceAll(packTwinRoute, "%ID%", "openai")
	cases := []struct {
		name    string
		expires time.Duration
		edit    func(b map[string]any)
		want    string // part of the reason; empty when the pack must load
	}{
		{name: "unchanged manifests", edit: func(map[string]any) {}},
		{name: "new plain adapter", edit: addManifest(t, "id: zz-demo"+packHead+strings.ReplaceAll(packTwinRoute, "%ID%", "zz-demo"))},
		{name: "new adapter for every host", edit: addManifest(t, "id: zz-demo\nuniversalEngine: true"+packHead+packHTMLRoute("a(b)")), want: "universalEngine"},
		{name: "new adapter with an API key", edit: addManifest(t, "id: zz-demo\nauth_mode: key"+packHead+twin), want: "API key"},
		{name: "new domain on a keyed adapter", edit: editManifest(t, "fred", func(m map[string]any) {
			m["domains"] = append(m["domains"].([]any), "pack-demo.com")
		}), want: `domain "pack-demo.com"`},
		{name: "another key on a keyed adapter", edit: editManifest(t, "fred", func(m map[string]any) {
			tw := m["routes"].([]any)[0].(map[string]any)["twin"].(map[string]any)
			tw["id"] = "openai"
		}), want: `twin "openai"`},
		{name: "costly pattern in a step", edit: addManifest(t, "id: zz-demo"+packHead+packHTMLRoute("("+strings.Repeat(".{0,1000}", 20)+"zq)")), want: "instructions"},
		{name: "valid for a year", expires: 365 * 24 * time.Hour, edit: func(map[string]any) {}, want: "at most 180 days"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, reason := loadEditedPack(t, tc.expires, tc.edit)
			if tc.want == "" {
				if !res.OK {
					t.Fatalf("a harmless pack was refused: %s %s", res.Status, reason)
				}
				return
			}
			if res.OK || !strings.Contains(reason, tc.want) {
				t.Fatalf("want a refusal naming %q, got ok=%v %s %q", tc.want, res.OK, res.Status, reason)
			}
		})
	}
}
