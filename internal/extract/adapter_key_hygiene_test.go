package extract

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestAdaptersDoNotCommitRealAPIKeys scans adapter YAMLs and fixtures for literal API keys
// (allowing explicit placeholders such as YOUR_*, EXAMPLE*, TEST*, DEMO*, or repeated zeros/x).
// Generated README.md files are checked only after regen; source YAMLs and fixtures are always checked.
func TestAdaptersDoNotCommitRealAPIKeys(t *testing.T) {
	reParam := regexp.MustCompile(`(?i)\b(passkey|api_key|apikey|access_token)=([A-Za-z0-9._-]{16,})`)
	reHexKey := regexp.MustCompile(`(?i)\bkey=([0-9a-f]{24,})`)

	isPlaceholder := func(val string) bool {
		upper := strings.ToUpper(val)
		for _, p := range []string{"YOUR_", "EXAMPLE", "TEST", "DEMO", "PLACEHOLDER", "REPLACE_", "REDACTED", "DUMMY", "FAKE"} {
			if strings.HasPrefix(upper, p) || strings.Contains(upper, "YOUR_"+p) {
				return true
			}
		}
		if strings.HasPrefix(strings.ToLower(val), "00000000-0000-0000-0000-") {
			return true
		}
		allZero := strings.Trim(val, "0-") == ""
		allX := strings.Trim(strings.ToLower(val), "x-") == ""
		return allZero || allX
	}

	err := filepath.WalkDir("adapters", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		base := filepath.Base(path)
		isFixture := strings.Contains(filepath.ToSlash(path), "/fixtures/") && strings.HasSuffix(base, ".json")
		if base != "adapter.yaml" && !isFixture {
			return nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		text := string(raw)
		for _, m := range reParam.FindAllStringSubmatch(text, -1) {
			if !isPlaceholder(m[2]) {
				t.Errorf("%s contains possible literal credential %s=%s", path, m[1], m[2][:min(6, len(m[2]))]+"...")
			}
		}
		for _, m := range reHexKey.FindAllStringSubmatch(text, -1) {
			if !isPlaceholder(m[1]) {
				t.Errorf("%s contains possible literal hex key=%s", path, m[1][:min(6, len(m[1]))]+"...")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk adapters: %v", err)
	}
}
