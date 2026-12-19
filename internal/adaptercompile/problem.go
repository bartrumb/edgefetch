package adaptercompile

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// File is one YAML file, parsed by hub/scripts/compile-adapters.mjs.
type File struct {
	// Label names the file in messages: "adapters/jobs/acme/adapter.yaml".
	Label string `json:"label"`
	// Path is the file's path from the repository root.
	Path string `json:"path"`
	// Category and ID are the names of the adapter's directories, which the manifest must repeat.
	Category string `json:"category,omitempty"`
	ID       string `json:"id,omitempty"`
	// Manifest is the file's content.
	Manifest rawJSON `json:"manifest"`
	// Positions maps a path such as "routes[0].twin" to the line and column of its key and of its value.
	Positions map[string][4]int `json:"positions,omitempty"`
}

// rawJSON keeps the bytes it was decoded from.
type rawJSON []byte

func (r *rawJSON) UnmarshalJSON(b []byte) error {
	*r = append((*r)[:0], b...)
	return nil
}

// problem is one thing wrong with a manifest.
type problem struct {
	path string
	// key is the unknown or misplaced key of the object at path, when the problem is the key and not a value.
	key string
	msg string
}

// problems collects what is wrong with one file.
type problems struct {
	file File
	list []problem
}

// maxProblems is how many problems of one file are reported.
const maxProblems = 20

func (p *problems) add(path, format string, args ...any) {
	if len(p.list) < maxProblems {
		p.list = append(p.list, problem{path: path, msg: fmt.Sprintf(format, args...)})
	}
}

func (p *problems) addKey(path, key, format string, args ...any) {
	if len(p.list) < maxProblems {
		p.list = append(p.list, problem{path: path, key: key, msg: fmt.Sprintf(format, args...)})
	}
}

func (p *problems) any() bool { return len(p.list) > 0 }

// lines renders the problems as "file:line:column: path: message".
func (p *problems) lines() []string {
	var out []string
	for _, pr := range p.list {
		where := p.file.Label
		if line, col := p.position(pr); line > 0 {
			where = fmt.Sprintf("%s:%d:%d", where, line, col)
		}
		if pr.path != "" && pr.key == "" {
			where += ": " + pr.path
		}
		out = append(out, where+": "+pr.msg)
	}
	return out
}

// position finds the line and column of a problem, or those of the nearest enclosing value.
func (p *problems) position(pr problem) (line, col int) {
	if pr.key != "" {
		if at, ok := p.file.Positions[joinPath(pr.path, pr.key)]; ok {
			return at[0], at[1]
		}
	}
	for path := pr.path; path != ""; path = parentPath(path) {
		if at, ok := p.file.Positions[path]; ok {
			return at[2], at[3]
		}
	}
	return 0, 0
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func parentPath(path string) string {
	if i := strings.LastIndexAny(path, ".["); i > 0 {
		return path[:i]
	}
	return ""
}

var (
	engineManifestPrefix = regexp.MustCompile(`^manifest "[^"]*":? ?|^manifest\.?`)
	engineRoutePath      = regexp.MustCompile(`^(route|htmlRoute) (\d+)[ .:]*`)
	enginePath           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z0-9_-]+|\[[0-9]+\])*`)
)

// addEngineError records an error of the Go validators, which name a place as `manifest "x" route 3 dslV2.vars.title:`.
func (p *problems) addEngineError(root *object, err error) {
	msg := engineManifestPrefix.ReplaceAllString(err.Error(), "")
	path := ""
	if m := engineRoutePath.FindStringSubmatch(msg); m != nil {
		path = m[1] + "s[" + m[2] + "]"
		if m[1] == "route" && !root.has("routes") {
			path = "" // the route that the top-level match and twin stand for
		}
		msg = msg[len(m[0]):]
	}
	// The validators name a key of the twin without saying that it is in the twin, and a domain by its text.
	rest := enginePath.FindString(msg)
	for _, parent := range []string{path, joinPath(path, "twin")} {
		if place := p.knownPath(joinPath(parent, rest)); rest != "" && len(place) > len(parent) {
			p.add(place, "%s", msg)
			return
		}
	}
	for i, d := range root.texts("domains") {
		if strings.Contains(msg, "domain "+strconv.Quote(d)) || strings.Contains(msg, "wildcard "+strconv.Quote(d)) {
			p.add(indexed("domains", i), "%s", msg)
			return
		}
	}
	p.add(path, "%s", msg)
}

// knownPath cuts path back to the longest part that the file has.
func (p *problems) knownPath(path string) string {
	for ; path != ""; path = parentPath(path) {
		if _, ok := p.file.Positions[path]; ok {
			return path
		}
	}
	return ""
}

// indexed returns the path of item i of the list at path.
func indexed(path string, i int) string { return fmt.Sprintf("%s[%d]", path, i) }
