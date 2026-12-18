package extract

import (
	"maps"
	"strings"
	"testing"
)

func TestFilterSafeResponseHeaders(t *testing.T) {
	got := FilterSafeResponseHeaders(map[string]string{
		"X-Powered-By": "Next.js", "x-shopify-stage": "prod", "server": strings.Repeat("x", 600),
		"set-cookie": "secret=1", "authorization": "Bearer leak", "x-wp-total": "12", "via": "  ",
	})
	want := map[string]string{"x-powered-by": "Next.js", "x-shopify-stage": "prod", "server": strings.Repeat("x", 512)}
	if !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
	if got := FilterSafeResponseHeaders(map[string]string{"set-cookie": "a=b"}); got != nil {
		t.Errorf("%v", got)
	}
}
