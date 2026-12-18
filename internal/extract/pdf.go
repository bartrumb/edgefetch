package extract

import (
	"bytes"
	"context"
	"errors"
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

// ExtractPDFFileText extracts UTF-8 text from an on-disk PDF file up to `maxPages` (default 60) using `pdftotext`
// (`poppler-utils`), falling back to the built-in reader (package pdftext) when `pdftotext` is absent.
// Reading from a seekable file path allows Poppler to seek directly to the PDF `xref` trailer at EOF without buffering
// large manuals in RAM.
func ExtractPDFFileText(ctx context.Context, pdfPath string, maxPages int) (text string, usedPoppler bool, err error) {
	if maxPages <= 0 {
		maxPages = 60
	}
	if maxPages > 500 {
		maxPages = 500
	}
	if bin, lookErr := exec.LookPath("pdftotext"); lookErr == nil {
		pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()

		cmd := exec.CommandContext(pctx, bin, "-layout", "-enc", "UTF-8", "-nopgbrk", "-l", strconv.Itoa(maxPages), pdfPath, "-")
		cmd.Env = sanitizedPopplerEnv()
		cmd.Stderr = io.Discard
		stdout, pipeErr := cmd.StdoutPipe()
		if pipeErr == nil {
			if startErr := cmd.Start(); startErr == nil {
				out, readErr := io.ReadAll(io.LimitReader(stdout, maxPDFTextOutputBytes+1))
				capped := false
				if len(out) > maxPDFTextOutputBytes {
					capped = true
					out = out[:maxPDFTextOutputBytes]
					cancel()
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
				}
				waitErr := cmd.Wait()
				if readErr == nil && (waitErr == nil || capped) {
					cleaned := cleanPDFText(string(out))
					if cleaned == "" {
						return "", true, errors.New("PDF contains no extractable text (scanned image PDF)")
					}
					return cleaned, true, nil
				}
			}
		}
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
	text, err = extractPDFTextPureGo(ctx, buf, maxPages)
	return text, false, err
}

// ExtractPDFText extracts UTF-8 text from `pdfBytes` up to `maxPages` (default 60).
// When `pdftotext` (`poppler-utils`) is installed, it streams `pdfBytes` directly over stdin into `pdftotext -layout`
// (zero temporary files on disk). On distroless Lite nodes without `pdftotext`, the built-in reader
// (package pdftext) does the work.
func ExtractPDFText(ctx context.Context, pdfBytes []byte, maxPages int) (text string, usedPoppler bool, err error) {
	if !IsPDFBytes(pdfBytes) {
		return "", false, errors.New("payload does not start with %PDF- magic header")
	}
	if maxPages <= 0 {
		maxPages = 60
	}
	if maxPages > 500 {
		maxPages = 500
	}

	if bin, lookErr := exec.LookPath("pdftotext"); lookErr == nil {
		pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		cmd := exec.CommandContext(pctx, bin, "-layout", "-enc", "UTF-8", "-nopgbrk", "-l", strconv.Itoa(maxPages), "-", "-")
		cmd.Env = sanitizedPopplerEnv()
		cmd.Stdin = bytes.NewReader(pdfBytes)
		cmd.Stderr = io.Discard
		stdout, pipeErr := cmd.StdoutPipe()
		if pipeErr == nil {
			if startErr := cmd.Start(); startErr == nil {
				out, readErr := io.ReadAll(io.LimitReader(stdout, maxPDFTextOutputBytes+1))
				capped := false
				if len(out) > maxPDFTextOutputBytes {
					capped = true
					out = out[:maxPDFTextOutputBytes]
					cancel()
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
				}
				waitErr := cmd.Wait()
				if readErr == nil && (waitErr == nil || capped) {
					cleaned := cleanPDFText(string(out))
					return cleaned, true, nil
				}
			}
		}
	}

	text, err = extractPDFTextPureGo(ctx, pdfBytes, maxPages)
	return text, false, err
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
func extractPDFTextPureGo(ctx context.Context, pdfBytes []byte, maxPages int) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text, err = "", errors.New("the PDF is damaged")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	text, err = pdftext.Text(ctx, pdfBytes, maxPages)
	if text = cleanPDFText(text); err == nil && text == "" {
		err = pdftext.ErrNoText
	}
	return text, err
}

func cleanPDFText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	blankRun := 0
	for _, l := range lines {
		trimmed := strings.TrimRight(l, " \t")
		if strings.TrimSpace(trimmed) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, trimmed)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
