package hub

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The Cloudflare hub stores the Markdown a node returns under its own version number.
func TestPipelineVersionIsTheHubs(t *testing.T) {
	src, err := os.ReadFile("../../hub/src/storage.ts")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("export const SCRAPE_PIPELINE_VERSION = %d;", scrapePipelineVersion); !strings.Contains(string(src), want) {
		t.Errorf("hub/src/storage.ts does not have %q", want)
	}
}
