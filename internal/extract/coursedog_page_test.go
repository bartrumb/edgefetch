package extract

import (
	"fmt"
	"strings"
	"testing"
)

// coursedogBundle is the tag every Coursedog catalog page loads its app with.
const coursedogBundle = `<script type="module" src="https://static.catalog.prod.coursedog.com/0324378/_nuxt/BOz0YsMZ.js" crossorigin></script>`

// coursedogDepartmentsPage is a catalog page whose payload holds n departments and no course.
func coursedogDepartmentsPage(n int) string {
	var payload strings.Builder
	// Entry 0 is the root, 1 the store, 2 the departments, 3 their list; department i is at 4+4i.
	payload.WriteString(`[{"pinia":1},{"departments":2},{"all":3},[`)
	for i := range n {
		if i > 0 {
			payload.WriteByte(',')
		}
		fmt.Fprintf(&payload, "%d", 4+4*i)
	}
	payload.WriteByte(']')
	for i := range n {
		at := 4 + 4*i
		fmt.Fprintf(&payload, `,{"id":%d,"displayName":%d,"catalogDescription":%d},"D%03d","Department %03d","About department %03d."`, at+1, at+2, at+3, i, i, i)
	}
	payload.WriteByte(']')
	return `<!doctype html><html><head><title>Departments | Example College Catalog</title>` + coursedogBundle +
		`<script id="__NUXT_DATA__" type="application/json">` + payload.String() + `</script></head>` +
		`<body><h1>Departments</h1></body></html>`
}

func TestCoursedogDepartmentsAreNotCourses(t *testing.T) {
	res := readPage("coursedog", coursedogDepartmentsPage(3), "https://catalog.example.edu/departments", "")
	if res == nil {
		t.Fatal("the departments page was not read")
	}
	if !strings.Contains(res.Markdown, "## Departments") || !strings.Contains(res.Markdown, "- **D001** — Department 001") {
		t.Errorf("departments are not listed under their own heading:\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "## Catalog Entries") {
		t.Errorf("departments are listed as catalog entries:\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "This list stops") {
		t.Errorf("a complete list is marked as cut:\n%s", res.Markdown)
	}
	if len(res.Records) != 3 {
		t.Fatalf("got %d records, want 3: %v", len(res.Records), res.Records)
	}
	for _, rec := range res.Records {
		if rec["kind"] != "department" {
			t.Errorf("record kind is %v, want department: %v", rec["kind"], rec)
		}
		if _, ok := rec["courseCode"]; ok {
			t.Errorf("a department has a course code: %v", rec)
		}
	}
	if got := res.Records[1]; got["departmentCode"] != "D001" || got["title"] != "Department 001" || got["description"] != "About department 001." {
		t.Errorf("second department record: %v", got)
	}
}

func TestCoursedogSaysWhenTheDepartmentListIsCut(t *testing.T) {
	res := readPage("coursedog", coursedogDepartmentsPage(230), "https://catalog.example.edu/departments", "")
	if res == nil {
		t.Fatal("the departments page was not read")
	}
	if len(res.Records) != 200 {
		t.Errorf("got %d records, want the first 200", len(res.Records))
	}
	if !strings.Contains(res.Markdown, "Department 199") || strings.Contains(res.Markdown, "Department 200") {
		t.Errorf("the list does not end at the 200th department")
	}
	if !strings.Contains(res.Markdown, "This list stops at 200 departments; the catalog may hold more.") {
		t.Errorf("the cut list has no note:\n%s", res.Markdown[max(0, len(res.Markdown)-300):])
	}
}

func TestCoursedogReadsOnlyPagesThatLoadTheCatalogApp(t *testing.T) {
	nuxt := `<script id="__NUXT_DATA__" type="application/json">[{"code":1,"longName":2},"ARCH-101","Architectural Design I"]</script>`
	page := func(head string) string {
		return `<!doctype html><html><head><title>Courses | Example College</title>` + head + nuxt +
			`</head><body><h1>Courses</h1><main><a href="/courses/ARCH-101">ARCH-101 - Architectural Design I</a></main></body></html>`
	}
	if res := readPage("coursedog", page(coursedogBundle), "https://catalog.example.edu/courses", ""); res == nil || !strings.Contains(res.Markdown, "ARCH-101") {
		t.Fatalf("a catalog page was not read: %+v", res)
	}
	for name, head := range map[string]string{
		"no reference":       ``,
		"preconnect only":    `<link rel="preconnect" href="https://static.catalog.prod.coursedog.com">`,
		"image":              `<meta property="og:image" content="https://static.catalog.prod.coursedog.com/0324378/_nuxt/logo.png">`,
		"iframe":             `</head><body><iframe src="https://app.coursedog.com/0324378/_nuxt/embed.js"></iframe>`,
		"other host":         `<script type="module" src="https://coursedog.com.example.net/0324378/_nuxt/BOz0YsMZ.js"></script>`,
		"look-alike host":    `<script type="module" src="https://static.notcoursedog.com/0324378/_nuxt/BOz0YsMZ.js"></script>`,
		"host in the query":  `<script type="module" src="https://cdn.example.net/app.js?from=https://static.coursedog.com/x/_nuxt/a.js"></script>`,
		"not over https":     `<script type="module" src="http://static.catalog.prod.coursedog.com/0324378/_nuxt/BOz0YsMZ.js"></script>`,
		"another Nuxt build": `<script type="module" src="/_nuxt/entry.js"></script>`,
	} {
		if res := readPage("coursedog", page(head), "https://blog.example.com/courses", ""); res != nil {
			t.Errorf("%s: the page was read as a Coursedog catalog:\n%s", name, res.Markdown)
		}
	}
}
