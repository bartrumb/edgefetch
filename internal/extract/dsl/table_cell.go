package dsl

import (
	"strings"
	"unicode/utf8"
)

const (
	// maxLinkCellTargetBytes is the longest link target a table cell keeps; it equals the length limit of a public URL.
	maxLinkCellTargetBytes = 2048
	// maxCellTargetsBytes bounds all link targets of one cell together. Links past it keep only their label.
	maxCellTargetsBytes = 4096
	// maxCellTokenBytes bounds how far one link or code span of a cell may reach.
	maxCellTokenBytes = 4096
)

type cellTokenKind int

const (
	cellText cellTokenKind = iota
	cellCode
	cellLink
	cellURL
)

// cellToken is the part s[start:end] of a cell that must not be cut at an arbitrary byte.
type cellToken struct {
	kind       cellTokenKind
	end        int
	label, url string // cellLink only
	width      int    // what the token adds to the cell's length; a link counts only its label
}

func utf16Width(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n++
		}
		n++
	}
	return n
}

// cellLinkAt reads `[label](target)` or `![alt](target)` at s[i:].
func cellLinkAt(s string, i int) (cellToken, bool) {
	open := i
	if s[open] == '!' {
		open++
	}
	if open >= len(s) || s[open] != '[' {
		return cellToken{}, false
	}
	limit := minInt(len(s), open+maxCellTokenBytes)
	depth, mid := 0, -1
	for j := open; j < limit; j++ {
		switch s[j] {
		case '\\':
			j++
			continue
		case '[':
			depth++
		case ']':
			depth--
		}
		if depth == 0 {
			mid = j
			break
		}
	}
	if mid < 0 || mid+1 >= len(s) || s[mid+1] != '(' {
		return cellToken{}, false
	}
	limit = minInt(len(s), mid+2+maxCellTokenBytes)
	parens := 1
	for j := mid + 2; j < limit; j++ {
		switch s[j] {
		case ' ', '<', '>':
			return cellToken{}, false
		case '\\':
			j++
		case '(':
			parens++
		case ')':
			parens--
			if parens == 0 {
				tok := cellToken{kind: cellLink, end: j + 1, label: s[open+1 : mid], url: s[mid+2 : j]}
				tok.width = utf16Width(tok.label)
				return tok, true
			}
		}
	}
	return cellToken{}, false
}

func nextCellToken(s string, i int) cellToken {
	switch c := s[i]; {
	case c == '\\' && i+1 < len(s) && s[i+1] < utf8.RuneSelf:
		return cellToken{end: i + 2, width: 2}
	case c == '`':
		run := i
		for run < len(s) && s[run] == '`' {
			run++
		}
		ticks := s[i:run]
		window := s[run:minInt(len(s), run+maxCellTokenBytes)]
		if rel := strings.Index(window, ticks); len(ticks) <= 3 && rel > 0 && !strings.HasPrefix(window[rel+len(ticks):], "`") {
			end := run + rel + len(ticks)
			return cellToken{kind: cellCode, end: end, width: utf16Width(s[i:end])}
		}
		return cellToken{end: run, width: run - i}
	case c == '[' || c == '!':
		if tok, ok := cellLinkAt(s, i); ok {
			return tok
		}
	case c == 'h' && (strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://")):
		end := strings.IndexAny(s[i:], " <>")
		if end < 0 {
			end = len(s) - i
		}
		return cellToken{kind: cellURL, end: i + end, width: utf16Width(s[i : i+end])}
	}
	r, size := utf8.DecodeRuneInString(s[i:])
	w := 1
	if r > 0xFFFF {
		w = 2
	}
	return cellToken{end: i + size, width: w}
}

// CutTableCell shortens a one-line Markdown table cell to maxLen characters and marks the cut with "…". The cut never
// leaves broken markup: a link is counted by its label and keeps its whole target (its label is cut instead), a code
// span is closed, and a bare URL is kept whole. A target longer than a public URL may be is dropped.
func CutTableCell(cell string, maxLen int) string {
	if maxLen < 2 || utf8.RuneCountInString(cell) <= maxLen {
		return cell
	}
	if !strings.ContainsAny(cell, "[]\\`") && !strings.Contains(cell, "http://") && !strings.Contains(cell, "https://") {
		return TruncateProseUTF16WordEllipsis(cell, maxLen)
	}
	var sb strings.Builder
	room := maxLen - 1 // the rest is for "…"
	used, targets, safeFloor := 0, 0, 0
	cut, haveCut := "", false
	for i := 0; i < len(cell); {
		tok := nextCellToken(cell, i)
		text := cell[i:tok.end]
		if tok.kind == cellLink {
			targets += len(tok.url)
			if tok.url == "" || len(tok.url) > maxLinkCellTargetBytes || targets > maxCellTargetsBytes {
				text, tok.url = tok.label, ""
			}
		}
		if !haveCut && used+tok.width > room {
			haveCut = true
			left := room - used
			switch {
			case tok.kind == cellURL && tok.end-i <= maxLinkCellTargetBytes:
				if tok.end == len(cell) {
					return sb.String() + text
				}
				return sb.String() + text + " …"
			case tok.kind == cellLink && left > 0:
				label := CutTableCell(tok.label, left+1)
				if label == tok.label {
					cut = sb.String() + text + "…"
				} else if tok.url == "" {
					cut = sb.String() + label
				} else {
					cut = sb.String() + cell[i:i+strings.IndexByte(text, '[')+1] + label + "](" + tok.url + ")"
				}
			case tok.kind == cellCode && left > 8:
				ticks := text[:len(text)-len(strings.TrimLeft(text, "`"))] // at most 3
				cut = sb.String() + ticks + sliceUTF16UnitsMax(text[len(ticks):], left-2*len(ticks)) + ticks + "…"
			default:
				prefix := sb.String()
				if tok.kind == cellText && maxLen >= 24 && len(prefix) > safeFloor {
					nextWS := cell[i] == ' ' || cell[i] == '\t' || cell[i] == '\n'
					isEscape := cell[i] == '\\' && tok.end-i == 2
					tail := prefix[safeFloor:]
					if !nextWS && !isEscape && len(tail) > 0 && tail[len(tail)-1] != ' ' && tail[len(tail)-1] != '\t' && tail[len(tail)-1] != '\n' {
						btMax := maxLen - 1
						if maxLen == 24 {
							btMax = 24
						}
						tail = trimTruncatedToWordBoundary(tail, btMax)
					}
					prefix = prefix[:safeFloor] + strings.TrimRight(tail, " \t\n")
				}
				cut = prefix + "…"
			}
		}
		used += tok.width
		if used > maxLen {
			return cut
		}
		sb.WriteString(text)
		if tok.kind != cellText || (cell[i] == '\\' && tok.end-i == 2) {
			safeFloor = sb.Len()
		}
		i = tok.end
	}
	return sb.String()
}
