package dsl

import (
	"strconv"
	"strings"
)

// `cssHtmlToMdQuotes` on a `selectAll` field: forum posts hold quotes of other posts. The converter writes a
// `<blockquote>` as one line, so here each quote is converted on its own and put back as `> ` lines where it stood.
// Members type the text of these containers, so "[a](https://...)" typed as text does not become a link.
//
// hub/scripts/adapter-schema-and-docs.mjs mirrors the validation rule.

const (
	// maxQuotesPerField bounds the conversions one field may ask for; further quotes stay with the text around them.
	maxQuotesPerField = 24
	// maxQuoteDepth bounds quotes in quotes.
	maxQuoteDepth = 4
	// quoteTokenPrefix starts the word that holds the place of a quote during the conversion. A container whose text has
	// this word itself is converted without the option.
	quoteTokenPrefix = "efquoteblock"
)

// markdownWithQuotes returns "" when the option cannot apply to the container; the caller then converts it as usual.
func (n *htmlNode) markdownWithQuotes(selector string, exclude []string, hctx *htmlReadContext) string {
	target := n
	if selector != "" && selector != ":scope" {
		target = n.first(selector)
	}
	if target == nil || target.node == nil {
		return ""
	}
	skip := make(map[*domNodeDOM]bool)
	for _, ex := range exclude {
		for _, hit := range target.selectNodes(ex, maxSelectLimitDOM) {
			if hit.node != target.node {
				skip[hit.node] = true
			}
		}
	}
	if !chargeSerializeBudgetDOM(target.node.children, target.budget) || strings.Contains(target.text(), quoteTokenPrefix) {
		return ""
	}
	left := maxQuotesPerField
	return quotesToMarkdown(target, skip, hctx, maxQuoteDepth, &left)
}

func quotesToMarkdown(n *htmlNode, skip map[*domNodeDOM]bool, hctx *htmlReadContext, depth int, left *int) string {
	replace := make(map[*domNodeDOM]string)
	var quotes []*htmlNode
	if depth > 0 {
		for _, q := range n.selectNodes("blockquote", maxQuotesPerField) {
			if *left > 0 && outermostQuote(q.node, n.node) {
				*left--
				replace[q.node] = "<p>" + quoteTokenPrefix + strconv.Itoa(len(quotes)) + "x</p>"
				quotes = append(quotes, q)
			}
		}
	}
	md, links := hctx.htmlToMD(serializeNodesReplaceDOM(n.node.children, skip, replace, true), hctx.baseURL)
	hctx.addFieldLinks(links)
	for i, q := range quotes {
		token := quoteTokenPrefix + strconv.Itoa(i) + "x"
		before, after, found := strings.Cut(md, token)
		if !found {
			continue // inside an excluded element
		}
		body := fencesToCodeSpans(quotesToMarkdown(q, skip, hctx, depth-1, left))
		lineStart := before[strings.LastIndexByte(before, '\n')+1:]
		if strings.Trim(lineStart, " ") == "" && (after == "" || after[0] == '\n') {
			body = quoteLines(body)
		} else {
			body = strings.Join(strings.Fields(body), " ") // in a list item or a table cell
			if strings.HasPrefix(lineStart, "|") {
				body = strings.ReplaceAll(strings.ReplaceAll(body, `\|`, "|"), "|", `\|`)
			}
		}
		if body == "" {
			after = strings.TrimLeft(after, "\n")
		}
		md = before + body + after
	}
	return strings.TrimSpace(md)
}

// outermostQuote reports whether no other quote stands between q and root.
func outermostQuote(q, root *domNodeDOM) bool {
	for p := q.parent; p != nil && p != root; p = p.parent {
		if p.name == "blockquote" {
			return false
		}
	}
	return true
}

func quoteLines(md string) string {
	if md == "" {
		return ""
	}
	lines := strings.Split(md, "\n")
	for i, l := range lines {
		if l = strings.TrimRight(l, " \t\r"); l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// fencesToCodeSpans writes each line of a fenced block as a code span. The sanitizer trusts a fence only outside
// quotes and lists: it escapes the fence lines in a quote and then reads the code as prose.
func fencesToCodeSpans(md string) string {
	if !strings.Contains(md, "```") && !strings.Contains(md, "~~~") {
		return md
	}
	lines := strings.Split(md, "\n")
	out := lines[:0]
	var fenceCh byte
	fenceLen := 0
	for _, line := range lines {
		ch, n, rest, ok := parseFenceRun(line)
		switch {
		case fenceLen == 0 && ok && (ch == '~' || !strings.Contains(rest, "`")):
			fenceCh, fenceLen = ch, n
		case fenceLen > 0 && ok && ch == fenceCh && n >= fenceLen && strings.TrimSpace(rest) == "":
			fenceLen = 0
		case fenceLen > 0 && strings.TrimSpace(line) != "":
			out = append(out, codeSpanLine(line))
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// codeSpanLine keeps the indentation inside the span and uses more backticks than the line has in a row.
func codeSpanLine(line string) string {
	longest, run := 0, 0
	for i := 0; i < len(line); i++ {
		if line[i] != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	line = strings.TrimRight(line, " \t\r")
	if longest > 0 {
		line = " " + line + " "
	}
	ticks := strings.Repeat("`", longest+1)
	return ticks + line + ticks
}
