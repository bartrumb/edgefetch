package extract

import (
	"strings"
	"testing"
	"time"
)

// Angular writes this script above the content of every server-rendered page that replays early clicks.
const angularEventScript = `<script type="text/javascript" id="ng-event-dispatch-contract">(()=>{function s(t,n,r){for(let o=0;o<n.length;o++){let e=n[o];(r?t.etc:t.et).push(e),t.c.addEventListener(e,t.h,r)}}window.__jsaction_bootstrap=s;})();</script>`

func TestScriptTextDoesNotHideThePage(t *testing.T) {
	const prose = "<h1>Find your career</h1><p>Search thousands of government jobs and apply in minutes.</p>"
	for name, page := range map[string]string{
		"less-than in a script":     "<html><body>" + angularEventScript + "<main>" + prose + "</main></body></html>",
		"less-than in a style":      "<html><body><style>.a::after{content:'x<n'}</style><main>" + prose + "</main></body></html>",
		"script tag in a script":    `<html><body><script>var a="<script>";</script><main>` + prose + "</main></body></html>",
		"less-than in a head block": "<html><head>" + angularEventScript + "</head><body><main>" + prose + "</main></body></html>",
	} {
		for _, only := range []bool{true, false} {
			got := ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: "https://jobs.example.org/", OnlyMainContent: only}).Markdown
			if !strings.Contains(got, "Search thousands of government jobs") || strings.Contains(got, "jsaction") || strings.Contains(got, "content:") {
				t.Errorf("%s (main only %v): %q", name, only, got)
			}
		}
	}
}

func TestManyUnclosedScriptsStayLinear(t *testing.T) {
	page := "<p>Text before.</p>" + strings.Repeat("<script>a", 120_000)
	start := time.Now()
	got := stripHTMLTagsLinearFullDocGo(page, []string{"nav", "select", "div"}, "", len(page))
	scanHTMLTagsLinearFullDocGo(page, func(scannedTagFullDocGo) bool { return true }, len(page), false)
	if d := time.Since(start); d > 3*time.Second || !strings.Contains(got, "Text before.") {
		t.Fatalf("took %s, output %.40q", d, got)
	}
}

func TestPagerArticleIsNotThePage(t *testing.T) {
	var jobs strings.Builder
	for range 12 {
		jobs.WriteString(`<div class="card-job"><h5><a href="/Home/JobPosting/2245008">American Sign Language Teacher</a></h5><p>Example Unified School District, posted today, full time, salary by schedule</p></div>`)
	}
	pager := `<article><div><span>Showing 6659 Records, Page 1 of 666</span> Displaying <select><option>10</option><option>25</option><option>50</option></select> rows per page.<ul><li>1</li><li>2</li><li>3</li><li>666</li></ul></div></article>`
	opts := FullExtractOptions{BaseURL: "https://www.example.org/jobs", OnlyMainContent: true}
	if got := ExtractHTMLDocumentFull("<html><body><div>"+jobs.String()+"</div>"+pager+"</body></html>", opts).Markdown; !strings.Contains(got, "American Sign Language Teacher") {
		t.Errorf("the pager stood for the page: %q", got)
	}
	brief := `<article><h1>Road closed</h1><p>The bridge on Main Street is closed until Friday while crews repair the deck.</p><button>Share</button></article>`
	if got := ExtractHTMLDocumentFull("<html><body><div>"+jobs.String()+"</div>"+brief+"</body></html>", opts).Markdown; strings.Contains(got, "American Sign Language Teacher") {
		t.Errorf("a short article lost its focus: %q", got)
	}
}
