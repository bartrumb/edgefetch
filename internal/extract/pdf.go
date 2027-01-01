package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/pdftext"
)

const maxPDFTextOutputBytes = 8 << 20 // 8 MiB extracted text ceiling

func sanitizedPopplerEnv() []string {
	pathVal := os.Getenv("PATH")
	if pathVal == "" {
		pathVal = "/usr/local/bin:/usr/bin:/bin"
	}
	tmp := os.TempDir()
	env := []string{
		"PATH=" + pathVal,
		"HOME=" + tmp,
		"TMPDIR=" + tmp,
		"TEMP=" + tmp,
		"TMP=" + tmp,
		"LANG=C.UTF-8",
	}
	for _, k := range []string{"SYSTEMROOT", "SystemRoot", "WINDIR", "windir"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// HasPDFToText reports whether `pdftotext` (`poppler-utils`, bundled in the browser/PDF worker image) is available in $PATH.
func HasPDFToText() bool {
	_, err := exec.LookPath("pdftotext")
	return err == nil
}

// PDFReadOptions choose how much of a PDF is read, and how.
type PDFReadOptions struct {
	MaxPages   int  // 60 when 0, 500 at most
	PageBreaks bool // put a form feed between the pages, for SplitPDFPagesAndMarkers
}

// ReadPDFFile returns the text of the first pages of a PDF file. It uses `pdftotext` (poppler-utils) when that is
// installed, and the built-in reader (package pdftext) otherwise. Poppler can seek in a file, so it does not hold a large
// manual in memory.
func ReadPDFFile(ctx context.Context, pdfPath string, opts PDFReadOptions) (text string, usedPoppler bool, err error) {
	opts.MaxPages = pdfPageLimit(opts.MaxPages)
	if text, ok := runPDFToText(ctx, 45*time.Second, pdfPath, nil, opts); ok {
		if text == "" {
			return "", true, errors.New("PDF contains no extractable text (scanned image PDF)")
		}
		return text, true, nil
	}

	f, openErr := os.Open(pdfPath)
	if openErr != nil {
		return "", false, openErr
	}
	defer f.Close()
	buf, readErr := io.ReadAll(io.LimitReader(f, 32<<20))
	if readErr != nil {
		return "", false, readErr
	}
	text, err = extractPDFTextPure(ctx, buf, opts)
	return text, false, err
}

// ReadPDF is ReadPDFFile for a PDF in memory. It writes no temporary files.
func ReadPDF(ctx context.Context, pdfBytes []byte, opts PDFReadOptions) (text string, usedPoppler bool, err error) {
	if !IsPDFBytes(pdfBytes) {
		return "", false, errors.New("payload does not start with %PDF- magic header")
	}
	opts.MaxPages = pdfPageLimit(opts.MaxPages)
	if text, ok := runPDFToText(ctx, 25*time.Second, "-", bytes.NewReader(pdfBytes), opts); ok {
		return text, true, nil
	}
	text, err = extractPDFTextPure(ctx, pdfBytes, opts)
	return text, false, err
}

// PDFInfoTitle returns the document /Title from the PDF trailer /Info dictionary when present and non-stub. The string
// is the file author's, so it is cleaned like any scraped title: no raw '<', no link syntax, no control characters.
func PDFInfoTitle(ctx context.Context, pdfBytes []byte) (title string) {
	if !IsPDFBytes(pdfBytes) || len(pdfBytes) > 8<<20 {
		return ""
	}
	defer func() {
		if recover() != nil {
			title = ""
		}
	}()
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	t := strings.Join(strings.Fields(pdftext.InfoTitle(tctx, pdfBytes)), " ")
	if len(t) < 3 || !strings.Contains(t, " ") {
		return ""
	}
	return SanitizeScrapedMetadataField(t, 240)
}

// PDFFileInfoTitle returns the document /Title from a PDF file's /Info dictionary when the file is at most 8 MiB.
func PDFFileInfoTitle(ctx context.Context, pdfPath string) string {
	fi, err := os.Stat(pdfPath)
	if err != nil || fi.Size() <= 0 || fi.Size() > 8<<20 {
		return ""
	}
	buf, err := os.ReadFile(pdfPath)
	if err != nil {
		return ""
	}
	return PDFInfoTitle(ctx, buf)
}

func pdfPageLimit(maxPages int) int {
	if maxPages <= 0 {
		return 60
	}
	return min(maxPages, 500)
}

// pdfPagesOmittedNote ends the text of a PDF that has more pages than were read. Without it, a reader takes the part for
// the whole document.
func pdfPagesOmittedNote(maxPages int) string {
	note := fmt.Sprintf("\n\n[This PDF continues. Reading stopped after page %d.", maxPages)
	if maxPages < 500 {
		note += " Set maxPages to read up to 500."
	}
	return note + "]"
}

// runPDFToText reads source (a path, or "-" for stdin) with pdftotext. ok is false when pdftotext is missing or fails.
func runPDFToText(ctx context.Context, timeout time.Duration, source string, stdin io.Reader, opts PDFReadOptions) (text string, ok bool) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// pdftotext ends each page with a form feed. One page more than the limit shows whether there are any.
	// Reading-order mode avoids interleaving two-column prose line by line.
	cmd := exec.CommandContext(ctx, bin, "-enc", "UTF-8", "-l", strconv.Itoa(opts.MaxPages+1), source, "-")
	cmd.Env = sanitizedPopplerEnv()
	cmd.Stdin = stdin
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", false
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxPDFTextOutputBytes+1))
	capped := len(out) > maxPDFTextOutputBytes
	if capped {
		out = out[:maxPDFTextOutputBytes]
		cancel()
		_ = cmd.Process.Kill()
	}
	if waitErr := cmd.Wait(); readErr != nil || (waitErr != nil && !capped) {
		return "", false
	}
	return joinPDFPages(strings.SplitAfterN(string(out), "\f", opts.MaxPages+1), opts), true
}

// joinPDFPages cleans the text of at most maxPages pages, and says so when there are more.
func joinPDFPages(pages []string, opts PDFReadOptions) string {
	maxPages := opts.MaxPages
	more := len(pages) > maxPages && pages[maxPages] != ""
	text := strings.Join(pages[:min(len(pages), maxPages)], "")
	if !opts.PageBreaks {
		text = strings.ReplaceAll(text, "\f", "")
	}
	text = cleanPDFText(text)
	if more && text != "" {
		text += pdfPagesOmittedNote(maxPages)
	}
	return text
}

// IsPDFBytes checks whether `data` starts with `%PDF-` within the first 1024 bytes (per PDF spec §7.5.2).
func IsPDFBytes(data []byte) bool {
	window := data
	if len(window) > 1024 {
		window = window[:1024]
	}
	return bytes.Contains(window, []byte("%PDF-"))
}

// extractPDFTextPureGo reads the text without pdftotext. A PDF from the web may be made to trouble a reader, so a panic
// counts as a file without text.
func extractPDFTextPure(ctx context.Context, pdfBytes []byte, opts PDFReadOptions) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text, err = "", errors.New("the PDF is damaged")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	read := pdftext.Text
	if opts.PageBreaks {
		read = pdftext.PagedText
	}
	text, more, err := read(ctx, pdfBytes, opts.MaxPages)
	if text = cleanPDFText(text); err == nil && text == "" {
		err = pdftext.ErrNoText
	}
	if more && err == nil {
		text += pdfPagesOmittedNote(opts.MaxPages)
	}
	return text, err
}

// pdfTextReplacer spells out the ligatures that typesetting puts into words, so that a search for "definition" finds it.
var pdfTextReplacer = strings.NewReplacer("\r\n", "\n", "ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl")

func cleanPDFText(s string) string {
	lines := strings.Split(pdfTextReplacer.Replace(s), "\n")
	var out []string
	blankRun := 0
	for _, l := range lines {
		trimmed := strings.Trim(l, " \t")
		if strings.TrimSpace(trimmed) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, collapsePDFHorizontalGaps(trimmed))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// collapsePDFHorizontalGaps trims Poppler `-layout` column padding (runs of 3+ spaces or tabs) down to two spaces so
// multi-column tables and form fields stay visually separated without wasting thousands of whitespace tokens.
func collapsePDFHorizontalGaps(line string) string {
	if !strings.Contains(line, "   ") && strings.IndexByte(line, '\t') < 0 {
		return line
	}
	var sb strings.Builder
	sb.Grow(len(line))
	spaceRun := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == ' ' || c == '\t' {
			spaceRun++
			if spaceRun <= 2 {
				sb.WriteByte(' ')
			}
			continue
		}
		spaceRun = 0
		sb.WriteByte(c)
	}
	return sb.String()
}

// SplitPDFPagesAndMarkers splits the text of a PDF read with PageBreaks into its pages, without the empty ones. It also
// returns the whole text with a `<!-- page N -->` line above each page.
func SplitPDFPagesAndMarkers(text string) (pages []string, marked string) {
	pages = []string{}
	var sb strings.Builder
	for _, p := range strings.Split(text, "\f") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		pages = append(pages, p)
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		fmt.Fprintf(&sb, "<!-- page %d -->\n\n%s", len(pages), p)
	}
	return pages, sb.String()
}
