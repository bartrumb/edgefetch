package extract

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func TestDelimitedFormatterRowCellBounds(t *testing.T) {
	raw := "a" + strings.Repeat(",", 256<<10)
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	doc := FormatDelimitedTableToMarkdown(raw, "text/csv", "wide.csv")
	runtime.ReadMemStats(&m1)
	if doc != nil {
		t.Fatalf("expected single-row CSV to return nil doc, got %+v", doc)
	}
	if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 256<<10 {
		t.Fatalf("FormatDelimitedTableToMarkdown allocated %d bytes (>256 KiB) for delimiter-only row", alloc)
	}

	// Wide CSV with content solely past column 64 still counts that non-empty row.
	var sb strings.Builder
	for c := range 80 {
		if c > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, "h%d", c)
	}
	sb.WriteByte('\n')
	sb.WriteString(strings.Repeat(",", 70) + "tailval" + strings.Repeat(",", 9) + "\n")
	sb.WriteString("a" + strings.Repeat(",b", 79) + "\n")
	wideDoc := FormatDelimitedTableToMarkdown(sb.String(), "text/csv", "wide.csv")
	if wideDoc == nil {
		t.Fatal("expected wide CSV doc")
	}
	st, ok := wideDoc.Structured.(map[string]any)
	if !ok {
		t.Fatalf("expected structured map, got %#v", wideDoc.Structured)
	}
	if st["columnCount"] != maxMarkdownCSVColsFmt {
		t.Fatalf("columnCount = %v, want %d", st["columnCount"], maxMarkdownCSVColsFmt)
	}
	if st["rowCount"] != 2 {
		t.Fatalf("rowCount = %v, want 2 (row with content past column 64 must still count)", st["rowCount"])
	}
}

func TestCMSHospitalCSVRowCellBounds(t *testing.T) {
	raw := "hospital_name,version,last_updated_on" + strings.Repeat(",", 256<<10) + "\n"
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	_, _ = regulatorsHealthFormatCMSMRFCSV(raw, "https://hospital.example.org/charges.csv")
	runtime.ReadMemStats(&m1)
	if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 512<<10 {
		t.Fatalf("regulatorsHealthFormatCMSMRFCSV allocated %d bytes (>512 KiB) for delimiter-only row", alloc)
	}
}
