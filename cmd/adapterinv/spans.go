package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// entrySpan is one Go entry point's 1-based inclusive line span, as printed by `adapterinv --spans-json`.
type entrySpan struct {
	File      string `json:"file"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
}

// spansJSON is the `--spans-json` output: entry-point id -> span. Map keys marshal sorted, so output is stable.
type spansJSON struct {
	EntryPoints map[string]entrySpan `json:"entryPoints"`
}

// writeEntrySpansJSON resolves line spans for every entry point in the committed (span-free) INVENTORY.json with
// extract.GoEntrySpanResolver and writes them as JSON. It skips the full inventory build, so the hub's README
// `#L` link tooling can call it on every `adapter:compile`/`adapter:check` without duplicating the Go scanner in JS.
// Entry points that no longer resolve (e.g. a renamed func before adapterinv is rerun) are reported on stderr and
// omitted, so their README rows simply lose the line link.
func writeEntrySpansJSON(repoRoot, inventoryPath string, stdout, stderr io.Writer) error {
	raw, err := os.ReadFile(inventoryPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inventoryPath, err)
	}
	var inv struct {
		EntryPoints []struct {
			ID       string `json:"id"`
			File     string `json:"file"`
			Function string `json:"function"`
		} `json:"entryPoints"`
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		return fmt.Errorf("parse %s: %w", inventoryPath, err)
	}
	r := extract.NewGoEntrySpanResolver(repoRoot)
	out := spansJSON{EntryPoints: make(map[string]entrySpan, len(inv.EntryPoints))}
	var missing []string
	for _, ep := range inv.EntryPoints {
		start, end := r.Resolve(ep.File, ep.Function)
		if start <= 0 {
			missing = append(missing, ep.ID)
			continue
		}
		out.EntryPoints[ep.ID] = entrySpan{File: ep.File, StartLine: start, EndLine: end}
	}
	if len(missing) > 0 {
		fmt.Fprintf(stderr, "adapterinv: no Go span for %d entry point(s) (rerun `go run ./cmd/adapterinv`?): %s\n",
			len(missing), strings.Join(missing, ", "))
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(b, '\n'))
	return err
}
