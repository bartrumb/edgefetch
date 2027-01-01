package main

import (
	"strings"
	"testing"
)

func TestEvalAdapterFixtureDSLV2TwinAndHTMLAndDelimited(t *testing.T) {
	twinYAML := `
id: demo-pkg
name: Demo Package Registry
category: developer
dsl: 2
description: Upgrades demo package URLs to JSON metadata with DSL v2 transforms.
domains:
  - pkg.example.com
exampleUrls:
  - https://pkg.example.com/gems/rails
match:
  exactSegments: true
  pathSegments:
    - gems
    - param: gem
      charset: pkg
twin:
  fetchUrl: https://pkg.example.com/api/v1/gems/{gem}.json
  kind: json
  accept: application/json
dslV2:
  guard:
    rejectJsonError: true
    requireFields: [name]
  source:
    kind: json
  vars:
    name:
      paths: [name]
    version:
      paths: [version]
    downloads:
      paths: [downloads]
      steps:
        - op: formatNumber
          number:
            thousandsSep: ","
  emit:
    titleTemplate: "{name} {version}"
    bullets:
      - label: Downloads
        template: "{downloads}"
        whenVar: downloads
    sections:
      - heading: Versions
        arrayPath: versions
        itemVars:
          num:
            paths: [number]
          date:
            paths: [built_at]
            steps:
              - op: formatDate
                date:
                  output: isoDate
        columns:
          - header: Version
            template: "{num}"
          - header: Released
            template: "{date}"
        recordFields:
          version: "{num}"
          released: "{date}"
`

	out := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: twinYAML,
		URL:          "https://pkg.example.com/gems/rails",
		ContentType:  "application/json",
		Body:         `{"name":"rails","version":"8.0.1","downloads":543210000,"versions":[{"number":"8.0.1","built_at":"2026-01-15T12:00:00Z"}]}`,
	}, defaultHTMLToMD)

	if !out.OK || !out.Extracted {
		t.Fatalf("expected twin extraction to succeed, got %+v", out)
	}
	if out.MatchedRoute != "twin" || out.Twin == nil || out.Twin.FetchURL != "https://pkg.example.com/api/v1/gems/rails.json" {
		t.Fatalf("unexpected twin resolution: %+v", out.Twin)
	}
	if out.Doc.Title != "rails 8.0.1" {
		t.Fatalf("unexpected title %q", out.Doc.Title)
	}
	if !strings.Contains(out.Doc.Markdown, "543,210,000") || !strings.Contains(out.Doc.Markdown, "2026-01-15") {
		t.Fatalf("expected formatted number and date in markdown:\n%s", out.Doc.Markdown)
	}
	if len(out.Doc.Records) != 1 || out.Doc.Records[0]["version"] != "8.0.1" {
		t.Fatalf("expected structured record, got %+v", out.Doc.Records)
	}

	negRedir := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: twinYAML,
		URL:          "https://pkg.example.com/gems/rails",
		FinalURL:     "https://pkg.example.com/error",
		Status:       200,
		Mode:         "twin",
		Body:         `<html><head><title>404 Not Found</title></head><body><h1>404 Not Found</h1></body></html>`,
	}, defaultHTMLToMD)
	if negRedir.RedirectTrusted == nil || *negRedir.RedirectTrusted {
		t.Fatalf("expected redirect to /error to be untrusted, got %+v", negRedir.RedirectTrusted)
	}
	if negRedir.Extracted {
		t.Fatalf("expected negative payload not to extract")
	}

	htmlYAML := `
id: demo-html
name: Demo HTML Specs
category: developer
dsl: 2
description: Extracts HTML tables and cards using DSL v2 CSS selectors and negative-shell guard.
domains:
  - specs.example.com
exampleUrls:
  - https://specs.example.com/products/widget-1
htmlRoutes:
  - id: demo-html
    match:
      pathPrefix: /products/
    mode: dsl_v2
    dslV2:
      guard:
        rejectNegativeShell: true
        requireVars: [title]
      source:
        kind: html
        html:
          tables:
            specs:
              css: "table.specs"
              mode: kv
          selectAll:
            variants:
              css: "ul.variants > li"
              fields:
                sku:
                  cssAttr:
                    selector: ""
                    attr: data-sku
                label:
                  cssText: [".name"]
      vars:
        title:
          cssText: [h1]
          trim: true
      emit:
        titleTemplate: "{title}"
        kvTables:
          - heading: Technical Specs
            path: specs
            includeRest: true
        sections:
          - heading: Variants
            arrayPath: variants
            itemVars:
              sku:
                paths: [sku]
              label:
                paths: [label]
            columns:
              - header: SKU
                template: "{sku}"
              - header: Variant
                template: "{label}"
            recordFields:
              sku: "{sku}"
              variant: "{label}"
`
	htmlOut := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: htmlYAML,
		URL:          "https://specs.example.com/products/widget-1",
		ContentType:  "text/html",
		Body:         `<!doctype html><html><head><title>Widget One</title></head><body><main><h1>Widget One</h1><table class="specs"><tr><th>Voltage</th><td>48V</td></tr></table><ul class="variants"><li data-sku="W1-STD"><span class="name">Standard</span></li></ul></main></body></html>`,
	}, defaultHTMLToMD)
	if !htmlOut.OK || !htmlOut.Extracted || htmlOut.MatchedRoute != "html" {
		t.Fatalf("expected HTML extraction to succeed, got %+v", htmlOut)
	}
	if !strings.Contains(htmlOut.Doc.Markdown, "| Voltage | 48V |") || len(htmlOut.Doc.Records) != 1 {
		t.Fatalf("unexpected HTML output: md=%s records=%+v", htmlOut.Doc.Markdown, htmlOut.Doc.Records)
	}

	htmlNeg := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: htmlYAML,
		URL:          "https://specs.example.com/products/widget-1",
		ContentType:  "text/html",
		Body:         `<!doctype html><html><head><title>Just a moment...</title></head><body><h1>404 Not Found</h1><p>Cloudflare</p></body></html>`,
	}, defaultHTMLToMD)
	if htmlNeg.Extracted || !htmlNeg.HTMLRouteMatch {
		t.Fatalf("expected HTML route match=true and extracted=false on negative shell, got %+v", htmlNeg)
	}

	csvYAML := `
id: demo-csv
name: Demo CSV Advisories
category: public-records
dsl: 2
description: Streams CSV advisories with bounded Stage 2 filter and severity sort.
domains:
  - feeds.example.com
exampleUrls:
  - https://feeds.example.com/advisories/kev.csv
match:
  pathEquals: [/advisories/kev.csv]
twin:
  fetchUrl: https://feeds.example.com/advisories/kev.csv
  kind: text
  accept: text/csv
dslV2:
  source:
    kind: delimited
    delimited:
      sep: ","
      intoField: rows
  collections:
    criticalRows:
      arrayPath: rows
      filter:
        all:
          - field: status
            op: equals
            value: active
      sort:
        - field: cvss
          dir: desc
          type: num
      limit: 10
  vars:
    activeCount:
      paths: [criticalRows]
      steps:
        - op: count
  emit:
    titleTemplate: "Active Advisories ({activeCount})"
    sections:
      - heading: Prioritized Findings
        arrayPath: criticalRows
        itemVars:
          id:
            paths: [cve_id]
          score:
            paths: [cvss]
          vendor:
            paths: [vendor]
        columns:
          - header: CVE
            template: "{id}"
          - header: CVSS
            template: "{score}"
          - header: Vendor
            template: "{vendor}"
        recordFields:
          cve: "{id}"
          cvss: "{score}"
          vendor: "{vendor}"
`
	csvOut := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: csvYAML,
		URL:          "https://feeds.example.com/advisories/kev.csv",
		ContentType:  "text/csv",
		Body:         "cve_id,vendor,status,cvss\nCVE-2026-1001,Acme,active,7.5\nCVE-2026-1002,Beta,retired,9.9\nCVE-2026-1003,Gamma,active,9.8\n",
	}, defaultHTMLToMD)
	if !csvOut.OK || !csvOut.Extracted || csvOut.Doc.Title != "Active Advisories (2)" {
		t.Fatalf("expected CSV extraction with 2 active rows, got %+v", csvOut)
	}
	if len(csvOut.Doc.Records) != 2 || csvOut.Doc.Records[0]["cve"] != "CVE-2026-1003" {
		t.Fatalf("expected sorted CSV records with CVE-2026-1003 first, got %+v", csvOut.Doc.Records)
	}
}

func TestEvalAdapterFixtureCompanionURLAndThinPageText(t *testing.T) {
	twinYAML := `
id: demo-companion
name: Demo Companion
category: developer
dsl: 2
description: Exposes companionUrl on resolved twin metadata.
domains:
  - comp.example.com
exampleUrls:
  - https://comp.example.com/pkg/demo
match:
  exactSegments: true
  pathSegments:
    - pkg
    - param: name
      charset: pkg
twin:
  fetchUrl: https://comp.example.com/api/v1/{name}.json
  companion:
    fetchUrl: https://comp.example.com/api/v1/{name}/extra.json
    intoField: _extra
    accept: application/json
  kind: json
  accept: application/json
dslV2:
  source:
    kind: json
  vars:
    name:
      paths: [name]
  emit:
    titleTemplate: "{name}"
`
	twinOut := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: twinYAML,
		URL:          "https://comp.example.com/pkg/demo",
		ContentType:  "application/json",
		Body:         `{"name":"demo"}`,
	}, defaultHTMLToMD)
	if !twinOut.OK || twinOut.Twin == nil || twinOut.Twin.CompanionURL != "https://comp.example.com/api/v1/demo/extra.json" {
		t.Fatalf("expected companionUrl in twin metadata, got %+v", twinOut.Twin)
	}

	htmlYAML := `
id: demo-thin
name: Demo Thin Card
category: developer
dsl: 2
description: Emits a short card so CurrentMD appends Page Text.
domains:
  - thin.example.com
exampleUrls:
  - https://thin.example.com/item/1
htmlRoutes:
  - id: demo-thin
    match:
      pathPrefix: /item/
    mode: dsl_v2
    dslV2:
      source:
        kind: html
      vars:
        title:
          cssText: [h1]
          trim: true
      emit:
        titleTemplate: "{title}"
`
	pageMD := "# Widget\n\n" + strings.TrimSpace(strings.Repeat("detailed paragraph prose for testing ", 50))
	htmlOut := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: htmlYAML,
		URL:          "https://thin.example.com/item/1",
		ContentType:  "text/html",
		Body:         `<!doctype html><html><body><h1>Widget</h1></body></html>`,
		CurrentMD:    pageMD,
	}, defaultHTMLToMD)
	if !htmlOut.OK || !htmlOut.Extracted || htmlOut.Doc == nil {
		t.Fatalf("expected HTML extraction to succeed, got %+v", htmlOut)
	}
	if !strings.Contains(htmlOut.Doc.Markdown, "## Page Text") || !strings.Contains(htmlOut.Doc.Markdown, "detailed paragraph prose") {
		t.Fatalf("expected ## Page Text appended from CurrentMD, got:\n%s", htmlOut.Doc.Markdown)
	}
}
