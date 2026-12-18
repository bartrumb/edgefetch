package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/adapter_calls holds calls the Worker makes about adapters: which API stands behind a URL, the rules for a
// site, which redirects of an API are trusted, and the text made from a reply or a page. The inputs are the odd cases
// that adapter fixtures do not have: URLs an adapter must leave alone, cut or hostile pages, and several extractors
// that claim one page. After an intended change, rewrite the answers and read the diff:
//
//	UPDATE_ADAPTER_CALLS=1 go test ./cmd/edgefetch-wasm -run TestAdapterCallGoldens

type adapterCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	// Raw is the page or reply that goes with the call, and Markdown the text the Worker already has for it.
	Raw      *string         `json:"raw,omitempty"`
	Markdown string          `json:"markdown,omitempty"`
	Want     json.RawMessage `json:"want"`
}

func runAdapterCall(op string, c adapterCall) (json.RawMessage, error) {
	var resp any
	var err error
	if c.Raw == nil {
		req, mErr := json.Marshal(map[string]any{"op": op, "payload": c.Args})
		if mErr != nil {
			return nil, mErr
		}
		resp, err = dispatchWasmRPC(req)
	} else {
		meta := map[string]any{}
		if err := json.Unmarshal(c.Args, &meta); err != nil {
			return nil, err
		}
		if op == "post_extract_html" {
			meta["htmlByteLen"] = len(*c.Raw)
		}
		req, mErr := json.Marshal(map[string]any{"op": op, "meta": meta})
		if mErr != nil {
			return nil, mErr
		}
		resp, err = dispatchWasmRawRPC(req, *c.Raw+c.Markdown)
	}
	if err != nil {
		resp = map[string]any{"error": err.Error()}
	}
	return marshalAdapterCallJSON(resp, "")
}

func marshalAdapterCallJSON(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func TestAdapterCallGoldens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "adapter_calls", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden files: %v", err)
	}
	update := os.Getenv("UPDATE_ADAPTER_CALLS") != ""
	for _, file := range files {
		op := strings.TrimSuffix(filepath.Base(file), ".json")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var calls []adapterCall
		if err := json.Unmarshal(data, &calls); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for i, c := range calls {
			t.Run(fmt.Sprintf("%s/%s", op, c.Name), func(t *testing.T) {
				got, err := runAdapterCall(op, c)
				if err != nil {
					t.Fatal(err)
				}
				if update {
					calls[i].Want = got
					return
				}
				var want bytes.Buffer
				if err := json.Compact(&want, c.Want); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want.Bytes()) {
					t.Errorf("got  %s\nwant %s", got, want.Bytes())
				}
			})
		}
		if update {
			out, err := marshalAdapterCallJSON(calls, " ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, append(out, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
