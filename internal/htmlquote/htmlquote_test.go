package htmlquote

import "testing"

func TestOpensValue(t *testing.T) {
	for _, c := range []struct {
		src  string
		at   int
		want bool
	}{
		{`<a b="`, 5, true},
		{"<a b = \n\t'", 9, true},
		{`<a b="c" "`, 9, false},
		{`<a b=""`, 6, false},
		{`<a "`, 3, false},
		{`<a b=c"`, 6, false},
		{`"`, 0, false},
		{`  "`, 2, false},
	} {
		if got := OpensValue(c.src, c.at); got != c.want {
			t.Errorf("OpensValue(%q, %d) = %v", c.src, c.at, got)
		}
	}
}
