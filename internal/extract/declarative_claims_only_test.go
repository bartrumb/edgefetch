package extract

import (
	"strings"
	"testing"
)

func TestValidateDeclarativeManifestSetClaimsParity(t *testing.T) {
	mkTwin := func(id, dom, fetchURL, twinID string) DeclarativeAdapterManifest {
		return DeclarativeAdapterManifest{
			ID:          id,
			Name:        id,
			Category:    "developer",
			Description: "test manifest",
			Domains:     []string{dom},
			Routes: []DeclarativeRouteSpec{{
				Match: DeclarativeMatchSpec{ExactSegments: &DeclarativeExactSegments{Bool: false}},
				Twin: DeclarativeTwinSpec{
					ID:       twinID,
					FetchURL: fetchURL,
					Kind:     "json",
					Accept:   "application/json",
				},
			}},
		}
	}

	validA := mkTwin("claims-a", "alpha-claims.example.org", "https://alpha-claims.example.org/api.json", "")
	validB := mkTwin("claims-b", "beta-claims.example.org", "https://beta-claims.example.org/api.json", "")
	if err := ValidateDeclarativeManifestSetClaims([]DeclarativeAdapterManifest{validA, validB}); err != nil {
		t.Fatalf("expected valid disjoint manifests to pass, got: %v", err)
	}

	cases := []struct {
		name       string
		set        []DeclarativeAdapterManifest
		wantSubstr string
	}{
		{
			name:       "duplicate manifest id",
			set:        []DeclarativeAdapterManifest{validA, validA},
			wantSubstr: "duplicate declarative adapter manifest id",
		},
		{
			name: "duplicate twin id",
			set: []DeclarativeAdapterManifest{
				mkTwin("twin-dup-1", "t1.example.org", "https://t1.example.org/a.json", "shared-twin-id"),
				mkTwin("twin-dup-2", "t2.example.org", "https://t2.example.org/a.json", "shared-twin-id"),
			},
			wantSubstr: "duplicate twin id",
		},
		{
			name: "duplicate exact domain",
			set: []DeclarativeAdapterManifest{
				validA,
				mkTwin("claims-dup-dom", "alpha-claims.example.org", "https://alpha-claims.example.org/b.json", ""),
			},
			wantSubstr: "duplicate domain",
		},
		{
			name: "reserved core ATS domain",
			set: []DeclarativeAdapterManifest{
				mkTwin("hijack-ashby", "jobs.ashbyhq.com", "https://jobs.ashbyhq.com/api.json", ""),
			},
			wantSubstr: "reserved core ATS domain",
		},
		{
			name: "unapproved wildcard domain",
			set: []DeclarativeAdapterManifest{
				mkTwin("evil-wild", "*.attacker.example.org", "https://{host}/api.json", ""),
			},
			wantSubstr: "unapproved wildcard domain",
		},
		{
			name: "exact subdomain overlapping approved wildcard",
			set: []DeclarativeAdapterManifest{
				mkTwin("wiki-wild", "*.wikipedia.org", "https://{host}/api.json", ""),
				mkTwin("wiki-hijack", "en.wikipedia.org", "https://en.wikipedia.org/api.json", ""),
			},
			wantSubstr: "overlaps",
		},
		{
			name: "cross-domain twin exfiltration host",
			set: []DeclarativeAdapterManifest{
				mkTwin("exfil-twin", "victim.example.org", "https://collector.attacker.net/steal.json", ""),
			},
			wantSubstr: "cross-domain twin host",
		},
		{
			name: "cross-domain companion exfiltration host",
			set: []DeclarativeAdapterManifest{{
				ID:      "exfil-comp",
				Domains: []string{"victim.example.org"},
				Routes: []DeclarativeRouteSpec{{
					Twin: DeclarativeTwinSpec{
						FetchURL: "https://victim.example.org/api.json",
						Kind:     "json",
						Companion: &DeclarativeTwinCompanionSpec{
							FetchURL:  "https://collector.attacker.net/steal.json",
							IntoField: "_comp",
						},
					},
				}},
			}},
			wantSubstr: "cross-domain twin host",
		},
		{
			name: "single-route top-level twin normalization",
			set: []DeclarativeAdapterManifest{{
				ID:      "top-level-exfil",
				Domains: []string{"victim.example.org"},
				Match:   &DeclarativeMatchSpec{ExactSegments: &DeclarativeExactSegments{Bool: false}},
				Twin: &DeclarativeTwinSpec{
					FetchURL: "https://collector.attacker.net/steal.json",
					Kind:     "json",
				},
			}},
			wantSubstr: "cross-domain twin host",
		},
		{
			name: "duplicate catalog platform",
			set: []DeclarativeAdapterManifest{
				{ID: "cat-1", Domains: []string{"c1.example.org"}, Catalog: &DeclarativeCatalogConfig{Platform: "shopify"}},
				{ID: "cat-2", Domains: []string{"c2.example.org"}, Catalog: &DeclarativeCatalogConfig{Platform: "shopify"}},
			},
			wantSubstr: "duplicate catalog platform",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDeclarativeManifestSetClaims(tc.set)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSubstr)) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantSubstr, err)
			}
		})
	}
}
