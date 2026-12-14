package hubstore

import (
	"strings"
	"testing"
)

// Lowering makes the text longer than the original, so the term's position can lie past its end.
func TestHitSnippetWithLengthChangingText(t *testing.T) {
	for _, odd := range []string{"\xff", "\u0130", "\u212a"} {
		buildHitSnippet(strings.Repeat(odd, 400)+" needle", []string{"needle"})
	}
	if got := buildHitSnippet(strings.Repeat("слово ", 80)+"ВЕЛОСИПЕД", []string{"велосипед"}); !strings.Contains(got, "ВЕЛОСИПЕД") {
		t.Errorf("term not in snippet: %q", got)
	}
}
