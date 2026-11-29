package classify

import (
	"math/rand"
	"strings"
	"testing"
)

// spaShellIDsReference is the original probe set: one strings.Contains per id value and quote style.
func spaShellIDsReference(lowerHTML string) int {
	found := 0
	for value, bit := range spaShellIDBitsCSGo {
		if strings.Contains(lowerHTML, `id="`+value+`"`) || strings.Contains(lowerHTML, `id='`+value+`'`) {
			found |= bit
		}
	}
	return found
}

func TestSpaShellIDsMatchesContainsProbes(t *testing.T) {
	fixed := []string{
		"", `id="root"`, `id='root'`, `id="root'`, `<div id="app"></div>`, `data-id="__next"`, `grid="root"`,
		`id=id="root"`, `id="id='app'"`, `id=""`, `id="`, `id='`, `id=`, `<div id="main"></div><div id='mount_0_0'>`,
		`id="portal-sprawl-loader" id="cr-portal-title"`, `id="application"`, `id="rootx"`, `id="xroot"`,
		strings.Repeat("<noscript>", 2000) + strings.Repeat("<script>", 2000),
	}
	for _, in := range fixed {
		if got, want := spaShellIDsCSGo(in), spaShellIDsReference(in); got != want {
			t.Fatalf("spaShellIDsCSGo(%q) = %b, want %b", in, got, want)
		}
	}

	rng := rand.New(rand.NewSource(7))
	pieces := []string{`id=`, `"`, `'`, `root`, `app`, `__next`, `main`, `mount_0_0`, `application`, ` `, `<div `, `>`, `x`}
	for iter := 0; iter < 30000; iter++ {
		var sb strings.Builder
		for n := rng.Intn(14); n > 0; n-- {
			sb.WriteString(pieces[rng.Intn(len(pieces))])
		}
		in := sb.String()
		if got, want := spaShellIDsCSGo(in), spaShellIDsReference(in); got != want {
			t.Fatalf("spaShellIDsCSGo(%q) = %b, want %b", in, got, want)
		}
	}
}
