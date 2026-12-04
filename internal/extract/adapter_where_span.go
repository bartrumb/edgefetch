package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// goEntrySpanResolver derives `file:start-end` spans for INVENTORY.json entry points from gofmt-formatted Go source.
// The committed docs/adapters/INVENTORY.json omits line spans (they churned on every unrelated Go edit), so
// `adapter:where` reads them from the source instead: a top-level `func` spans from its `func` line to the first
// following column-0 `}`, and an inline `Fn[case:mode]` entry point spans its `case "mode"` clause (or
// `if ... == "mode" {` block) inside Fn. The same convention backs hub/scripts/go-entry-span.mjs for README links.
type goEntrySpanResolver struct {
	repoRoot string
	lines    map[string][]string
}

var inlineCaseEntryRe = regexp.MustCompile(`^(.*)\[case:([^\]]+)\]$`)

func newGoEntrySpanResolver(repoRoot string) *goEntrySpanResolver {
	return &goEntrySpanResolver{repoRoot: repoRoot, lines: map[string][]string{}}
}

// resolve returns the 1-based inclusive span, or (0, 0) when the source or declaration is unavailable.
func (r *goEntrySpanResolver) resolve(file, function string) (int, int) {
	if r == nil || r.repoRoot == "" || file == "" || function == "" {
		return 0, 0
	}
	lines, ok := r.lines[file]
	if !ok {
		if b, err := os.ReadFile(filepath.Join(r.repoRoot, filepath.FromSlash(file))); err == nil {
			lines = strings.Split(string(b), "\n")
		}
		r.lines[file] = lines
	}
	if lines == nil {
		return 0, 0
	}
	fnLabel, mode := function, ""
	if m := inlineCaseEntryRe.FindStringSubmatch(function); m != nil {
		fnLabel, mode = m[1], m[2]
	}
	if dot := strings.LastIndexByte(fnLabel, '.'); dot >= 0 {
		fnLabel = fnLabel[dot+1:]
	}
	start, end := goFuncSpan(lines, fnLabel)
	if start == 0 || mode == "" {
		return start, end
	}
	return goInlineModeSpan(lines, start, end, mode)
}

func goFuncSpan(lines []string, name string) (int, int) {
	re := regexp.MustCompile(`^func (\([^)]*\) )?` + regexp.QuoteMeta(name) + `[\[(]`)
	for i, line := range lines {
		if !re.MatchString(line) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == "}" {
				return i + 1, j + 1
			}
		}
		return 0, 0
	}
	return 0, 0
}

func goInlineModeSpan(lines []string, fnStart, fnEnd int, mode string) (int, int) {
	q := regexp.QuoteMeta(mode)
	caseRe := regexp.MustCompile(`^(\s*)case .*"` + q + `"\s*[,:]`)
	ifRe := regexp.MustCompile(`^(\s*)if .*== "` + q + `" \{$`)
	for i := fnStart; i < fnEnd; i++ {
		line := lines[i-1]
		if m := caseRe.FindStringSubmatch(line); m != nil {
			// gofmt aligns `case`, `default:` and the switch's closing `}` with the `switch` keyword.
			indent, last := m[1], i
			for j := i + 1; j < fnEnd; j++ {
				next := lines[j-1]
				if strings.HasPrefix(next, indent+"case ") || strings.HasPrefix(next, indent+"default:") || strings.HasPrefix(next, indent+"}") {
					break
				}
				if t := strings.TrimSpace(next); t != "" && !strings.HasPrefix(t, "//") {
					last = j
				}
			}
			return i, last
		}
		if m := ifRe.FindStringSubmatch(line); m != nil {
			for j := i + 1; j < fnEnd; j++ {
				if strings.HasPrefix(lines[j-1], m[1]+"}") {
					return i, j
				}
			}
			return 0, 0
		}
	}
	return 0, 0
}
