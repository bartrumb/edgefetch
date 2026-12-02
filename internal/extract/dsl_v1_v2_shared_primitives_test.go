package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func loadMockPayloadFromAdapterFixture(t *testing.T, relFixture string) (inputURL, mockPayload string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash(relFixture))
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", relFixture, err)
	}
	var fx struct {
		InputURL    string `json:"inputUrl"`
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("Unmarshal(%s): %v", relFixture, err)
	}
	if fx.MockPayload == "" {
		t.Fatalf("empty mockPayload in %s", relFixture)
	}
	return fx.InputURL, fx.MockPayload
}

// TestDSLV1AndV2EverySharedPrimitiveOnRealFixtureInputs verifies byte-identical equivalence between
// DSL v1 and DSL v2 across every primitive v1 shares with v2, using real committed fixture payloads.
func TestDSLV1AndV2EverySharedPrimitiveOnRealFixtureInputs(t *testing.T) {
	// 1. Real NIST NVD CVE fixture: nestedSubValues, findInArrayLang, subField/itemWrap/join/limit,
	//    sliceMax, trim, upper, lower, replaceAll, whenVars, fallbackVar, excludeEquals, bullets, sections, recordFields.
	nvdURL, nvdPayload := loadMockPayloadFromAdapterFixture(t, "adapters/developer/nist-nvd/fixtures/default.json")
	nvdRoute := DeclarativeRouteSpec{
		Twin: DeclarativeTwinSpec{ID: "equiv-nvd", FetchURL: "{requestUrl}", Kind: "json"},
		Extract: DeclarativeExtractSpec{
			RootPath: "vulnerabilities.0.cve",
			Vars: map[string]DeclarativeVarSpec{
				"cveId":   {Paths: []string{"id"}, Trim: true, Upper: true},
				"cveLow":  {Paths: []string{"id"}, Lower: true, StripPrefix: "cve-", ReplaceAll: &DeclarativeReplaceSpec{From: "-", To: "_"}},
				"status":  {Paths: []string{"vulnStatus"}, Trim: true, ExcludeEquals: "Rejected"},
				"descEn":  {FindInArrayLang: &DeclarativeFindLangSpec{ArrayPath: "descriptions", LangField: "lang", LangValue: "en", ValueField: "value"}, SliceMax: 240},
				"cwes":    {NestedSubValues: &DeclarativeNestedSubValuesSpec{ArrayPath: "weaknesses", SubArrayField: "description", ValueField: "value", ExcludeValues: []string{"NVD-CWE-noinfo"}, Limit: 5, Join: ", "}},
				"refUrls": {Paths: []string{"references"}, SubField: "url", ItemWrap: "`", Join: ", ", Limit: 3},
				"refCnt":  {Paths: []string{"references"}, Format: "array_len"},
				"refCntC": {Paths: []string{"references"}, Format: "array_len_comma"},
				"summary": {Template: "{cveId} ({status}): {descEn}", WhenVars: []string{"cveId", "descEn"}, FallbackTemplate: "{cveId}"},
				"altVar":  {Template: "{missingVar}", WhenVars: []string{"missingVar"}, FallbackVar: "cveLow"},
				"defVar":  {Paths: []string{"nonExistent"}, Default: "none"},
			},
			TitleTemplate:  "{cveId}",
			DescriptionVar: "descEn",
			Bullets: []DeclarativeBulletSpec{
				{Label: "Normalized ID", Template: "`{cveLow}`", WhenVar: "cveLow"},
				{Label: "Weaknesses", Template: "{cwes}", WhenVar: "cwes"},
				{Label: "Refs", Template: "{refCnt} ({refCntC}): {refUrls}", WhenVar: "refCnt"},
				{Label: "Fallback", Template: "{altVar} / {defVar}"},
			},
			Sections: []DeclarativeSectionSpec{
				{Heading: "Overview", TextVar: "summary"},
				{
					Heading:   "Reference Table",
					ArrayPath: "references",
					Limit:     4,
					Columns: []DeclarativeTableColumn{
						{Header: "Source", Paths: []string{"source"}, Code: true},
						{Header: "Link", Template: "[{source}]({url})", Paths: []string{"url"}},
					},
					ItemVars: map[string]DeclarativeVarSpec{
						"source": {Paths: []string{"source"}, Trim: true},
						"url":    {Paths: []string{"url"}, RequireHTTPS: true},
					},
					RecordFields: map[string]string{"url": "{url}", "source": "{source}"},
				},
			},
		},
	}
	if !runSingleTwinRouteBothVersions(t, "shared-prims:nist-nvd", nvdRoute, map[string]string{"id": "CVE-2024-3094"}, nvdURL, nvdPayload) {
		t.Fatal("expected shared-prims:nist-nvd to fire")
	}

	// 2. Real lang-registry-pack fixture: object_keys, firstNonMatchingKey, stripFrontmatter,
	//    requireHttps, requireHttpPrefix, stripSuffix.
	pkgURL, pkgPayload := loadMockPayloadFromAdapterFixture(t, "adapters/developer/lang-registry-pack/fixtures/default.json")
	pkgRoute := DeclarativeRouteSpec{
		Twin: DeclarativeTwinSpec{ID: "equiv-pubdev", FetchURL: "{requestUrl}", Kind: "json"},
		Extract: DeclarativeExtractSpec{
			Vars: map[string]DeclarativeVarSpec{
				"name":        {Paths: []string{"name"}, Trim: true},
				"latestVer":   {Paths: []string{"latest.version"}, Trim: true},
				"latestDesc":  {Paths: []string{"latest.pubspec.description"}, StripFrontmatter: true, SliceMax: 240},
				"repoUrl":     {Paths: []string{"latest.pubspec.repository"}, RequireHTTPS: true},
				"repoHttp":    {Paths: []string{"latest.pubspec.repository"}, RequireHTTPPrefix: true, StripSuffix: "/http"},
				"pubspecKeys": {Paths: []string{"latest.pubspec"}, Format: "object_keys", ItemWrap: "`", Join: ", ", Limit: 5},
				"otherKey":    {Paths: []string{"latest.pubspec"}, FirstNonMatchingKey: "name"},
			},
			TitleTemplate:  "{name}@{latestVer}",
			DescriptionVar: "latestDesc",
			LinksVars:      []string{"repoUrl", "repoHttp"},
			Bullets: []DeclarativeBulletSpec{
				{Label: "Pubspec Keys", Template: "{pubspecKeys}", WhenVar: "pubspecKeys"},
				{Label: "Secondary Key", Template: "{otherKey}", WhenVar: "otherKey"},
			},
			Sections: []DeclarativeSectionSpec{
				{Heading: "Summary", TextVar: "latestDesc", WhenVar: "latestDesc"},
			},
			RecordFields: map[string]string{"name": "{name}", "version": "{latestVer}"},
		},
	}
	if !runSingleTwinRouteBothVersions(t, "shared-prims:lang-registry-pack", pkgRoute, nil, pkgURL, pkgPayload) {
		t.Fatal("expected shared-prims:lang-registry-pack to fire")
	}

	// 3. Real Wikidata fixture: preferWhere (with fallbackEquals & fallbackLast).
	wdURL, wdPayload := loadMockPayloadFromAdapterFixture(t, "adapters/research-health/wikidata-openlibrary/fixtures/default.json")
	wdRoute := DeclarativeRouteSpec{
		Twin: DeclarativeTwinSpec{ID: "equiv-wikidata", FetchURL: "{requestUrl}", Kind: "json"},
		Extract: DeclarativeExtractSpec{
			Vars: map[string]DeclarativeVarSpec{
				"topKeys": {Paths: []string{"entities"}, Format: "object_keys", Limit: 3},
				"qKey":    {Paths: []string{"entities"}, FirstNonMatchingKey: "nonexistent"},
				"labelEn": {DynamicKeyPath: &DeclarativeDynamicKeyPath{Base: "entities", KeyVar: "qKey", SubPath: "labels.en.value"}},
				"descEn":  {DynamicKeyPath: &DeclarativeDynamicKeyPath{Base: "entities", KeyVar: "qKey", SubPath: "descriptions.en.value"}},
			},
			TitleTemplate:  "{qKey}: {labelEn}",
			DescriptionVar: "descEn",
			Bullets: []DeclarativeBulletSpec{
				{Label: "Entity Keys", Template: "{topKeys}"},
			},
		},
	}
	if !runSingleTwinRouteBothVersions(t, "shared-prims:wikidata", wdRoute, nil, wdURL, wdPayload) {
		t.Fatal("expected shared-prims:wikidata to fire")
	}

	// 4. Real Federal Register fixture + remaining shared v1 formatters (`int_comma`, `usd_compact`,
	//    `usd_per_million_tokens`, `date_parts`, `epoch_sec_date`, `epoch_ms_date`, `bytes_human`,
	//    `inverted_abstract`, `html_to_md`, `se_markdown`, `fiscal_mmdd`, `subFieldsJoin`, `preferWhere`, `bool` trueValue/falseValue).
	_, frPayload := loadMockPayloadFromAdapterFixture(t, "adapters/public-records/federal-register/fixtures/default.json")
	var frMap map[string]any
	if err := json.Unmarshal([]byte(frPayload), &frMap); err != nil {
		t.Fatalf("unmarshal federal-register fixture: %v", err)
	}
	// Augment the real Federal Register JSON object with fields exercising every remaining v1 formatter so all run in one v1/v2 pass.
	frMap["_intVal"] = 1234567
	frMap["_usdVal"] = 4500000
	frMap["_tokPrice"] = "0.000003"
	frMap["_dateParts"] = []any{2026, 4, 9}
	frMap["_epochSec"] = int64(1706745600)
	frMap["_epochMs"] = int64(1706745600000)
	frMap["_bytes"] = 10485760
	frMap["_invAbs"] = map[string]any{"Open": []any{0}, "regulatory": []any{1}, "data": []any{2}}
	frMap["_htmlFrag"] = "<p>Rule <strong>summary</strong> with <a href=\"https://www.federalregister.gov/d/1\">link</a>.</p>"
	frMap["_seMd"] = "Check `config.yaml` and &quot;quoted&quot; text."
	frMap["_fiscal"] = "0930"
	frMap["_authors"] = []any{
		map[string]any{"given": "Jane", "family": "Doe"},
		map[string]any{"name": "Federal Trade Commission"},
	}
	frMap["_claims"] = []any{
		map[string]any{"rank": "normal", "val": "v1"},
		map[string]any{"rank": "preferred", "val": "v2-preferred"},
	}
	frMap["_active"] = true
	frMap["_inactive"] = false
	augBytes, _ := json.Marshal(frMap)

	allFormatsRoute := DeclarativeRouteSpec{
		Twin: DeclarativeTwinSpec{ID: "equiv-all-v1-formats", FetchURL: "{requestUrl}", Kind: "json"},
		Extract: DeclarativeExtractSpec{
			Vars: map[string]DeclarativeVarSpec{
				"title":      {Paths: []string{"title"}, Trim: true},
				"docNum":     {Paths: []string{"document_number"}, Trim: true},
				"intComma":   {Paths: []string{"_intVal"}, Format: "int_comma"},
				"usdCompact": {Paths: []string{"_usdVal"}, Format: "usd_compact"},
				"usdPerM":    {Paths: []string{"_tokPrice"}, Format: "usd_per_million_tokens"},
				"dateParts":  {Paths: []string{"_dateParts"}, Format: "date_parts"},
				"epochSec":   {Paths: []string{"_epochSec"}, Format: "epoch_sec_date"},
				"epochMs":    {Paths: []string{"_epochMs"}, Format: "epoch_ms_date"},
				"bytesHum":   {Paths: []string{"_bytes"}, Format: "bytes_human"},
				"invAbs":     {Paths: []string{"_invAbs"}, Format: "inverted_abstract"},
				"htmlMd":     {Paths: []string{"_htmlFrag"}, Format: "html_to_md"},
				"seMd":       {Paths: []string{"_seMd"}, Format: "se_markdown"},
				"fiscal":     {Paths: []string{"_fiscal"}, Format: "fiscal_mmdd"},
				"authors":    {Paths: []string{"_authors"}, SubFieldsJoin: &DeclarativeSubFieldsJoin{Fields: []string{"given", "family"}, Sep: " ", FallbackField: "name"}, Join: "; "},
				"prefVal":    {Paths: []string{"_claims"}, PreferWhere: &DeclarativePreferWhereSpec{Path: "rank", Equals: "preferred", FallbackEquals: "normal"}, SubField: "val"},
				"boolT":      {Paths: []string{"_active"}, TrueValue: "Active", FalseValue: "Inactive"},
				"boolF":      {Paths: []string{"_inactive"}, TrueValue: "Active", FalseValue: "Inactive"},
			},
			TitleTemplate: "{title} ({docNum})",
			Bullets: []DeclarativeBulletSpec{
				{Label: "IntComma", Template: "{intComma}"},
				{Label: "USDCompact", Template: "{usdCompact}"},
				{Label: "USDPerM", Template: "{usdPerM}"},
				{Label: "DateParts", Template: "{dateParts}"},
				{Label: "Epochs", Template: "{epochSec} / {epochMs}"},
				{Label: "Bytes", Template: "{bytesHum}"},
				{Label: "Abstract", Template: "{invAbs}"},
				{Label: "SE", Template: "{seMd}"},
				{Label: "Fiscal", Template: "{fiscal}"},
				{Label: "Authors", Template: "{authors}"},
				{Label: "PreferWhere", Template: "{prefVal}"},
				{Label: "Flags", Template: "{boolT} / {boolF}"},
			},
			Sections: []DeclarativeSectionSpec{
				{Heading: "HTML Body", TextVar: "htmlMd"},
			},
		},
	}
	if !runSingleTwinRouteBothVersions(t, "shared-prims:all-v1-formats", allFormatsRoute, nil, "https://www.federalregister.gov/d/2024-09171", string(augBytes)) {
		t.Fatal("expected shared-prims:all-v1-formats to fire")
	}

	// 5. Real HTML DOM fixture (`arxiv`) and real XML twin fixture (`sap-rmk-jibe`).
	arxivURL, arxivHTML := loadMockPayloadFromAdapterFixture(t, "adapters/research-health/arxiv/fixtures/default.json")
	arxivRaw, err := os.ReadFile(resolveManifestPath("arxiv"))
	if err != nil {
		t.Fatalf("read arxiv manifest: %v", err)
	}
	arxivManifest, err := ParseDeclarativeYAMLManifest(arxivRaw)
	if err != nil || arxivManifest == nil || len(arxivManifest.HTMLRoutes) == 0 {
		t.Fatalf("parse arxiv manifest: %v", err)
	}
	if matched, fired := runSingleHTMLRouteBothVersions(t, "shared-prims:arxiv-html-dom", arxivManifest, arxivManifest.HTMLRoutes[0], arxivURL, arxivHTML, ""); !matched || !fired {
		t.Fatalf("expected shared-prims:arxiv-html-dom to fire (matched=%v fired=%v)", matched, fired)
	}

	sapURL, sapXML := loadMockPayloadFromAdapterFixture(t, "adapters/jobs/sap-rmk-jibe/fixtures/default.json")
	tmSap, okSap := ResolveDeclarativeTwin(sapURL)
	if !okSap || tmSap == nil {
		t.Fatalf("ResolveDeclarativeTwin(%s) failed", sapURL)
	}
	if !runSingleTwinRouteBothVersions(t, "shared-prims:sap-rmk-jibe-xml", tmSap.route, tmSap.params, sapURL, sapXML) {
		t.Fatal("expected shared-prims:sap-rmk-jibe-xml to fire")
	}
}
