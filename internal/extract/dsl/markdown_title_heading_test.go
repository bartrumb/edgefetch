package dsl

import (
	"strings"
	"testing"
)

func TestFirstMarkdownH1IsTheTitleHeadingNearTheTop(t *testing.T) {
	for name, tc := range map[string]struct{ md, want string }{
		"plain":                        {"# Project\n\ntext", "Project"},
		"after badges and a logo":      {"![logo](l.png)\n\n[![ci](b.svg)](ci)\n[![npm](n.svg)](npm)\n\n# Project\n\ntext", "Project"},
		"after a short introduction":   {"Intro text.\n\n# Project\n\n## Usage", "Project"},
		"indented up to three spaces":  {"   # Project\n", "Project"},
		"comment in a backtick fence":  {"Intro text.\n\n```bash\n# install dependencies\nnpm i\n```\n\n## Usage\n\ntext", ""},
		"comment in a tilde fence":     {"~~~sh\n# build\n~~~\n", ""},
		"comment in an unclosed fence": {"Intro.\n\n```\n# not a heading\n", ""},
		"longer fence closed by same":  {"````md\n```\n# still code\n```\n````\n\n# Project\n", "Project"},
		"heading after a fence":        {"```sh\n# comment\n```\n\n# Project\n", "Project"},
		"after a deeper heading":       {"[![badge](x)](y)\n\nA small library.\n\n#### Note\n\ntext\n\n# License\n\nMIT", ""},
		"after an H2":                  {"## Usage\n\n# Real Title\n", ""},
		"after a setext title":         {"Setext Title\n============\n\n# Changelog\n", ""},
		"after a setext H2":            {"Overview\n---\n\n# Changelog\n", ""},
		"rule is not a setext heading": {"Intro.\n\n---\n\n# Project\n", "Project"},
		"far down the document":        {strings.Repeat("More prose.\n\n", 200) + "# License\n\nMIT", ""},
		"hash without a space":         {"#hashtag\n\n# Project\n", "Project"},
		"four spaces is code":          {"    # comment\n\n## Usage\n", ""},
		"empty heading is skipped":     {"#\n\n# Project\n", "Project"},
		"crlf fence":                   {"```\r\n# c\r\n```\r\n\r\n# Project\r\n", "Project"},
	} {
		if got := firstMarkdownH1(tc.md); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	lead := strings.Repeat("Paragraph.\n\n", maxMarkdownTitleLeadBlocks)
	if got := firstMarkdownH1(lead + "# Project\n"); got != "Project" {
		t.Errorf("an H1 after %d blocks must count, got %q", maxMarkdownTitleLeadBlocks, got)
	}
	if got := firstMarkdownH1(lead + "One more.\n\n# Section\n"); got != "" {
		t.Errorf("an H1 after more than %d blocks is a section, got %q", maxMarkdownTitleLeadBlocks, got)
	}
}

func TestMarkdownCardTitleIgnoresCodeCommentsAndLateHeadings(t *testing.T) {
	for name, md := range map[string]string{
		"code comment":    "Intro text.\n\n```bash\n# install dependencies\nnpm i\n```\n\n## Usage\n\ntext",
		"late heading":    "[![badge](x)](y)\n\nA small library.\n\n#### Note\n\ntext\n\n" + strings.Repeat("More prose.\n\n", 200) + "# License\n\nMIT",
		"in front matter": "---\nlicense: mit\n---\n\nIntro.\n\n```py\n# comment\n```\n",
	} {
		doc := formatYAMLFrontmatterCard(md, "owner/repo", nil)
		if doc.Title != "owner/repo" || !strings.HasPrefix(doc.Markdown, "# owner/repo\n") {
			t.Errorf("%s: title=%q markdown starts %q", name, doc.Title, doc.Markdown[:min(40, len(doc.Markdown))])
		}
	}
	doc := formatYAMLFrontmatterCard("![logo](l.png)\n\n# Zustand\n\nState.", "pmndrs/zustand", nil)
	if doc.Title != "Zustand" {
		t.Errorf("title=%q, want the document's own H1", doc.Title)
	}
}
