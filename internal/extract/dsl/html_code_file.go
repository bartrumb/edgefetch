package dsl

import (
	"strconv"
	"strings"
)

// maxCodeFileLines bounds the lines `cssAllText.codeFile` reads from one file.
const maxCodeFileLines = 2000

// validateCodeFile is mirrored by validateSelectAllStructuredFieldsV2 in hub/scripts/adapter-schema-and-docs.mjs.
func validateCodeFile(ca CSSAllTextSpec) string {
	switch {
	case ca.CodeFile == "":
		return ""
	case strings.TrimSpace(ca.CodeFile) == "" || len(ca.CodeFile) > 256:
		return "codeFile must be 1..256 bytes"
	case ca.Limit < 0 || ca.Limit > maxCodeFileLines:
		return "limit must be 0.." + strconv.Itoa(maxCodeFileLines) + " with codeFile"
	case ca.Join != "" || ca.Dedupe != nil:
		return "codeFile cannot be combined with join or dedupe"
	}
	return ""
}

// codeFileFence returns "" when no line matches or every line is blank.
func (n *htmlNode) codeFileFence(ca CSSAllTextSpec) string {
	limit := ca.Limit
	if limit <= 0 || limit > maxCodeFileLines {
		limit = maxCodeFileLines
	}
	var sb strings.Builder
	for _, line := range n.selectNodes(ca.Selector, limit) {
		if line.node == nil || line.budget == nil {
			continue
		}
		// The site writes an empty line as a lone newline.
		sb.WriteString(strings.TrimRight(strings.Trim(computeRawNodeTextCachedDOM(line.node, line.budget), "\r\n"), " \t"))
		sb.WriteByte('\n')
	}
	if strings.TrimSpace(sb.String()) == "" {
		return ""
	}
	lang, _ := detectFenceLang(strings.TrimSpace(n.text(ca.CodeFile)))
	return safeCodeFence(sb.String(), lang)
}
