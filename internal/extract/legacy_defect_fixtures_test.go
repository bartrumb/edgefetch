package extract

import "path/filepath"

// legacyDefectFixtures are live-page fixtures added after the DSL v2 migrations, for defects the legacy Go extractors
// had too. Their expected output differs from the frozen legacy copy on purpose, so the differential parity suites do
// not use them as seeds. The migration goldens and the fixture harness still check them.
var legacyDefectFixtures = map[string]bool{
	"supremecourt-gov/opinions-two-tables.json":   true, // legacy read only the first opinions table
	"bis-entity-list/banner-then-main-h1.json":    true, // legacy title was the site banner
	"bis-entity-list/press-release-h2.json":       true,
	"fed-h15-datadownload/release-banner-h1.json": true,
	"mitre-cwe-capec/live-capec-entry.json":       true,
	"mitre-cwe-capec/live-cwe-entry.json":         true,
	"sheldon-brown/article-footer-h1.json":        true, // legacy title was the footer heading
	"finalsite/home-element-h1.json":              true, // legacy title was a news list heading
	"acalog/index-script-notice.json":             true, // legacy description opened with the "Javascript is currently not supported" notice
	"edx-coursera/long-course-facts.json":         true, // legacy cut course facts mid-word at 40 or 80 characters
}

func isLegacyDefectFixture(path string) bool {
	return legacyDefectFixtures[filepath.Base(filepath.Dir(filepath.Dir(path)))+"/"+filepath.Base(path)]
}
