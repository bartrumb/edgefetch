package extract

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile(%s): %v", p, err)
	}
	return p
}

// buildMinimalFlatePDF makes a PDF with one page per content stream. Font /F1 is Helvetica.
func buildMinimalFlatePDF(t *testing.T, streams ...string) []byte {
	t.Helper()
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	var kids string
	for i, content := range streams {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		_, _ = zw.Write([]byte(content))
		_ = zw.Close()
		kids += fmt.Sprintf("%d 0 R ", 10+2*i)
		fmt.Fprintf(&pdf, "%d 0 obj << /Type /Page /Contents %d 0 R >> endobj\n", 10+2*i, 11+2*i)
		fmt.Fprintf(&pdf, "%d 0 obj << /Filter /FlateDecode >>\nstream\n%s\nendstream\nendobj\n", 11+2*i, zbuf.Bytes())
	}
	fmt.Fprintf(&pdf, "2 0 obj << /Type /Pages /Kids [%s] /Resources << /Font << /F1 << /Subtype /Type1 /BaseFont /Helvetica >> >> >> >> endobj\ntrailer << /Root 1 0 R >>\n%%%%EOF", kids)
	return pdf.Bytes()
}

func TestSanitizedPopplerEnv(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("SYSTEMROOT", `C:\Windows`)
	t.Setenv("WINDIR", `C:\Windows`)

	env := sanitizedPopplerEnv()
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "PATH=/usr/local/bin:/usr/bin:/bin") {
		t.Fatalf("expected default fallback PATH, got: %v", env)
	}
	if !strings.Contains(joined, "LANG=C.UTF-8") {
		t.Fatalf("expected LANG=C.UTF-8, got: %v", env)
	}
	if !strings.Contains(joined, `SYSTEMROOT=C:\Windows`) || !strings.Contains(joined, `WINDIR=C:\Windows`) {
		t.Fatalf("expected Windows env keys preserved, got: %v", env)
	}
}

func TestHasPDFToTextAndPopplerSubprocess(t *testing.T) {
	emptyBinDir := t.TempDir()
	t.Setenv("PATH", emptyBinDir)
	if HasPDFToText() {
		t.Fatal("expected HasPDFToText() == false with empty PATH")
	}

	fakeDir := t.TempDir()
	t.Setenv("PATH", fakeDir)

	// 1. Happy path script
	writeExecutableScript(t, fakeDir, "pdftotext", "#!/bin/sh\nprintf '  Hello PDF  \\r\\n\\r\\n\\r\\nWorld  '\n")
	if !HasPDFToText() {
		t.Fatal("expected HasPDFToText() == true when pdftotext is in PATH")
	}

	pdfBytes := buildMinimalFlatePDF(t, "BT /F1 10 Tf (Fallback Text) Tj ET")
	pdfFile := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfFile, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	txt, usedPoppler, err := ReadPDFFile(context.Background(), pdfFile, PDFReadOptions{MaxPages: 0})
	if err != nil || !usedPoppler || txt != "Hello PDF\n\nWorld" {
		t.Fatalf("ReadPDFFile happy = (%q, %v, %v)", txt, usedPoppler, err)
	}
	txt2, usedPoppler2, err2 := ReadPDF(context.Background(), pdfBytes, PDFReadOptions{MaxPages: 999})
	if err2 != nil || !usedPoppler2 || txt2 != "Hello PDF\n\nWorld" {
		t.Fatalf("ReadPDF happy = (%q, %v, %v)", txt2, usedPoppler2, err2)
	}

	// 2. Empty/whitespace output from Poppler
	writeExecutableScript(t, fakeDir, "pdftotext", "#!/bin/sh\nprintf '   \\n\\n '\n")
	if _, used, err := ReadPDFFile(context.Background(), pdfFile, PDFReadOptions{MaxPages: 999}); err == nil || !used {
		t.Fatalf("expected scanned image PDF error with usedPoppler=true, got used=%v err=%v", used, err)
	}
	if txtEmpty, used, err := ReadPDF(context.Background(), pdfBytes, PDFReadOptions{MaxPages: 0}); err != nil || !used || txtEmpty != "" {
		t.Fatalf("ReadPDF empty poppler = (%q, %v, %v)", txtEmpty, used, err)
	}

	// 3. > 8 MiB stdout capping & process kill (`exec` ensures Kill() terminates the sole process holding stderr)
	writeExecutableScript(t, fakeDir, "pdftotext", "#!/bin/sh\nexec /usr/bin/tr '\\0' 'a' < /dev/zero\n")
	cappedFile, usedCapFile, errCapFile := ReadPDFFile(context.Background(), pdfFile, PDFReadOptions{MaxPages: 10})
	if errCapFile != nil || !usedCapFile || len(cappedFile) != maxPDFTextOutputBytes {
		t.Fatalf("ReadPDFFile >8MiB cap = (len=%d, used=%v, err=%v)", len(cappedFile), usedCapFile, errCapFile)
	}
	cappedMem, usedCapMem, errCapMem := ReadPDF(context.Background(), pdfBytes, PDFReadOptions{MaxPages: 10})
	if errCapMem != nil || !usedCapMem || len(cappedMem) != maxPDFTextOutputBytes {
		t.Fatalf("ReadPDF >8MiB cap = (len=%d, used=%v, err=%v)", len(cappedMem), usedCapMem, errCapMem)
	}

	// 4. Non-zero exit falls back to pure-Go
	writeExecutableScript(t, fakeDir, "pdftotext", "#!/bin/sh\nexit 1\n")
	fbFile, usedFBFile, errFBFile := ReadPDFFile(context.Background(), pdfFile, PDFReadOptions{MaxPages: 10})
	if errFBFile != nil || usedFBFile || fbFile != "Fallback Text" {
		t.Fatalf("ReadPDFFile exit-1 fallback = (%q, %v, %v)", fbFile, usedFBFile, errFBFile)
	}
	fbMem, usedFBMem, errFBMem := ReadPDF(context.Background(), pdfBytes, PDFReadOptions{MaxPages: 10})
	if errFBMem != nil || usedFBMem || fbMem != "Fallback Text" {
		t.Fatalf("ReadPDF exit-1 fallback = (%q, %v, %v)", fbMem, usedFBMem, errFBMem)
	}

	// 5. cmd.Start() failure via invalid shebang falls back cleanly
	writeExecutableScript(t, fakeDir, "pdftotext", "#!/nonexistent/edgefetch_interp\n")
	fbStartFile, usedStartFile, errStartFile := ReadPDFFile(context.Background(), pdfFile, PDFReadOptions{MaxPages: 10})
	if errStartFile != nil || usedStartFile || fbStartFile != "Fallback Text" {
		t.Fatalf("ReadPDFFile start-err fallback = (%q, %v, %v)", fbStartFile, usedStartFile, errStartFile)
	}
	fbStartMem, usedStartMem, errStartMem := ReadPDF(context.Background(), pdfBytes, PDFReadOptions{MaxPages: 10})
	if errStartMem != nil || usedStartMem || fbStartMem != "Fallback Text" {
		t.Fatalf("ReadPDF start-err fallback = (%q, %v, %v)", fbStartMem, usedStartMem, errStartMem)
	}
}

func TestPDFPureGoFallbacksAndEdgeCases(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	// Nonexistent file -> os.Open error
	if _, _, err := ReadPDFFile(context.Background(), filepath.Join(t.TempDir(), "missing.pdf"), PDFReadOptions{MaxPages: 5}); err == nil {
		t.Fatal("expected os.Open error on missing PDF path")
	}

	// Directory path -> io.ReadAll error (EISDIR on Linux)
	if _, _, err := ReadPDFFile(context.Background(), t.TempDir(), PDFReadOptions{MaxPages: 5}); err == nil {
		t.Fatal("expected ReadAll error on directory path")
	}

	// File with no text streams -> error
	noTextFile := filepath.Join(t.TempDir(), "empty.pdf")
	if err := os.WriteFile(noTextFile, []byte("%PDF-1.7\n%%EOF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadPDFFile(context.Background(), noTextFile, PDFReadOptions{MaxPages: 5}); err == nil {
		t.Fatal("expected error for PDF file with no text streams")
	}

	// Only the first maxPages pages are read, and a page may have no text.
	multiFile := filepath.Join(t.TempDir(), "multi.pdf")
	multiPDF := buildMinimalFlatePDF(t, "q 1 0 0 1 0 0 cm Q", "BT /F1 10 Tf (Page two) Tj ET", "BT /F1 10 Tf (Page three) Tj ET")
	if err := os.WriteFile(multiFile, multiPDF, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, used, err := ReadPDFFile(context.Background(), multiFile, PDFReadOptions{MaxPages: 2}); err != nil || used || got != "Page two"+pdfPagesOmittedNote(2) {
		t.Fatalf("two pages: used=%v err=%v text=%q", used, err, got)
	}

	// ReadPDF error paths & IsPDFBytes > 1024 window
	if _, _, err := ReadPDF(context.Background(), []byte("not-a-pdf"), PDFReadOptions{MaxPages: 5}); err == nil {
		t.Fatal("expected non-%PDF- error")
	}
	if IsPDFBytes(append(bytes.Repeat([]byte(" "), 1025), []byte("%PDF-1.7")...)) {
		t.Fatal("expected %PDF- past 1024-byte header window to return false")
	}
	if !IsPDFBytes(append([]byte("%PDF-1.7"), bytes.Repeat([]byte(" "), 1025)...)) {
		t.Fatal("expected %PDF- within 1024-byte header window to return true")
	}
	if _, _, err := ReadPDF(context.Background(), []byte("%PDF-1.7\n%%EOF"), PDFReadOptions{MaxPages: 5}); err == nil {
		t.Fatal("expected error for in-memory PDF with no text streams")
	}
}

func TestPDFTextSaysWhenPagesAreLeftOut(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	writeExecutableScript(t, dir, "pdftotext", "#!/bin/sh\nprintf 'de\357\254\201ne\\n\\ftwo\\n\\f'\n")
	pdf := buildMinimalFlatePDF(t, "BT /F1 10 Tf (unused) Tj ET")

	if got, _, err := ReadPDF(context.Background(), pdf, PDFReadOptions{MaxPages: 2}); err != nil || got != "define\ntwo" {
		t.Errorf("all pages: %q, %v", got, err)
	}
	want := "define\n\n[This PDF continues. Reading stopped after page 1. Set maxPages to read up to 500.]"
	if got, _, err := ReadPDF(context.Background(), pdf, PDFReadOptions{MaxPages: 1}); err != nil || got != want {
		t.Errorf("first page: %q, %v", got, err)
	}
}

func TestCleanPDFTextStripsLayoutMarginsAndWideGaps(t *testing.T) {
	in := strings.Join([]string{
		"                                             Attention Is All You Need",
		"                                 Ashish Vaswani*                Noam Shazeer*",
		"                                                  Abstract",
		"                              The dominant sequence transduction models.",
		"",
		"",
		"   Col1\t\t\tCol2      Col3   ",
	}, "\n")
	got := cleanPDFText(in)
	want := strings.Join([]string{
		"Attention Is All You Need",
		"Ashish Vaswani*  Noam Shazeer*",
		"Abstract",
		"The dominant sequence transduction models.",
		"",
		"Col1  Col2  Col3",
	}, "\n")
	if got != want {
		t.Fatalf("cleanPDFText layout trim mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
}
