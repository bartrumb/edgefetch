package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// GoEntrySpanResolver derives `file:start-end` spans for INVENTORY.json entry points from gofmt-formatted Go source.
// The committed docs/adapters/INVENTORY.json omits line spans (they churned on every unrelated Go edit), so
// consumers read them from the source instead: a top-level `func` spans from its `func` line to the first
// following column-0 `}`, and an inline `Fn[case:mode]` entry point spans its `case "mode"` clause (or
// `if ... == "mode" {` block) inside Fn. This is the single implementation: `adapter:where` uses it directly, and
// the hub's README `#L` link tooling gets the same spans from `go run ./cmd/adapterinv --spans-json`.
type GoEntrySpanResolver struct {
	repoRoot string
	lines    map[string][]string
}

var inlineCaseEntryRe = regexp.MustCompile(`^(.*)\[case:([^\]]+)\]$`)

// NewGoEntrySpanResolver returns a resolver that reads (and caches) Go files under repoRoot.
func NewGoEntrySpanResolver(repoRoot string) *GoEntrySpanResolver {
	return &GoEntrySpanResolver{repoRoot: repoRoot, lines: map[string][]string{}}
}

// Resolve returns the 1-based inclusive span of function (an INVENTORY.json `function` label) in the repo-relative
// file, or (0, 0) when the source or declaration is unavailable.
func (r *GoEntrySpanResolver) Resolve(file, function string) (int, int) {
	if r == nil || r.repoRoot == "" || file == "" || function == "" {
		return 0, 0
	}
	lines := r.fileLines(file)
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

func (r *GoEntrySpanResolver) fileLines(file string) []string {
	lines, ok := r.lines[file]
	if !ok {
		if b, err := os.ReadFile(filepath.Join(r.repoRoot, filepath.FromSlash(file))); err == nil {
			lines = strings.Split(string(b), "\n")
		}
		r.lines[file] = lines
	}
	return lines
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
