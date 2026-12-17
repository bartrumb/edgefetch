package dsl

import "strings"

// normalizeBlankLineBeforeFences inserts a blank line before every opening fenced-code line (``` or ~~~, at most
// three spaces of indent) that directly follows a non-blank line outside a fence. CommonMark lets a fence interrupt a
// paragraph, but the fail-closed Markdown sanitizer only trusts a fence after a blank line and escapes the rest, so
// README-style "...as follows:\n```" blocks would otherwise come out as escaped text. Lines inside a fence, closing
// fences and everything else are unchanged; CRLF is normalized to LF.
func normalizeBlankLineBeforeFences(md string) string {
	if !strings.Contains(md, "```") && !strings.Contains(md, "~~~") {
		return md
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines)+8)
	var fenceCh byte
	fenceLen := 0
	prevBlank := true
	for _, line := range lines {
		if fenceLen > 0 {
			if ch, n, rest, ok := parseFenceRun(line); ok && ch == fenceCh && n >= fenceLen && strings.TrimSpace(rest) == "" {
				fenceLen = 0
			}
			out = append(out, line)
			prevBlank = false
			continue
		}
		if ch, n, rest, ok := parseFenceRun(line); ok && (ch == '~' || !strings.Contains(rest, "`")) {
			if !prevBlank {
				out = append(out, "")
			}
			fenceCh, fenceLen = ch, n
			out = append(out, line)
			prevBlank = false
			continue
		}
		out = append(out, line)
		prevBlank = strings.TrimSpace(line) == ""
	}
	return strings.Join(out, "\n")
}

// parseFenceRun reports whether line starts (after at most three spaces) with a run of at least three backticks or
// tildes, returning the fence character, the run length and the rest of the line.
func parseFenceRun(line string) (ch byte, n int, rest string, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, "", false
	}
	ch = line[i]
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	if j-i < 3 {
		return 0, 0, "", false
	}
	return ch, j - i, line[j:], true
}
