package extract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestFormatReaderUnknownAndNegativeSizes(t *testing.T) {
	var lazy dsl.LazySpec
	if err := json.Unmarshal([]byte(`{"dsl":2,"source":{"kind":"json"},"vars":{"title":{"paths":["title"]}},"emit":{"titleTemplate":"{title}"}}`), &lazy); err != nil {
		t.Fatalf("unmarshal lazy spec: %v", err)
	}
	match := &DeclarativeTwinMatch{
		ID:        "test-json-feed",
		AdapterID: "test-adapter",
		Kind:      classify.KindJSON,
		origURL:   "https://example.com/feed",
		route: DeclarativeRouteSpec{
			DSLV2: &lazy,
		},
	}

	body := `{"title":"Hello Feed"}`
	want, okWant := match.Format(body)
	if !okWant || want == nil {
		t.Fatal("baseline Format failed")
	}

	for _, size := range []int64{-1, -42, 0, int64(len(body))} {
		got, ok := match.FormatReader(strings.NewReader(body), size)
		if !ok || got == nil {
			t.Fatalf("FormatReader(size=%d) failed", size)
		}
		if got.Title != want.Title || got.Markdown != want.Markdown {
			t.Fatalf("FormatReader(size=%d) = (%q, %q), want (%q, %q)", size, got.Title, got.Markdown, want.Title, want.Markdown)
		}
	}
}
