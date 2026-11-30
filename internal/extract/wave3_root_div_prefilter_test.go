package extract

import (
	"strings"
	"testing"
	"time"
)

// The literal pre-check in wave3HasEmptyRootDivShell must never change the regex's answer: it only skips text that
// cannot match. It also keeps hostile pages (thousands of unterminated `<div` starts) from running the regex at all.
func TestWave3EmptyRootDivPrefilterKeepsRegexResult(t *testing.T) {
	cases := []struct {
		html string
		main bool
		want bool
	}{
		{`<html><body><div id="root"></div></body></html>`, false, true},
		{`<html><body><DIV ID='APP' class="x">  </DIV></body></html>`, false, true},
		{`<html><body><div class="shell" id="__next"></div></body></html>`, false, true},
		{`<html><body><div id="react-root"></div></body></html>`, false, true},
		{`<html><body><div id="main-content"></div></body></html>`, false, false},
		{`<html><body><div id="main-content"></div></body></html>`, true, true},
		{`<html><body><div id="root"><p>real content</p></div></body></html>`, false, false},
		{`<html><body><div id="rootx"></div></body></html>`, false, false},
		{`<html><body><div class="x" ` + strings.Repeat(`<div class="x" `, 6500) + `</body></html>`, true, false},
	}
	for i, c := range cases {
		probe := asciiLowerExtractString(c.html)
		got := wave3HasEmptyRootDivShell(c.html, probe, c.main)
		rx := wave3RxEmptyRootDiv
		if c.main {
			rx = wave3RxEmptyRootDivMain
		}
		if want := rx.MatchString(probe); got != want || got != c.want {
			t.Errorf("case %d: shell=%v regex=%v want=%v", i, got, want, c.want)
		}
	}
}

// A tag with thousands of balanced quoted values before a distant '>' used to rescan the rest of the document once
// per quote pair (quadratic). It must parse as one tag ending at the first '>' and stay fast.
func TestTryParseTagFullDocLongQuotedTagIsLinear(t *testing.T) {
	src := `<div class="x" ` + strings.Repeat(`<div class="x" `, 20000) + `data-a='1' >tail`
	var dead scannerDeadStateFullDocGo
	start := time.Now()
	tag, ok := tryParseTagAtFullDocGo(src, 0, &dead, false)
	elapsed := time.Since(start)
	if !ok || tag.end != strings.Index(src, ">")+1 || tag.tagNameLower != "div" {
		t.Fatalf("ok=%v end=%d want end=%d name=%q", ok, tag.end, strings.Index(src, ">")+1, tag.tagNameLower)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("parsing one 300 KB tag took %v; the scan should be linear", elapsed)
	}
	// A '>' inside a quoted value does not end the tag.
	q := `<a title="x>y" href='/p'>link`
	tag, ok = tryParseTagAtFullDocGo(q, 0, &dead, false)
	if !ok || tag.rawTag != `<a title="x>y" href='/p'>` {
		t.Fatalf("quoted '>' handling changed: ok=%v raw=%q", ok, tag.rawTag)
	}
}

// Many short tags without quotes, followed by a single quote far away: each tag must cost only its own length (the
// quote search is bounded by the tag's '>'), so scanning the whole document stays linear.
func TestScanManyShortTagsBeforeDistantQuoteIsLinear(t *testing.T) {
	src := strings.Repeat(`<img src=x onerror=alert(1)>`, 20000) + `<p title="far">end</p>`
	count := 0
	start := time.Now()
	scanHTMLTagsLinearFullDocGo(src, func(scannedTagFullDocGo) bool { count++; return true }, len(src)+1, false)
	elapsed := time.Since(start)
	if count != 20002 {
		t.Fatalf("parsed %d tags, want 20002", count)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("scanning 20,000 short tags took %v; each tag should cost only its own length", elapsed)
	}
}
