package sitemap

import (
	"reflect"
	"strings"
	"testing"
)

func all(xml string) []string {
	var out []string
	Locs(xml, func(raw string, _ int) bool { out = append(out, raw); return true })
	return out
}

func TestLocs(t *testing.T) {
	for name, tc := range map[string]struct {
		xml  string
		want []string
	}{
		"plain":            {"<urlset><url><loc>https://a.test/1</loc></url><url><LOC > https://a.test/2 </LOC ></url></urlset>", []string{"https://a.test/1", "https://a.test/2"}},
		"entity and CDATA": {"<loc><![CDATA[https://a.test/?x=1&amp;y=2]]></loc>", []string{"https://a.test/?x=1&y=2"}},
		"unclosed CDATA":   {"<loc><![CDATA[https://a.test/</loc>", []string{"https://a.test/"}},
		"other tags":       {"<location>x</location><loc/><loc>https://a.test/</loc>", []string{"https://a.test/"}},
		"unclosed loc":     {"<loc>" + strings.Repeat("x", 2100) + "<loc>https://a.test/</loc>", []string{"https://a.test/"}},
		"too long":         {"<loc>" + strings.Repeat("x", 9000) + "</loc><loc>https://a.test/</loc>", []string{"https://a.test/"}},
		"cut off":          {"<loc>https://a.test/</loc><loc>https://a.te", []string{"https://a.test/"}},
		"empty":            {"", nil},
	} {
		if got := all(tc.xml); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %.200q, want %q", name, got, tc.want)
		}
	}
}

func TestLocsStopsAndResumes(t *testing.T) {
	xml := "<loc>a</loc><loc>b</loc><loc>c</loc>"
	stop := 0
	Locs(xml, func(_ string, end int) bool { stop = end; return false })
	if got := all(xml[stop:]); !reflect.DeepEqual(got, []string{"b", "c"}) {
		t.Fatalf("after the first address: %q", got)
	}
}

func TestIsIndex(t *testing.T) {
	if !IsIndex("<?xml?>< SitemapIndex xmlns=''>") || IsIndex("<urlset>") || IsIndex(strings.Repeat(" ", 5000)+"<sitemapindex>") {
		t.Fatal("IsIndex must look for the tag in the first 4096 bytes only")
	}
}
