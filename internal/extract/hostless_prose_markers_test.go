package extract

import (
	"encoding/json"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"testing"
)

// proseMarkersAllowed lists extractors that may read an ordinary article because of one of their marker words, with the
// reason. Keep it short: a marker belongs in the page's markup (`regexExtract.source: markup`), not in its text.
var proseMarkersAllowed = map[string]string{
	"gorgias-reamaze": "its gate is still in Go and is being replaced by a spec",
}

const proseArticleURL = "https://blog.example.com/notes/workshop"

// TestHostlessExtractorsDoNotClaimProse offers an ordinary article to every extractor that runs on all sites. The
// article names, quotes and links to the platforms those extractors look for, which must not make it one of their pages.
//
// The words come from the compiled manifests (the markers of each spec's gates), so a new extractor is covered as soon
// as it is added. A word is tried on every extractor, not only its own.
func TestHostlessExtractorsDoNotClaimProse(t *testing.T) {
	if got := claimProseArticle(proseArticle("the weather")); got != "" {
		t.Fatalf("the article without any marker is claimed by %s", got)
	}
	owners := map[string][]string{}
	var ids []string
	for _, a := range loadRegistry().universal {
		var all []string
		for _, hr := range a.HTMLRoutes {
			if hr.DSLV2 != nil {
				all = append(all, proseMarkerWords(t, hr.DSLV2.Spec())...)
			}
		}
		slices.Sort(all)
		all = slices.Compact(all)
		if len(all) > 0 {
			ids = append(ids, a.ID)
		}
		for _, w := range all {
			owners[w] = append(owners[w], a.ID)
		}
	}
	if len(ids) < 80 || len(owners) < 300 {
		t.Fatalf("found only %d words in %d extractors; the manifests changed shape", len(owners), len(ids))
	}
	// One page per extractor holds all of its words, for gates that ask for two.
	pages := map[string][]string{}
	for w, ow := range owners {
		pages[w] = []string{w}
		for _, id := range ow {
			pages["all markers of "+id] = append(pages["all markers of "+id], w)
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for name, words := range pages {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			slices.Sort(words)
			if got := claimProseArticle(proseArticle(words...)); got != "" && proseMarkersAllowed[got] == "" {
				t.Errorf("%s claims an ordinary article that mentions %q (marker of %v)", got, name, owners[name])
			}
		})
	}
	wg.Wait()
}

// TestHostlessExtractorsDoNotClaimSlugs links the article to pages of its own site whose address has an ordinary word, a
// person's name or a platform's name in it.
func TestHostlessExtractorsDoNotClaimSlugs(t *testing.T) {
	var links strings.Builder
	for _, slug := range strings.Fields(`/tags/blackboard /notes/a-blackboard-for-the-workshop /tags/bullhorn /notes/the-paradox-of-choice /careers
		/author/olivia-smith /author/olivia /notes/bolivia-by-bike /athletics-calendar /tags/finalsite /notes/vfsresource.html
		/tags/revize /notes/opencities-and-bikes /tags/coursedog /tags/edlio /tags/acalog /tags/instructure /tags/brightspot
		/tags/lemmy /tags/peertube /tags/hubspot /tags/medusa /tags/junar /tags/prowly /tags/prezly /tags/prnewswire
		/tags/memberclicks /tags/yourmembership /tags/crelate /tags/symplr /tags/apptegy /tags/schoolwires /notes/price-transparency`) {
		links.WriteString(`<p><a href="` + slug + `">An older note</a> tells how it began.</p>`)
	}
	page := strings.Replace(proseArticle("the weather"), "<h2>Part two</h2>", links.String()+"<h2>Part two</h2>", 1)
	if got := claimProseArticle(page); got != "" {
		t.Errorf("%s claims an ordinary article because of a link on its own site", got)
	}
}

func claimProseArticle(page string) string {
	return ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: proseArticleURL, OnlyMainContent: true}).ExtractorID
}

// proseArticle is a blog post that has each word in a sentence, in a code sample, as a link to the vendor's site and in
// the texts that repeat the article: the title, the description, an image's alt text and the JSON-LD.
func proseArticle(words ...string) string {
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	var text, meta strings.Builder
	for _, w := range words {
		e := escape.Replace(w)
		host := strings.Trim(reNotHostChar.ReplaceAllString(strings.ToLower(w), "-"), "-.")
		if !strings.Contains(host, ".") {
			host += ".com"
		}
		text.WriteString(`<p>While testing the bike we talked about ` + e + ` and moved on to the next job on the list.</p>` +
			`<p>Their <a href="https://www.` + host + `/about">own site</a> and <a href="https://` + host + `">the old one</a> say more.</p>` +
			`<img src="https://` + host + `/photos/bench.jpg" alt="` + strings.ReplaceAll(e, `"`, "&quot;") + ` on the bench">` +
			`<pre><code>` + e + `</code></pre>`)
		meta.WriteString(" " + e)
	}
	attr := strings.ReplaceAll(meta.String(), `"`, "&quot;")
	ld, _ := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "BlogPosting", "headline": "Notes from the workshop" + meta.String(),
		"author": map[string]any{"@type": "Person", "name": "Sam Example"}, "datePublished": "2026-05-04",
	})
	return `<!doctype html><html lang="en"><head><title>Notes from the workshop` + meta.String() + ` | Example Blog</title>` +
		`<meta name="description" content="Plain notes about repairs` + attr + `"><meta property="og:title" content="Notes from the workshop` + attr + `">` +
		`<link rel="canonical" href="` + proseArticleURL + `"><script type="application/ld+json">` + string(ld) + `</script></head>` +
		`<body class="post"><header><nav><a href="/">Home</a> <a href="/notes">Notes</a></nav></header>` +
		`<main><article><h1>Notes from the workshop</h1><p class="byline">By Sam Example, <time datetime="2026-05-04">4 May 2026</time></p>` +
		`<h2>Part one</h2><ul><li>First the wheels are trued by hand.</li><li>Then the cables are replaced.</li></ul>` + text.String() +
		`<h2>Part two</h2><p>Everything was cleaned and put back together before lunch.</p>` +
		`<table><tr><th>Part</th><th>Torque</th></tr><tr><td>Stem bolt</td><td>5 Nm</td></tr></table></article></main></body></html>`
}

var reNotHostChar = regexp.MustCompile(`[^a-z0-9.-]+`)

// proseMarkerWords returns the words a spec's gates look for in a page: the branches of its regexExtract patterns and the
// needles of requireAnyProbe and probeContains.
func proseMarkerWords(t *testing.T, spec any) []string {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	var words []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for key, e := range x {
				switch key {
				case "regexExtract":
					pattern, _ := e.(map[string]any)["pattern"].(string)
					if re, err := syntax.Parse(pattern, syntax.Perl); err == nil {
						words = append(words, proseMarkerExamples(re)...)
					}
				case "requireAnyProbe", "probeContains":
					for _, needle := range e.([]any) {
						words = append(words, needle.(string))
					}
				default:
					walk(e)
				}
			}
		}
	}
	walk(tree)
	return slices.DeleteFunc(words, func(w string) bool { return len(strings.TrimSpace(w)) < 3 || len(w) > 120 })
}

// proseMarkerExamples returns one example text per branch of a pattern, up to 64.
func proseMarkerExamples(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpLiteral:
		s := string(re.Rune)
		if re.Flags&syntax.FoldCase != 0 {
			s = strings.ToLower(s)
		}
		return []string{s}
	case syntax.OpCharClass:
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for r := max(re.Rune[i], '!'); r <= min(re.Rune[i+1], '~'); r++ {
				return []string{string(r)}
			}
		}
		return []string{" "}
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return []string{"x"}
	case syntax.OpCapture, syntax.OpPlus:
		return proseMarkerExamples(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return proseMarkerExamples(re.Sub[0])
		}
	case syntax.OpAlternate:
		var out []string
		for _, sub := range re.Sub {
			out = append(out, proseMarkerExamples(sub)...)
		}
		return out[:min(len(out), 64)]
	case syntax.OpConcat:
		out := []string{""}
		for _, sub := range re.Sub {
			var next []string
			for _, head := range out {
				for _, tail := range proseMarkerExamples(sub) {
					next = append(next, head+tail)
				}
			}
			out = next[:min(len(next), 64)]
		}
		return out
	}
	return []string{""}
}
