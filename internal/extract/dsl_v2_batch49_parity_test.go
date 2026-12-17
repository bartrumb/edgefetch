package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"maps"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// b49Seed is one page of a job board. Text between § marks in head and body is a slot the tests vary.
type b49Seed struct {
	ld, head, body, path string
	next                 string // page-state JSON
	state                string // the script that carries next as "%s"; "" is __NEXT_DATA__
	literal              bool   // next is a JavaScript literal
}

type b49Mode struct {
	mode, adapterDir, host string
	seeds                  []b49Seed
}

func (s b49Seed) page() string {
	if s.next != "" {
		state := s.state
		if state == "" {
			state = `<script id="__NEXT_DATA__" type="application/json">%s</script>`
		}
		s.body += strings.Replace(state, "%s", s.next, 1)
	}
	return b47Seed{ld: s.ld, head: s.head, body: s.body}.page(s.ld)
}

const (
	b49Posting = `{"@context":"https://schema.org","@type":"JobPosting","title":"Registered Nurse","name":"Nurse name","datePosted":"2026-03-04T10:00:00Z","validThrough":"4/5/2026","employmentType":"FULL_TIME","jobLocationType":"TELECOMMUTE","url":"https://jobs.example.org/jobs/77","hiringOrganization":{"@type":"Organization","name":"City of Example"},"jobLocation":{"@type":"Place","name":"Main office","address":{"@type":"PostalAddress","addressLocality":"Austin","addressRegion":"TX","addressCountry":"US"}},"baseSalary":{"@type":"MonetaryAmount","currency":"USD","minValue":1,"value":{"@type":"QuantitativeValue","minValue":50000,"maxValue":75000.5,"value":60000,"unitText":"YEAR"}},"description":"&lt;p&gt;Care for patients.&lt;/p&gt;&lt;ul&gt;&lt;li&gt;Day shift&lt;/li&gt;&lt;li&gt;Benefits &amp;amp; leave&lt;/li&gt;&lt;/ul&gt;"}`
	b49Second  = `{"@type":["JobPosting"],"title":"Clerk II","datePosted":"March 4, 2026","employmentType":["PART_TIME","CONTRACTOR"],"url":"/jobs/78","hiringOrganization":"Example District","jobLocation":["Remote",{"addressLocality":"Dallas","addressRegion":"TX"}],"description":"<h2>About</h2>Plain<br>text<script>x()</script><p>End</p>"}`
	b49Desc    = `<h2>About the role</h2><p>§You will look after the day to day work of a small team.§</p><ul><li>§First duty§</li><li>Second duty</li></ul><p><a href="/apply">Apply</a></p>`
)

var b49Head = `<title>§Open roles at Example | Example Careers§</title><meta name="generator" content="§site§">`

// b49Cards renders n job cards; class and the inner markup differ per board.
func b49Cards(n int, format string) string {
	var sb strings.Builder
	sb.WriteString("<h1>§Openings§</h1><div>")
	for i := range n {
		num := strconv.Itoa(i)
		card := strings.ReplaceAll(format, "{n}", num)
		if i > 1 {
			card = strings.ReplaceAll(card, "§", "")
		}
		sb.WriteString(card)
	}
	return sb.String() + "</div>"
}

func b49Seeds(token, card string, more ...b49Seed) []b49Seed {
	many := make([]string, 30)
	for i := range many {
		many[i] = strings.ReplaceAll(strings.ReplaceAll(b49Posting, "Registered Nurse", "Nurse "+strconv.Itoa(i)), "/jobs/77", "/jobs/"+strconv.Itoa(i))
	}
	mark := "<!-- " + token + " -->"
	seeds := []b49Seed{
		{b49Posting, b49Head, mark + "<h1>§Registered Nurse§</h1>", "/jobs/77", "", "", false},
		{b49Second, b49Head, mark + "<h1>§Clerk§</h1>", "/jobs/78", "", "", false},
		{`[` + b49Posting + `,` + b49Second + `]`, b49Head, mark + "<h1>§Openings§</h1>", "/jobs", "", "", false},
		{`{"@context":"https://schema.org","@type":"ItemList","itemListElement":[{"@type":"ListItem","position":1,"item":` + b49Posting + `},{"@type":"ListItem","item":` + b49Second + `}]}`, b49Head, mark, "/jobs", "", "", false},
		{`{"@graph":[` + strings.Join(many, ",") + `]}`, b49Head, mark, "/jobs", "", "", false},
		{"", b49Head, mark + b49Cards(3, card), "/jobs", "", "", false},
		{"", b49Head, mark + b49Cards(32, card), "/jobs", "", "", false},
		{"", b49Head, mark + `<h1>§Payroll Manager§</h1><div class="job-description">` + b49Desc + `</div>`, "/jobs/9", "", "", false},
		{"", b49Head, mark + `<h1>§Payroll Manager§</h1><main>` + b49Desc + `</main>`, "/careers/9", "", "", false},
	}
	return append(seeds, more...)
}

const b49Next = `{"props":{"pageProps":{"jobBoard":{"jobs":[{"title":"Crew Member","company":"Burger Shop","location":"Austin, TX","employmentType":"Full time","datePosted":"2026-03-04","url":"/jobs/1"},{"job_title":"Shift Lead","organization_name":"Burger Shop","location_name":"Dallas","employment_type":"Part time","posted_at":"2026-03-05T08:00:00Z","apply_url":"https://jobs.example.org/jobs/2"},{"name":"Cook","department":"Kitchen","city":"Waco","contract_details":"Temp","created_at":"2026-03-06","job_url":"/jobs/3"}]}}}}`

// b49Wrap now and then writes a JSON-LD block the way odd sites do.
func b49Wrap(kind int, page string) string {
	const open = `<script type="application/ld+json">`
	i := strings.Index(page, open)
	if i < 0 {
		return page
	}
	j := i + strings.Index(page[i:], "</script>")
	head, ld, tail := page[:i], page[i+len(open):j], page[j:]
	switch kind {
	case 0:
		ld = stdhtml.EscapeString(ld)
	case 1:
		ld = "/*<![CDATA[*/" + ld + "/*]]>*/"
	case 2:
		ld = "<!--" + ld + "-->"
	case 3:
		ld = strings.ReplaceAll(ld, `"JobPosting"`, `"https://schema.org/JobPosting"`)
	case 4:
		ld = strings.ReplaceAll(strings.ReplaceAll(ld, `"title"`, `"Title"`), `"jobLocation"`, `"JobLocation"`)
	case 5:
		ld = ld[:len(ld)/2]
	case 6:
		return head + open + `{"@type":"BreadcrumbList","name":"x"}</script>` + open + ld + tail + open + b49Posting + "</script>"
	case 7:
		ld = ld[:len(ld)-1] + "," + ld[len(ld)-1:]
	}
	return head + open + ld + tail
}

var b49Modes = []b49Mode{
	{"smb_ats_full_html", "jobs/smb-ats-full", "https://acme.homerun.co", b49Seeds("board", `<div class="job-opening"><a href="/jobs/{n}">§Engineer {n}§</a><span class="location">§Austin§</span></div>`,
		b49Seed{"", b49Head, `<table><tr class="jobRow"><td><a href="https://jobs.example.org/a b">§Analyst§</a></td><td class="job-location">§Remote§</td></tr><tr class="jobRow"><td>No link</td></tr></table>`, "/", "", "", false})},
	{"edu_job_boards_html", "jobs/edu-job-boards", "https://jobs.chronicle.com", b49Seeds("board", `<div class="job-card"><h3><a href="/job/{n}">§Teacher {n}§</a></h3><span class="employer">§Example ISD§</span><span class="location">§Austin§</span></div>`,
		b49Seed{"", b49Head, `<ul><li class="lister__item"><h3>§Dean of Students§</h3><a class="lister__view-details" href="/job/2">§View details§</a><ul><li class="lister__meta-item--location">§Boston§</li><li class="lister__meta-item--recruiter">§Example College§</li></ul></li><li class="job-row"><%- item.title %><a href="/x">Template</a></li></ul>`, "/jobs/", "", "", false},
		b49Seed{"", b49Head, `<h1>§Lecturer§</h1><div class="mds-prose">` + b49Desc + `</div><main>§Other§</main>`, "/job/5/", "", "", false})},
	{"healthcare_careers_html", "jobs/healthcare-careers", "https://pm.healthcaresource.com", b49Seeds("healthcaresource", `<div class="job-listing"><h2>§Surgeon {n}§</h2><a href="/cs/{n}">§Surgeon {n}§</a><span class="location">§Detroit§</span></div>`,
		b49Seed{"", b49Head, `<div id="jobTitle">§Physician Assistant§</div><div id="jobDescription">` + b49Desc + `</div>`, "/cs/x#/job/5", "", "", false})},
	{"neogov_html", "jobs/neogov", "https://www.governmentjobs.com", b49Seeds("neogov", `<ul><li class="list-item"><h3><a href="/careers/x/jobs/{n}">§Planner {n}§</a></h3><span class="location">§Austin§</span><span class="department">§Parks§</span></li></ul>`,
		b49Seed{"", b49Head, `neogov<table><tr class="job-item"><td><a href="/careers/x/jobs/1">§Officer§</a></td><td class="agency">§Police§</td></tr></table><div class="job-listing"><h2>§Jobs§</h2></div>`, "/careers/x", "", "", false},
		b49Seed{"", b49Head, `neogov<h1>§Deputy Clerk§</h1><div id="job-description">` + b49Desc + `</div><div data-job-id="1"><a href="/a">§Other role§</a></div>`, "/careers/x/jobs/1", "", "", false},
		b49Seed{"", b49Head, `neogov<h1>§Deputy Clerk§</h1><div id="job-description">` + b49Desc + `</div><div data-job-id="1"><a href="/a">§Other role§</a></div>`, "/jobs/1", "", "", false})},
	{"paradox_olivia_html", "jobs/paradox-olivia", "https://jobs.mchire.com", b49Seeds("paradox.ai", `<div class="job-card"><h3>§Crew {n}§</h3><a href="/jobs/{n}">§Crew {n}§</a><span class="location">§Austin§</span></div>`,
		b49Seed{"", b49Head, "<!-- paradox.ai -->", "/jobs", b49Next, "", false})},
	{"staffing_ats_pack_html", "jobs/staffing-ats-pack", "https://jobs.crelate.com", b49Seeds("crelate.com", `<div class="portal-job"><h3>§Welder {n}§</h3><a href="/portal/x/job/{n}">§Welder {n}§</a><span class="location">§Austin§</span></div>`,
		b49Seed{"", b49Head, "<!-- crelate.com -->", "/portal/x", b49Next, "", false},
		b49Seed{"", b49Head, `<!-- jobdiva.com --><table id="openjobs"><tr><td><a href="/j/1">§Nurse§</a></td><td class="job-location">§Reno§</td></tr></table>`, "/portal/x", "", "", false})},
	{"bullhorn_portal_html", "jobs/bullhorn-career-portal", "https://portal.bullhornstaffing.com", b49Seeds("bullhorn-career", `<div class="job-card"><h3>§Recruiter {n}§</h3><a href="/jobs/{n}">§Recruiter {n}§</a><span class="location">§Austin§</span></div>`)},
}

func (m b49Mode) compare(t *testing.T, label, page, path string) bool {
	t.Helper()
	return m.comparePages(t, label, b49Intended(page), page, path)
}

// comparePages runs the frozen Go on legacyPage and the spec on page.
func (m b49Mode) comparePages(t *testing.T, label, legacyPage, page, path string) bool {
	t.Helper()
	page, pageURL := b47Unmark(page), m.host+path
	b49PlainText = true
	want := b49LinkTitle.Replace(b46Result(b49Legacy(m.mode, b47Unmark(legacyPage), pageURL)))
	b49PlainText = false
	got := b49LinkTitle.Replace(b46Result(runExternalHTMLModeForTest(m.mode, page, pageURL)))
	if slices.Contains(b49M4Modes, m.mode) {
		want = b49PostedSpace.ReplaceAllString(b49M4Cells.Replace(want), `$1"`)
		got = b49M4Cells.Replace(got)
		w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
		for i := range w { // the Go cut a long linked cell inside its link, which left no link
			if i < len(g) && b49CutLink.MatchString(w[i]) {
				_, w[i], _ = strings.Cut(w[i], "… |")
				_, after, whole := strings.Cut(g[i], ") |")
				if !whole { // a label with a link of its own is not a link cell
					_, after, _ = strings.Cut(g[i], "… |")
				}
				g[i] = after
			}
		}
		want, got = b49CutCell.ReplaceAllString(strings.Join(w, "\n"), "$1… |"), b49CutCell.ReplaceAllString(strings.Join(g, "\n"), "$1… |")
	}
	if got == "" && strings.Index(page, "<h1") >= 65536 {
		return false // the Go looked for a "not found" heading in the first 64 KiB only, so it listed jobs of a long error page
	}
	if want != got {
		if len(page) > 3000 {
			page = page[:1500] + " ... " + page[len(page)-1500:]
		}
		t.Errorf("%s %s (%s): output differs\n%s\n--- page\n%s", m.mode, label, pageURL, b46Diff(want, got), page)
	}
	return want != ""
}

// b49Intended rewrites a page so that the frozen Go gives the output the specs intend where the two differ on purpose:
// a link with a space or brackets is percent-encoded instead of dropped, and "&lt;" in a description stays text instead
// of starting a tag that swallows the rest. b49LinkTitle hides the bracket escaping in a listing's H1.
func b49Intended(page string) string {
	page = b49URLField.ReplaceAllStringFunc(page, func(s string) string {
		return strings.NewReplacer("https://example.com\"", "https://example.com/\"", "https://Example.COM/a (1).pdf", "https://example.com/a%20%281%29.pdf", "/a b\"", "/a%20b\"",
			"//cdn.example.org/x[1].zip", "//cdn.example.org/x%5B1%5D.zip").Replace(s)
	})
	return b49Description.ReplaceAllStringFunc(page, func(s string) string { return strings.ReplaceAll(s, `\u0026lt;3`, "‹3") })
}

var (
	b49URLField = regexp.MustCompile(`(?:"(?i:(?:(?:apply|job)_?)?url)":|href=)"[^"]*"`)
	// b49M4Cells hides the Go's double escaping of "|" in a cell, which split the row, and the escaped "(" after a label.
	b49M4Cells     = strings.NewReplacer(`\\\\|`, `\\|`, `\\]\\(https://example.org/x)`, `\\](https://example.org/x)`, `# x\\\\[y\\\\]`, `# x\\[y\\]`)
	b49CutLink     = regexp.MustCompile(`^\| \[.*\]\([^ )]*… \|`)
	b49CutCell     = regexp.MustCompile(`(\| .{100})[^…]*… \|`) // escaping moves the cut of a long cell by a few characters
	b49PostedSpace = regexp.MustCompile(`("postedAt": "[^"]*?) +"`)
	b49Description = regexp.MustCompile(`"description":"[^"]*"`)
	b49LinkTitle   = strings.NewReplacer(`# \\[label\\]\\(https://example.org/x)`, "# [label](https://example.org/x)", `\u0026lt;3`, "‹3")
)

func b49Legacy(mode, page, pageURL string) *DeclarativePostFetchResult {
	run, ok := map[string]func(*htmlExtractContextDeclHTML, string) *DeclarativePostFetchResult{
		"ukg_pro_html": b49RunUkgProHTMLExtractorDeclHTML, "paylocity_html": b49RunPaylocityHTMLExtractorDeclHTML, "dover_html": b49RunDoverHTMLExtractorDeclHTML,
	}[mode]
	if !ok {
		return b49LegacyWave3Run(mode, page, pageURL, "")
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	return run(&htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: strings.ToLower(u.Hostname()), path: u.Path, parts: splitNonEmptyEscapedSegments(u.Path), rawHTML: page}, "ukg-paylocity-dover")
}

// b49M4Modes are the boards that share the ukg-paylocity-dover adapter, in the order of its HTML routes.
var b49M4Modes = []string{"ukg_pro_html", "paylocity_html", "dover_html"}

func runExternalHTMLModeForTest(mode, page, pageURL string) *DeclarativePostFetchResult {
	if i := slices.Index(b49M4Modes, mode); i >= 0 {
		return dispatchLegacyHTMLModeToDSLV2Route("ukg-paylocity-dover", i, page, pageURL, nil, "")
	}
	for _, m := range b49Modes {
		if m.mode == mode {
			return dispatchLegacyHTMLModeToDSLV2(m.adapterDir[strings.LastIndexByte(m.adapterDir, '/')+1:], page, pageURL, nil, "")
		}
	}
	return nil
}

func TestDSLV2Batch49Sweep(t *testing.T) {
	for _, m := range b49Modes {
		t.Run(m.mode, func(t *testing.T) {
			for i, s := range m.seeds {
				m.compare(t, fmt.Sprintf("seed %d", i), s.page(), s.path)
				b47Seed{ld: s.ld, head: s.head, body: s.body}.sweepSlots(func(label, page string) {
					m.compare(t, fmt.Sprintf("seed %d %s", i, label), page, s.path)
				})
				src := s.ld + s.next
				if src == "" || len(src) > 10000 {
					continue
				}
				ld, ok := decodeJSONWithNumbers([]byte(src))
				if !ok && s.next != "" {
					continue // a JavaScript literal
				}
				if !ok {
					t.Fatalf("seed %d is not JSON", i)
				}
				n := 0
				b46SweepLD(ld, func() {
					if n++; n%extractRaceSlowdown != 0 {
						return
					}
					raw, err := json.Marshal(ld)
					if err != nil {
						t.Fatal(err)
					}
					v := s
					if v.ld = string(raw); s.next != "" {
						v.ld, v.next = "", string(raw)
					}
					m.compare(t, fmt.Sprintf("seed %d JSON-LD sweep %d", i, n), v.page(), s.path)
				})
			}
		})
	}
}

// TestDSLV2Batch49Parity compares the specs with the frozen Go on pages whose slots and JSON-LD are varied at random.
// EDGEFETCH_B49_TRIALS raises the number of pages per mode.
func TestDSLV2Batch49Parity(t *testing.T) {
	trials := 3000 / extractRaceSlowdown
	if n, err := strconv.Atoi(os.Getenv("EDGEFETCH_B49_TRIALS")); err == nil && n > 0 {
		trials = n
	}
	for _, m := range b49Modes {
		t.Run(m.mode, func(t *testing.T) {
			rng := rand.New(rand.NewSource(4900))
			cards := 0
			for i := range trials {
				s := m.seeds[i%len(m.seeds)]
				vary := func(src string, escape bool) string {
					p := strings.Split(src, "§")
					for j := 1; j < len(p); j += 2 {
						if rng.Intn(6) == 0 {
							if p[j] = b47Texts[rng.Intn(len(b47Texts))]; escape {
								p[j] = stdhtml.EscapeString(p[j])
							}
						}
					}
					return strings.Join(p, "")
				}
				s.head, s.body = vary(s.head, true), vary(s.body, false)
				if s.ld != "" {
					ld, _ := decodeJSONWithNumbers([]byte(s.ld))
					raw, err := json.Marshal(b46MutateLD(rng, ld, 0))
					if err != nil {
						t.Fatal(err)
					}
					s.ld = string(raw)
				}
				if s.next != "" {
					if s.literal { // vary the JSON it was written from
						s.next = m.seeds[0].next
					}
					next, _ := decodeJSONWithNumbers([]byte(s.next))
					raw, err := json.Marshal(b46MutateLD(rng, next, 0))
					if err != nil {
						t.Fatal(err)
					}
					s.next = string(raw)
				}
				legacy := s
				if s.literal {
					s.next, legacy.next = b49JSLiteral(s.next), b49JSLiteral(b49Intended(s.next))
				}
				page, wrap := s.page(), rng.Intn(14)
				if m.comparePages(t, fmt.Sprintf("trial %d wrap %d", i, wrap), b49Wrap(wrap, b49Intended(legacy.page())), b49Wrap(wrap, page), s.path) {
					cards++
				}
			}
			if cards < trials/4 {
				t.Errorf("only %d of %d pages produced a document; the fuzz is too destructive to prove parity", cards, trials)
			}
			t.Logf("%d of %d pages produced a document", cards, trials)
		})
	}
}

// b49ShellTexts are refusal markers of these boards beyond b47ShellTexts.
var b49ShellTexts = []string{
	"Incapsula incident ID: 1", "Request unsuccessful. Incapsula", "turnstileLoad", "challenges.cloudflare.com/turnstile", "Enable JavaScript and cookies to continue", "Checking your browser before accessing",
	"Organization Portal Disabled", "portal is currently disabled", "errors.badCorpToken", "404.homerun.co", "job board does not exist", "job board is unavailable", "job board is currently disabled",
	"You have encountered a system error", "please verify that you have entered the correct URL", "Vacancy not found", "this job posting is no longer available", "Please enable JavaScript",
}

var b49PageTitles = []string{"Job not found", "Position not found", "Requisition not found", "Vacancy Not Found", "Organization Portal Disabled", "Application Error", "Careers", "Job Search - Basic Search", "Open Positions", "Login", "Trial and Error"}

var b49URLs = []string{
	"https://jobs.example.org/404", "https://jobs.example.org/not-found", "https://jobs.example.org/notfound/x", "https://jobs.example.org/error", "https://jobs.example.org/errors/1", "https://jobs.example.org/maintenance",
	"https://jobs.example.org/Public/DisabledPortal", "https://404.homerun.co/", "https://jobs.example.org/?disabled=1", "https://jobs.example.org/users/sign_in", "https://jobs.example.org/cdn-cgi/x", "https://jobs.example.org/login",
	"https://jobs.example.org/jobs/1", "http://jobs.example.org/jobs/1", "https://careers.symplr.com/jobs/1", "https://www.symplr.com/jobs/1", "https://olivia.paradox.ai/jobs/1", "https://jobs.mchire.com/1", "https://x.bullhornstaffing.com/1",
	"https://jobs.jobdiva.com/1", "https://careers.ceipal.com/1", "https://chicago.taleo.net/careersection/1", "", "not a url", "https://JOBS.Example.org:8443/Jobs/1",
}

var b49Markers = []string{
	"healthcaresource", "healthcaresource.com", "symplr", "symplr.com/", "symplr talent", "hc-careers", "jobrow", `id="jobTitle"`, `id='jobdescription'`, "paradox", "olivia", "olivia.js", "mchire", "paradox.ai", "olivia __next_data__",
	"paradox careers", "paradox healthcaresource.com", "olivia paradox healthcaresource.com", "bullhorn", "bh-career", "oscp", "crelate", "jobdiva", "ceipal", "neogov", "governmentjobs", "schooljobs", "job-listing", "nothing",
}

// TestDSLV2Batch49Shells compares which pages the specs and the frozen Go take: refusal markers, titles, addresses and
// vendor markers on a good page and on an empty one.
func TestDSLV2Batch49Shells(t *testing.T) {
	takes, refuses := map[string][]string{}, map[string][]string{}
	for _, m := range b49Modes {
		if slices.Contains(b49M4Modes, m.mode) {
			continue // page state or nothing: these have no shell rules to compare
		}
		run := func(label, page, pageURL string) {
			page = b47Unmark(page)
			legacy := b49Legacy(m.mode, page, pageURL) != nil
			spec := runExternalHTMLModeForTest(m.mode, page, pageURL) != nil
			if spec && !legacy {
				takes[label] = append(takes[label], strings.TrimSuffix(m.mode, "_html"))
			} else if legacy && !spec {
				refuses[label] = append(refuses[label], strings.TrimSuffix(m.mode, "_html"))
			}
		}
		for i, good := range []b49Seed{m.seeds[0], m.seeds[5], m.seeds[8]} {
			kind := []string{"posting", "cards", "detail"}[i]
			for _, text := range append(slices.Clip(b47ShellTexts), b49ShellTexts...) {
				v := good
				v.body += "<p>" + text + "</p>"
				run(kind+", short page: "+text, v.page(), m.host+v.path)
				v.body += strings.Repeat("<p>Filler text for a long page.</p>\n", 2500)
				run(kind+", long page: "+text, v.page(), m.host+v.path)
				run("empty page: "+text, "<html><head><title>Some page</title></head><body><p>"+text+"</p></body></html>", m.host+v.path)
			}
			for _, title := range append(slices.Clip(b47PageTitles), b49PageTitles...) {
				v := good
				v.head = "<title>" + title + "</title>" + v.head
				run(kind+", title: "+title, v.page(), m.host+v.path)
				v = good
				v.body = "<h1>" + title + "</h1>" + v.body
				run(kind+", heading: "+title, v.page(), m.host+v.path)
			}
			for _, u := range b49URLs {
				run(kind+", url: "+u, good.page(), u)
			}
			for _, marker := range b49Markers {
				v := good
				_, v.body, _ = strings.Cut(v.body, "-->")
				for _, host := range []string{"https://jobs.example.org", m.host} {
					run(kind+", marker on "+host+": "+marker, strings.Replace(v.page(), "<body>", "<body><p "+marker+">"+marker+"</p>", 1), host+v.path)
				}
			}
		}
	}
	list := func(m map[string][]string) string {
		var sb strings.Builder
		for _, k := range slices.Sorted(maps.Keys(m)) {
			fmt.Fprintf(&sb, "\n%s | %s", k, strings.Join(m[k], " "))
		}
		return sb.String() + "\n"
	}
	if got := list(takes); got != b49ShellTakes {
		t.Errorf("pages only the specs take changed:\n%s", got)
	}
	if got := list(refuses); got != b49ShellRefuses {
		t.Errorf("pages only the specs refuse changed:\n%s", got)
	}
}

// b49ShellTakes: a challenge marker beside real postings or a long listing is the page's own widget (as in batch 47).
// The name olivia alone no longer makes a Paradox page, so it does not keep healthcare-careers away either.
const b49ShellTakes = `
cards, long page: <div class="cf-turnstile"></div> | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
cards, long page: challenge-platform | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
cards, marker on https://jobs.example.org: olivia paradox healthcaresource.com | healthcare_careers
detail, long page: <div class="cf-turnstile"></div> | smb_ats_full edu_job_boards healthcare_careers neogov staffing_ats_pack bullhorn_portal
detail, long page: challenge-platform | smb_ats_full edu_job_boards healthcare_careers neogov staffing_ats_pack bullhorn_portal
detail, marker on https://jobs.example.org: olivia paradox healthcaresource.com | healthcare_careers
posting, long page: <div class="cf-turnstile"></div> | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
posting, long page: challenge-platform | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
posting, marker on https://jobs.example.org: olivia paradox healthcaresource.com | healthcare_careers
posting, short page: <div class="cf-turnstile"></div> | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
posting, short page: challenge-platform | smb_ats_full edu_job_boards healthcare_careers neogov paradox_olivia staffing_ats_pack bullhorn_portal
`

// b49ShellRefuses: a page without an address has no base for its links. A vendor's bare name is also an ordinary word
// (bullhorn, paradox, olivia) or a name in an article, so on a customer's own host the specs ask for the vendor's address
// or class prefix in the page's markup.
const b49ShellRefuses = `
cards, marker on https://jobs.example.org: bullhorn | bullhorn_portal
cards, marker on https://jobs.example.org: ceipal | staffing_ats_pack
cards, marker on https://jobs.example.org: crelate | staffing_ats_pack
cards, marker on https://jobs.example.org: jobdiva | staffing_ats_pack
cards, marker on https://jobs.example.org: olivia __next_data__ | paradox_olivia
cards, marker on https://jobs.example.org: olivia paradox healthcaresource.com | paradox_olivia
cards, marker on https://jobs.example.org: oscp | bullhorn_portal
cards, marker on https://jobs.example.org: paradox | paradox_olivia
cards, marker on https://jobs.example.org: paradox careers | paradox_olivia
cards, marker on https://jobs.example.org: paradox healthcaresource.com | paradox_olivia
cards, marker on https://jobs.example.org: symplr talent | healthcare_careers
cards, marker on https://jobs.example.org: symplr.com/ | healthcare_careers
cards, url:  | smb_ats_full edu_job_boards neogov paradox_olivia staffing_ats_pack bullhorn_portal
cards, url: not a url | smb_ats_full edu_job_boards neogov paradox_olivia staffing_ats_pack bullhorn_portal
detail, marker on https://jobs.example.org: bullhorn | bullhorn_portal
detail, marker on https://jobs.example.org: ceipal | staffing_ats_pack
detail, marker on https://jobs.example.org: crelate | staffing_ats_pack
detail, marker on https://jobs.example.org: jobdiva | staffing_ats_pack
detail, marker on https://jobs.example.org: oscp | bullhorn_portal
detail, marker on https://jobs.example.org: symplr talent | healthcare_careers
detail, marker on https://jobs.example.org: symplr.com/ | healthcare_careers
detail, url:  | smb_ats_full edu_job_boards neogov staffing_ats_pack bullhorn_portal
detail, url: not a url | smb_ats_full edu_job_boards neogov staffing_ats_pack bullhorn_portal
posting, marker on https://jobs.example.org: bullhorn | bullhorn_portal
posting, marker on https://jobs.example.org: ceipal | staffing_ats_pack
posting, marker on https://jobs.example.org: crelate | staffing_ats_pack
posting, marker on https://jobs.example.org: jobdiva | staffing_ats_pack
posting, marker on https://jobs.example.org: olivia | paradox_olivia
posting, marker on https://jobs.example.org: olivia __next_data__ | paradox_olivia
posting, marker on https://jobs.example.org: olivia paradox healthcaresource.com | paradox_olivia
posting, marker on https://jobs.example.org: oscp | bullhorn_portal
posting, marker on https://jobs.example.org: paradox | paradox_olivia
posting, marker on https://jobs.example.org: paradox careers | paradox_olivia
posting, marker on https://jobs.example.org: paradox healthcaresource.com | paradox_olivia
posting, marker on https://jobs.example.org: symplr talent | healthcare_careers
posting, marker on https://jobs.example.org: symplr.com/ | healthcare_careers
posting, url:  | smb_ats_full edu_job_boards neogov paradox_olivia staffing_ats_pack bullhorn_portal
posting, url: not a url | smb_ats_full edu_job_boards neogov paradox_olivia staffing_ats_pack bullhorn_portal
`

const (
	b49UKGJobs = `{"opportunities":[{"Id":"a1","Title":"Nurse","Location":"Austin, TX","Compensation":"$50/h","PostedDate":"2026-03-04T10:00:00Z","ApplyUrl":"https://recruiting.ultipro.com/x/JobBoard/1/OpportunityDetail?opportunityId=a1"},{"id":7,"title":"Clerk","location":"Dallas","salary":40000,"postedAt":"2026-03-05","url":"/relative"},{"JobTitle":"Driver","Locations":"Waco"}]}`
	b49PayJobs = `{"Other":1,"Jobs":[{"JobId":123,"Title":"Nurse","LocationName":"Austin","PublishedDate":"2026-03-04T10:00:00","JobUrl":"https://recruiting.paylocity.com/Recruiting/Jobs/Details/123"},{"id":"a b/c","JobTitle":"Clerk","Location":"Dallas","PostedDate":"2026-03-05"},{"jobTitle":"Driver"}]}`
	b49DovJobs = `{"props":{"pageProps":{"company":{"name":"Example Inc","slug":"example"},"jobs":[{"id":"j1","title":"Engineer","location":"Remote","locations":["Remote","Austin",{"name":"Boston"},{"city":"Reno"}],"url":"/apply/example/j1","compensation":"$100k","postedAt":"2026-03-04T10:00:00Z","description":"<p>Build <b>things</b></p>"},{"id":2,"title":"Designer","locations":{"label":"Paris"},"slug":"designer one","compensation_min":1,"compensation_max":2,"compensation_currency":"USD","publishedAt":"2026-03-05"},{"JobTitle":"Lead","locationName":"Rome","applyUrl":"https://app.dover.com/apply/example/3","salary":{"min":5,"maximum":9,"currency":"EUR"}}]}}}`
)

// b49JSLiteral writes JSON the way the UKG and Paylocity pages do: bare keys, single quotes, trailing commas, comments.
func b49JSLiteral(src string) string {
	src = regexp.MustCompile(`"([A-Za-z_]\w*)":`).ReplaceAllString(src, "$1: ")
	src = regexp.MustCompile(`: "([^"'\\]*)"`).ReplaceAllString(src, ": '$1'")
	return strings.ReplaceAll(strings.ReplaceAll(src, "}]", "},]"), "[{", "[ /* rows */ {")
}

func init() {
	ukg := `<script>var a = 1; window.__PRELOADED_STATE__ = %s; window.other = {"opportunities":[]};</script>`
	pay := `<script>window.pageData = %s;</script>`
	b49Modes = append(b49Modes,
		b49Mode{"ukg_pro_html", "jobs/ukg-paylocity-dover", "https://recruiting.ultipro.com", []b49Seed{
			{"", b49Head, "<h1>§Example Careers§</h1>", "/EXA1000/JobBoard/1", b49UKGJobs, ukg, false},
			{"", b49Head, "<p>§No heading§</p>", "/EXA1000/JobBoard/1?q=1", b49JSLiteral(b49UKGJobs), ukg, true},
			{"", b49Head, "", "/EXA1000/JobBoardView/1", b49UKGJobs, ukg, false},
		}},
		b49Mode{"paylocity_html", "jobs/ukg-paylocity-dover", "https://recruiting.paylocity.com", []b49Seed{
			{"", b49Head, "<h1>§Example Careers§</h1>", "/recruiting/jobs/All/1/Example", b49PayJobs, pay, false},
			{"", "", "", "/recruiting/jobs/All/1/Example", b49JSLiteral(b49PayJobs), pay, true},
		}},
		b49Mode{"dover_html", "jobs/ukg-paylocity-dover", "https://app.dover.com", []b49Seed{
			{"", b49Head, "", "/jobs/example", b49DovJobs, "", false},
			{"", b49Head, "", "/jobs/other", strings.Replace(b49DovJobs, `,"slug":"example"`, "", 1), "", false},
			{"", b49Head, "", "/example/?a=1", strings.Replace(b49DovJobs, `"company":{"name":"Example Inc","slug":"example"},`, "", 1), "", false},
		}})
}

// TestDSLV2Batch49Fixtures compares the specs with the frozen Go on every HTML fixture. Fixtures in legacyDefectFixtures
// show a defect of the Go: there the two must differ.
func TestDSLV2Batch49Fixtures(t *testing.T) {
	n := 0
	for _, m := range b49Modes {
		files, err := filepath.Glob(filepath.Join("adapters", filepath.FromSlash(m.adapterDir), "fixtures", "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var fx struct{ Mode, InputURL, MockPayload string }
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatal(err)
			}
			if fx.Mode != "html" || slices.Contains(b49M4Modes, m.mode) && !strings.Contains(fx.InputURL, strings.SplitN(m.host, ".", 2)[1]) {
				continue
			}
			n++
			want := b46Result(b49Legacy(m.mode, fx.MockPayload, fx.InputURL))
			got := b46Result(runExternalHTMLModeForTest(m.mode, fx.MockPayload, fx.InputURL))
			if got == "" {
				t.Errorf("%s %s: no document", m.mode, file)
			}
			if defect := isLegacyDefectFixture(file); (want != got) != defect {
				t.Errorf("%s %s: differs = %v, listed as a legacy defect = %v\n%s", m.mode, file, want != got, defect, b46Diff(want, got))
			} else if defect {
				t.Logf("%s %s\n%s", m.mode, file, b46Diff(want, got))
			}
		}
	}
	if n < 18 {
		t.Errorf("compared %d fixtures, want at least 18", n)
	}
}
