// Package adaptercompile checks every site adapter and search provider and writes the files generated from them.
//
// hub/scripts/compile-adapters.mjs reads the YAML, because Go's standard library has no YAML parser, and sends the
// parsed files here through cmd/adaptercompile. Released programs do not import this package.
package adaptercompile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// Input is what hub/scripts/compile-adapters.mjs sends.
type Input struct {
	Adapters  []File `json:"adapters"`
	Providers []File `json:"providers"`
	// ValidateOnly checks the files and generates nothing.
	ValidateOnly bool `json:"validateOnly"`
}

// Output is a generated file, with its path from the repository root.
type Output struct {
	Path    string
	Content []byte
	// untracked files are not in the repository, so a check refreshes them instead of reporting a difference.
	untracked bool
}

// Invalid lists everything wrong with the files, one message per line.
type Invalid []string

func (e Invalid) Error() string { return strings.Join(e, "\n") }

// Compile checks all files and returns what is generated from them. The adapters are in the repository at root, and the
// Go code that they can name with `uses:` is in the one at source; only tests use two different ones.
func Compile(root, source string, in Input) ([]Output, error) {
	// The order decides which of two adapters is told that a host is taken, and the order in compiled.json.
	adapters := slices.Clone(in.Adapters)
	slices.SortStableFunc(adapters, func(a, b File) int { return compareNames(sortName(a), sortName(b)) })

	var fmts formatters
	if source != "" {
		var err error
		fmts, err = readFormatters(source)
		if err != nil {
			return nil, err
		}
	}

	var bad Invalid
	var claims extract.ManifestClaims
	manifests := make([]*object, len(adapters))
	for i, f := range adapters {
		p := &problems{file: f}
		manifests[i] = p.checkManifest(root, fmts, &claims)
		bad = append(bad, p.lines()...)
	}
	for _, f := range in.Providers {
		p := &problems{file: f}
		p.checkProvider()
		bad = append(bad, p.lines()...)
	}
	if len(bad) > 0 {
		return nil, bad
	}
	if in.ValidateOnly {
		return nil, nil
	}

	if source == "" {
		var err error
		fmts, err = readFormatters(source)
		if err != nil {
			return nil, err
		}
	}
	schema, err := buildSchema(fmts)
	if err != nil {
		return nil, err
	}
	compiled := joinManifests(`{"version":2,"manifests":[`, adapters)
	var providers bytes.Buffer
	if err := json.Indent(&providers, joinManifests(`{"version":1,"providers":[`, in.Providers), "", "  "); err != nil {
		return nil, err
	}
	out := []Output{
		{Path: "internal/extract/manifests/compiled.json", Content: compiled},
		{Path: "hub/src/generated/compiled.json", Content: compiled, untracked: true},
		{Path: "docs/adapters/adapter.schema.json", Content: schema},
		{Path: "internal/websearch/providers/compiled.json", Content: providers.Bytes()},
	}
	for i, a := range adapters {
		if a.ID != "" {
			path := strings.TrimSuffix(a.Path, "adapter.yaml") + "README.md"
			out = append(out, Output{Path: path, Content: []byte(renderReadme(root, manifests[i], fmts))})
		}
	}
	return out, nil
}

// sortName is the manifest's id with ".yaml", which puts "shopify-hydrogen" before "shopify".
func sortName(f File) string {
	var m struct {
		ID any `json:"id"`
	}
	if json.Unmarshal(f.Manifest, &m) != nil || m.ID == nil {
		return f.Label + ".yaml"
	}
	return fmt.Sprint(m.ID) + ".yaml"
}

// joinManifests puts the manifests into one JSON list after head, byte for byte as they came.
func joinManifests(head string, files []File) []byte {
	var b bytes.Buffer
	b.WriteString(head)
	for i, f := range files {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(f.Manifest)
	}
	b.WriteString("]}\n")
	return b.Bytes()
}

// Write stores the outputs that changed.
func Write(root string, outputs []Output) error {
	for _, o := range outputs {
		if err := o.write(root); err != nil {
			return err
		}
	}
	return nil
}

// Check reports the outputs that differ from the files on disk.
func Check(root string, outputs []Output) error {
	var stale Invalid
	for _, o := range outputs {
		if o.untracked {
			if err := o.write(root); err != nil {
				return err
			}
		} else if !o.isCurrent(root) {
			stale = append(stale, o.Path+" is out of date. Run: npm run adapter:compile")
		}
	}
	if len(stale) > 0 {
		return stale
	}
	return nil
}

// isCurrent reports whether the file on disk has this content. Git may have checked it out with Windows line ends.
func (o Output) isCurrent(root string) bool {
	old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(o.Path)))
	return err == nil && bytes.Equal(bytes.ReplaceAll(old, []byte("\r\n"), []byte("\n")), o.Content)
}

func (o Output) write(root string) error {
	if o.isCurrent(root) {
		return nil
	}
	path := filepath.Join(root, filepath.FromSlash(o.Path))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, o.Content, 0o644)
}

// exists reports whether root has a file or directory at the given path parts.
func exists(root string, parts ...string) bool {
	_, err := os.Stat(filepath.Join(append([]string{root}, parts...)...))
	return !errors.Is(err, os.ErrNotExist)
}
