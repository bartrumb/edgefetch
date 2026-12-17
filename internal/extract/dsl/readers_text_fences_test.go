package dsl

import "testing"

func TestNormalizeBlankLineBeforeFences(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"no fences", "a\nb", "a\nb"},
		{"fence after paragraph", "Run:\n```sh\nls\n```\nafter", "Run:\n\n```sh\nls\n```\nafter"},
		{"already blank", "Run:\n\n```\nx\n```", "Run:\n\n```\nx\n```"},
		{"fence at start", "```\nx\n```", "```\nx\n```"},
		{"tilde fence", "Text\n~~~json\n{}\n~~~", "Text\n\n~~~json\n{}\n~~~"},
		{"fence-like lines inside a fence are untouched", "Doc:\n````md\ntext\n```\ninner\n```\n````", "Doc:\n\n````md\ntext\n```\ninner\n```\n````"},
		{"two fences", "A:\n```\n1\n```\nB:\n```\n2\n```", "A:\n\n```\n1\n```\nB:\n\n```\n2\n```"},
		{"four-space indent is not a fence", "Text\n    ```\ncode", "Text\n    ```\ncode"},
		{"backtick info with a backtick is not a fence", "Text\n``` a`b\nx", "Text\n``` a`b\nx"},
		{"inline triple backticks are not a fence", "Use ```x``` inline", "Use ```x``` inline"},
		{"CRLF", "Run:\r\n```\r\nx\r\n```", "Run:\n\n```\nx\n```"},
	}
	for _, tc := range cases {
		if got := normalizeBlankLineBeforeFences(tc.in); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// Readers that do not opt in see the body unchanged.
func TestTextSourceBlankLineBeforeFencesIsOptIn(t *testing.T) {
	body := "# T\n\nRun:\n```sh\nls\n```\n"
	off, ok := readTextSource(Input{Body: body}, &TextSourceSpec{}, EmitSpec{}, nil)
	if !ok || off.directDoc == nil {
		t.Fatalf("plain read failed: %+v", off)
	}
	on, ok := readTextSource(Input{Body: body}, &TextSourceSpec{BlankLineBeforeFences: true}, EmitSpec{}, nil)
	if !ok || on.directDoc == nil {
		t.Fatalf("opt-in read failed: %+v", on)
	}
	if off.directDoc.Markdown == on.directDoc.Markdown {
		t.Fatalf("opt-in should differ from the default:\n%s", on.directDoc.Markdown)
	}
	plainWant, _ := readTextSource(Input{Body: body}, nil, EmitSpec{}, nil)
	if plainWant.directDoc.Markdown != off.directDoc.Markdown {
		t.Fatalf("an empty spec must match a nil spec")
	}
}
