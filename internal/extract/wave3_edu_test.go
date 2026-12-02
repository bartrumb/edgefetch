package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestWave3EduHTMLModesPositiveAndNegative(t *testing.T) {
	// 1. #217 finalsite
	fsHTML := `<!doctype html><html><head><title>Calendar | Greenwich Public Schools</title><meta property="og:site_name" content="Greenwich Public Schools"><link rel="stylesheet" href="https://resources.finalsite.net/css/main.css"></head><body><h1>District Calendar</h1><div class="fsElement fsCalendar"><div class="fsCalendarEvent"><a href="/calendar/event-details/~occur-id/991">Board of Education Regular Meeting</a><span class="fsDate">2026-12-03</span></div></div><div class="fsElement fsResource"><a href="/fs/resource-manager/view/abc-123">2026-27 Academic Calendar PDF</a></div></body></html>`
	fsRes := Wave3EduRunHTML("finalsite_html", fsHTML, "https://www.greenwichschools.org/calendar", "")
	if fsRes == nil || fsRes.ExtractorID != "finalsite" {
		t.Fatalf("finalsite positive failed: %+v", fsRes)
	}
	if !strings.Contains(fsRes.Markdown, "Board of Education Regular Meeting") || !strings.Contains(fsRes.Markdown, "2026-27 Academic Calendar PDF") {
		t.Fatalf("finalsite missing expected content:\n%s", fsRes.Markdown)
	}
	if len(fsRes.Records) < 2 {
		t.Fatalf("finalsite expected >=2 records, got %d", len(fsRes.Records))
	}

	// 2. #218 blackboard-wcm (SchoolMessenger Presence + Blackboard WCM, and strictly excludes Finalsite /fs/)
	bbHTML := `<!doctype html><html><head><title>District Calendar | Beverly Hills Unified</title><meta property="og:site_name" content="Beverly Hills Unified School District"><script type="application/ld+json">{"@context":"https://schema.org","@type":"EducationalOrganization","name":"Beverly Hills Unified School District"}</script></head><body><h1>Upcoming Events</h1><div class="cs-calendar"><div class="news-item"><a href="/media/filter/news/42">Winter Robotics Showcase</a></div></div></body></html>`
	bbRes := Wave3EduRunHTML("blackboard_wcm_html", bbHTML, "https://www.bhusd.org/calendar", "")
	if bbRes == nil || bbRes.ExtractorID != "blackboard-wcm" {
		t.Fatalf("blackboard-wcm positive failed: %+v", bbRes)
	}
	if !strings.Contains(bbRes.Markdown, "Winter Robotics Showcase") || !strings.Contains(bbRes.Markdown, "SchoolMessenger Presence") {
		t.Fatalf("blackboard-wcm missing expected content:\n%s", bbRes.Markdown)
	}
	if collision := Wave3EduRunHTML("blackboard_wcm_html", fsHTML, "https://www.greenwichschools.org/calendar", ""); collision != nil {
		t.Fatalf("blackboard-wcm must exclude Finalsite /fs/ pages, got %+v", collision)
	}

	// 3. #219 edlio-thrillshare (Edlio + Apptegy Thrillshare)
	edlioHTML := `<!doctype html><html><head><title>News | World Compass Academy</title><meta property="og:site_name" content="World Compass Academy"><script src="https://cdn.edliocdn.com/app.js"></script></head><body><h1>School News</h1><div class="news-article"><a href="/apps/news/article/2041">Science Fair Winners Announced</a><p>Congratulations to all middle school finalists.</p></div></body></html>`
	edRes := Wave3EduRunHTML("edlio_thrillshare_html", edlioHTML, "https://www.worldcompassacademy.com/apps/news/", "")
	if edRes == nil || edRes.ExtractorID != "edlio-thrillshare" || !strings.Contains(edRes.Markdown, "Science Fair Winners Announced") {
		t.Fatalf("edlio positive failed: %+v", edRes)
	}
	apptegyHTML := `<!doctype html><html><head><title>News | Windsor C-1</title><script>window.__NUXT__={config:{domain:"thrillshare.com"}};</script><link rel="preconnect" href="https://cmsv2-static-cdn-prod.apptegy.net"></head><body><h1>District Feed</h1><div class="live-feed"><a href="/o/wcmo/news/101">Spring Concert Schedule Released</a></div></body></html>`
	appRes := Wave3EduRunHTML("edlio_thrillshare_html", apptegyHTML, "https://www.windsorc1.com/o/wcmo/news", "")
	if appRes == nil || appRes.ExtractorID != "edlio-thrillshare" || !strings.Contains(appRes.Markdown, "Apptegy Thrillshare") {
		t.Fatalf("apptegy positive failed: %+v", appRes)
	}

	// 4. #220 acalog (course detail + /ajax/ disallowed guard)
	acalogHTML := `<!doctype html><html><head><title>Course: CECS 328 - CSULB</title><script src="https://acalog-clients.s3.amazonaws.com/global/js/acalog.js"></script></head><body><table><tr><td class="block_content"><h1 id="course_preview_title">CECS 328 - Data Structures and Algorithms</h1><p>Credits: 3. Prerequisites: CECS 228. Study of trees, graphs, sorting, and algorithm analysis.</p><a href="/preview_course_nopop.php?catoid=12&coid=8888">CECS 329</a></td></tr></table></body></html>`
	acRes := Wave3EduRunHTML("acalog_html", acalogHTML, "https://csulb.catalog.acalog.com/preview_course_nopop.php?catoid=12&coid=1397", "")
	if acRes == nil || acRes.ExtractorID != "acalog" || !strings.Contains(acRes.Markdown, "CECS 328") || !strings.Contains(acRes.Markdown, "3") {
		t.Fatalf("acalog positive failed: %+v", acRes)
	}
	if ajaxBlocked := Wave3EduRunHTML("acalog_html", acalogHTML, "https://csulb.catalog.acalog.com/ajax/preview_course.php?catoid=12&coid=1397", ""); ajaxBlocked != nil {
		t.Fatalf("acalog must reject /ajax/ paths disallowed by robots.txt")
	}

	// 5. #221 courseleaf HTML via Round2RunHTML(courseleaf_courses_html)
	clHTML := `<!doctype html><html><head><title>Computer Science (CSCI) | University of Colorado Boulder</title><script src="/js/courseleaf.js"></script></head><body><h1>Computer Science (CSCI)</h1><div class="courseblock"><p class="courseblocktitle"><strong>CSCI 1300. Computer Science 1: Starting Computing. 4 Credit Hours.</strong></p><p class="courseblockdesc">Teaches techniques for writing computer programs in higher level programming languages.</p></div></body></html>`
	clRes := Round2RunHTML("courseleaf_courses_html", clHTML, "https://catalog.colorado.edu/courses-a-z/csci/", "courseleaf")
	if clRes == nil || clRes.ExtractorID != "courseleaf" || !strings.Contains(clRes.Markdown, "CSCI 1300") || len(clRes.Records) != 1 {
		t.Fatalf("courseleaf positive failed: %+v", clRes)
	}

	// 6. #222 coursedog SSR __NUXT_DATA__ + rendered DOM
	cdHTML := `<!doctype html><html><head><title>Courses | Pratt Institute Catalog</title><link rel="preconnect" href="https://static.catalog.prod.coursedog.com"><script id="__NUXT_DATA__" type="application/json">[{"code":1,"longName":2,"description":3},"ARCH-101","Architectural Design I","Introduction to spatial composition and tectonic systems."]</script></head><body><h1>Courses</h1><main><a href="/courses/ARCH-101">ARCH-101 - Architectural Design I</a><p>Explore undergraduate and graduate studio offerings.</p></main></body></html>`
	cdRes := Wave3EduRunHTML("coursedog_html", cdHTML, "https://catalog.pratt.edu/courses", "")
	if cdRes == nil || cdRes.ExtractorID != "coursedog" || !strings.Contains(cdRes.Markdown, "ARCH-101") || !strings.Contains(cdRes.Markdown, "Architectural Design I") {
		t.Fatalf("coursedog positive failed: %+v", cdRes)
	}

	// 7. #223 canvas-public-courses HTML (public syllabus vs SAML SSO & 503 maintenance)
	canvasHTML := `<!doctype html><html><head><title>Introduction to Distributed Systems | Canvas</title><script>var ENV = {"COURSE_ID":"44012"};</script></head><body class="ic-app"><h1>Introduction to Distributed Systems</h1><div id="course_syllabus"><p>Topics include consensus, Raft, Paxos, and fault-tolerant storage.</p><p>Weekly lab assignments and readings.</p></div></body></html>`
	cvRes := Wave3EduRunHTML("canvas_public_html", canvasHTML, "https://ocw.instructure.com/courses/44012", "")
	if cvRes == nil || cvRes.ExtractorID != "canvas-public-courses" || !strings.Contains(cvRes.Markdown, "Raft, Paxos") {
		t.Fatalf("canvas positive failed: %+v", cvRes)
	}
	samlHTML := `<!doctype html><html><head><title>Sign In | University SSO</title></head><body><form action="/idp/profile/SAML2/Redirect/SSO"><input type="hidden" name="SAMLRequest" value="abc"/><input type="password" name="password"/></form></body></html>`
	if samlRes := Wave3EduRunHTML("canvas_public_html", samlHTML, "https://canvas.harvard.edu/login/saml", ""); samlRes != nil {
		t.Fatalf("canvas SAML redirect must return nil, got %+v", samlRes)
	}
	csSaml := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   200,
		URL:      "https://canvas.harvard.edu/courses/101",
		FinalURL: "https://fed.harvard.edu/idp/profile/SAML2/Redirect/SSO",
		RawHTML:  samlHTML,
		Markdown: "Sign In",
	})
	if csSaml.State != "login_wall" {
		t.Fatalf("expected Canvas SAML SSO state login_wall, got %q (%s)", csSaml.State, csSaml.Reason)
	}
	maint503HTML := `<!doctype html><html><head><title>503 Service Unavailable</title></head><body><h1>Free-for-Teacher Platform</h1><p>This service is temporarily unavailable due to scheduled maintenance. Please check back soon.</p></body></html>`
	if mRes := Wave3EduRunHTML("canvas_public_html", maint503HTML, "https://canvas.instructure.com/courses/", ""); mRes != nil {
		t.Fatalf("canvas 503 maintenance shell must return nil")
	}
	cs503 := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   503,
		URL:      "https://canvas.instructure.com/courses/",
		FinalURL: "https://canvas.instructure.com/courses/",
		RawHTML:  maint503HTML,
		Markdown: "Free-for-Teacher Platform temporarily unavailable",
	})
	if cs503.State == "active" {
		t.Fatalf("canvas 503 maintenance must never classify as active, got %q", cs503.State)
	}

	// 8. #224 edx-coursera HTML (Coursera Course JSON-LD)
	courseraHTML := `<!doctype html><html><head><title>Machine Learning | Coursera</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Course","name":"Supervised Machine Learning: Regression and Classification","description":"Build machine learning models in Python using NumPy and scikit-learn.","provider":{"@type":"Organization","name":"DeepLearning.AI"},"educationalCredentialAwarded":"Course Certificate","financialAidEligible":true}</script></head><body><h1>Supervised Machine Learning</h1></body></html>`
	ecRes := Wave3EduRunHTML("edx_coursera_html", courseraHTML, "https://www.coursera.org/learn/machine-learning", "")
	if ecRes == nil || ecRes.ExtractorID != "edx-coursera" || !strings.Contains(ecRes.Markdown, "DeepLearning.AI") {
		t.Fatalf("edx-coursera HTML positive failed: %+v", ecRes)
	}

	// 9. #225 schema-course (Course, CourseInstance, EducationalOccupationalProgram)
	scCourseHTML := `<!doctype html><html><head><title>CS50 | Harvard PLL</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Course","name":"CS50's Introduction to Computer Science","courseCode":"CS50","description":"An introduction to the intellectual enterprises of computer science.","provider":{"@type":"CollegeOrUniversity","name":"Harvard University"},"offers":{"@type":"Offer","price":0,"priceCurrency":"USD"},"hasCourseInstance":{"@type":"CourseInstance","courseMode":"Online","startDate":"2026-01-15","instructor":{"@type":"Person","name":"David J. Malan"}}}</script></head><body><h1>CS50</h1></body></html>`
	scRes := Wave3EduRunHTML("schema_course_html", scCourseHTML, "https://pll.harvard.edu/course/cs50-introduction-computer-science", "")
	if scRes == nil || scRes.ExtractorID != "schema-course" || !strings.Contains(scRes.Markdown, "Harvard University") || !strings.Contains(scRes.Markdown, "David J. Malan") {
		t.Fatalf("schema-course Course failed: %+v", scRes)
	}

	scInstHTML := `<!doctype html><html><head><title>Spring Cohort</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"CourseInstance","name":"Distributed Systems Spring 2026","courseMode":"Hybrid","startDate":"2026-02-01","endDate":"2026-05-15","instructor":{"@type":"Person","name":"Ada Lovelace"}}</script></head><body><h1>Spring Cohort</h1></body></html>`
	scInstRes := Wave3EduRunHTML("schema_course_html", scInstHTML, "https://cs.example.edu/instances/spring-2026", "")
	if scInstRes == nil || scInstRes.ExtractorID != "schema-course" || !strings.Contains(scInstRes.Markdown, "Hybrid") {
		t.Fatalf("schema-course CourseInstance failed: %+v", scInstRes)
	}

	scProgHTML := `<!doctype html><html><head><title>MS in Computer Science</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"EducationalOccupationalProgram","name":"Master of Science in Computer Science","provider":{"@type":"CollegeOrUniversity","name":"Georgia Tech"},"programType":"Master's Degree","occupationalCategory":"15-1252.00","numberOfCredits":"30","timeToComplete":"P2Y","hasCourse":[{"@type":"Course","courseCode":"CS 6515","name":"Graduate Algorithms"}]}</script></head><body><h1>MSCS</h1></body></html>`
	scProgRes := Wave3EduRunHTML("schema_course_html", scProgHTML, "https://omscs.gatech.edu/program", "")
	if scProgRes == nil || scProgRes.ExtractorID != "schema-course" || !strings.Contains(scProgRes.Markdown, "Georgia Tech") || !strings.Contains(scProgRes.Markdown, "Graduate Algorithms") {
		t.Fatalf("schema-course EducationalOccupationalProgram failed: %+v", scProgRes)
	}

	// Universal prefilter check: non-Course page must return nil cleanly
	nonCourseHTML := `<!doctype html><html><head><title>Plain Blog Post</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"Weather Update"}</script></head><body><p>Sunny skies.</p></body></html>`
	if got := Wave3EduRunHTML("schema_course_html", nonCourseHTML, "https://news.example.edu/weather", ""); got != nil {
		t.Fatalf("schema-course must ignore non-course JSON-LD, got %+v", got)
	}
}

func TestWave3EduJSONAndTextModes(t *testing.T) {
	// 1. coursedog_json
	cdJSON := `{"data":[{"code":"CSCI 1133","longName":"Introduction to Computing and Programming Concepts","credits":{"creditHours":{"min":4}},"description":"Problem solving and programming principles."}]}`
	cdDoc, ok := FormatWave3EduJSONDoc("coursedog_json", []byte(cdJSON), nil, "https://app.coursedog.com/api/v1/cm/umn/courses/search")
	if !ok || cdDoc == nil || !strings.Contains(cdDoc.Markdown, "CSCI 1133") {
		t.Fatalf("coursedog_json positive failed: ok=%v doc=%+v", ok, cdDoc)
	}
	if _, okUnauth := FormatWave3EduJSONDoc("coursedog_json", []byte(`{"error":"Unauthenticated"}`), nil, "https://app.coursedog.com/api/v1/cm/umn_umntc/courses/search"); okUnauth {
		t.Fatalf("coursedog_json must reject Unauthenticated error")
	}

	// 3. canvas-public-courses (dsl: 2)
	cvRaw, errCV := os.ReadFile(resolveManifestPath("canvas-public-courses"))
	if errCV != nil {
		t.Fatalf("read canvas-public-courses manifest: %v", errCV)
	}
	cvMan, errCVP := ParseDeclarativeYAMLManifest(cvRaw)
	if errCVP != nil {
		t.Fatalf("parse canvas-public-courses manifest: %v", errCVP)
	}
	cvURL := "https://ocw.instructure.com/api/v1/courses/9001"
	cvJSON := `{"id":9001,"name":"Linear Algebra","course_code":"MATH 240","workflow_state":"available","term":{"name":"Fall 2026"},"syllabus_body":"<p>Vector spaces, eigenvalues, and SVD.</p>"}`
	cvDoc, ok := FormatTwinOnManifest(cvMan, cvURL, cvJSON, cvURL)
	if !ok || cvDoc == nil || !strings.Contains(cvDoc.Markdown, "MATH 240") || !strings.Contains(cvDoc.Markdown, "Vector spaces") {
		t.Fatalf("canvas-public-courses dsl:2 positive failed: ok=%v doc=%+v", ok, cvDoc)
	}
	cvErrURL := "https://canvas.harvard.edu/api/v1/courses/1"
	if _, okErr := FormatTwinOnManifest(cvMan, cvErrURL, `{"errors":[{"message":"user authorization required"}],"status":"unauthorized"}`, cvErrURL); okErr {
		t.Fatalf("canvas-public-courses dsl:2 must reject unauthorized errors")
	}

	// 4. edx-coursera (dsl: 2) + JSON-marshal wrapper smoke check on coursedog_json
	edxRaw, errEdx := os.ReadFile(resolveManifestPath("edx-coursera"))
	if errEdx != nil {
		t.Fatalf("read edx-coursera manifest: %v", errEdx)
	}
	edxMan, errEdxP := ParseDeclarativeYAMLManifest(edxRaw)
	if errEdxP != nil {
		t.Fatalf("parse edx-coursera manifest: %v", errEdxP)
	}
	edxURL := "https://courses.edx.org/api/courses/v1/courses/course-v1:HarvardX+CS50+X/"
	edxJSON := `{"id":"course-v1:HarvardX+CS50+X","name":"CS50's Introduction to Computer Science","number":"CS50","org":"HarvardX","effort":"10-20 hours per week","pacing":"self","start":"2026-01-01T00:00:00Z","short_description":"An introduction to computer science and the art of programming."}`
	edxDoc, ok := FormatTwinOnManifest(edxMan, edxURL, edxJSON, edxURL)
	if !ok || edxDoc == nil || !strings.Contains(edxDoc.Markdown, "HarvardX") || !strings.Contains(edxDoc.Markdown, "CS50") {
		t.Fatalf("edx-coursera dsl:2 positive failed: ok=%v doc=%+v", ok, edxDoc)
	}
	if encoded, okEnc := FormatWave3EduJSONMode("coursedog_json", []byte(cdJSON), nil, "https://app.coursedog.com/api/v1/cm/umn/courses/search"); !okEnc || !json.Valid([]byte(encoded)) {
		t.Fatalf("FormatWave3EduJSONMode failed: ok=%v", okEnc)
	}
}

func TestWave3EduNegativeShellsAcrossAllModes(t *testing.T) {
	modes := []string{
		"finalsite_html",
		"blackboard_wcm_html",
		"edlio_thrillshare_html",
		"acalog_html",
		"coursedog_html",
		"canvas_public_html",
		"edx_coursera_html",
		"schema_course_html",
	}
	negShells := []struct {
		name string
		url  string
		html string
	}{
		{"404-title", "https://school.edu/page", `<html><head><title>404 - Page Not Found</title></head><body><h1>Not Found</h1></body></html>`},
		{"error-redirect", "https://school.edu/error", `<html><head><title>School Portal</title></head><body><div class="fsElement">Error</div></body></html>`},
		{"maintenance", "https://school.edu/calendar", `<html><head><title>Scheduled Maintenance</title></head><body><p>Site is down for maintenance. Please check back soon.</p></body></html>`},
		{"empty-spa", "https://school.edu/courses", `<html><head><title>Loading...</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`},
	}
	for _, m := range modes {
		for _, ns := range negShells {
			if res := Wave3EduRunHTML(m, ns.html, ns.url, ""); res != nil {
				t.Fatalf("mode %s negative %s returned non-nil: %+v", m, ns.name, res)
			}
		}
	}
}

func TestWave3EduFinalsiteAfterLargeHeaderExclusion(t *testing.T) {
	// #218 blackboard-wcm vs #217 finalsite: >180 KB header padding before /fs/ fsElement markers
	pad := strings.Repeat("<!-- head-padding-0123456789abcdef -->", 5000) // ~190 KB
	html := `<!doctype html><html><head><title>District News | Oakridge</title>` +
		pad +
		`</head><body><div class="sw-content-layout">Header</div><div class="fsElement fsCalendar"><h1>District News</h1><div class="fsCalendarEvent"><a href="/fs/pages/99">Board Meeting</a></div></div></body></html>`
	u := "https://www.oakridgek12.org/news"

	if res := Wave3EduRunHTML("blackboard_wcm_html", html, u, ""); res != nil {
		t.Fatalf("blackboard_wcm_html must yield to finalsite even when /fs/ appears past 180 KB, got: %+v", res)
	}
	fsRes := Wave3EduRunHTML("finalsite_html", html, u, "")
	if fsRes == nil || fsRes.ExtractorID != "finalsite" {
		t.Fatalf("finalsite_html must extract when markers appear past 180 KB, got: %+v", fsRes)
	}
	declRes, ok := ApplyDeclarativeHTMLExtractor(html, u, "", nil)
	if !ok || declRes == nil || declRes.ExtractorID != "finalsite" {
		t.Fatalf("ApplyDeclarativeHTMLExtractor expected finalsite, got ok=%v res=%+v", ok, declRes)
	}
}

func TestWave3EduM7CanvasFalsePositiveAndEdlioLatency(t *testing.T) {
	// 1. OpenGov /reporting-classic-app/ must NEVER match canvas-public-courses
	openGovClassic := `<!doctype html><html><head><meta name="description" content="Municipal transparency portal"><script src="/reporting-classic-app/assets/@opengov/ovid/app.js"></script></head><body><h1>Financial Transparency</h1><p>Explore city revenues and expenditures.</p></body></html>`
	if res := Wave3EduRunHTML("canvas_public_html", openGovClassic, "https://torranceca.opengov.com/transparency", ""); res != nil {
		t.Fatalf("canvas_public_html must NOT false-positive on OpenGov /reporting-classic-app/: %+v", res)
	}

	// 2. #219 edlio-thrillshare: 1.5 MiB HTML with heavy <script>/<style>/<svg> runs < 25ms
	edlioHTML := `<!doctype html><html><head><title>Eastern Upper Peninsula ISD</title><link rel="stylesheet" href="https://cdn.edliocdn.com/site.css"><script>` + strings.Repeat("window.x='abc';", 80000) + `</script><style>` + strings.Repeat(".a{padding:1px}", 20000) + `</style></head><body><h1>Eastern Upper Peninsula ISD</h1><svg>` + strings.Repeat(`<path d="M0 0"/>`, 10000) + `</svg><div class="news-article"><a href="/apps/news/article/1">Board Meeting Schedule</a></div><main><p>Serving regional public school districts across the Eastern Upper Peninsula.</p></main></body></html>`
	start := time.Now()
	resEd := Wave3EduRunHTML("edlio_thrillshare_html", edlioHTML, "https://www.eupschools.org/", "")
	elapsed := time.Since(start)
	if resEd == nil || !strings.Contains(resEd.Markdown, "Board Meeting Schedule") {
		t.Fatalf("edlio_thrillshare_html 1.5 MiB failed: %+v", resEd)
	}
	if elapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("edlio_thrillshare_html 1.5 MiB exceeded 25ms latency budget: %v", elapsed)
	}
}
