package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMCPStdioToolsMatchDocs verifies README.md and docs/USAGE.md list the exact local stdio tool
// names returned by `edgefetch mcp` (`tools/list`).
func TestMCPStdioToolsMatchDocs(t *testing.T) {
	deps := cliDeps{
		allow:  func(*url.URL) error { return nil },
		getenv: func(string) string { return "" },
	}
	var out bytes.Buffer
	if rc := runMCPStdio(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, io.Discard, deps); rc != 0 {
		t.Fatalf("runMCPStdio rc=%d", rc)
	}
	var resp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(resp.Result.Tools) == 0 {
		t.Fatal("tools/list returned zero tools")
	}

	readLine := func(relPath, needle string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", relPath))
		if err != nil {
			t.Fatalf("read %s: %v", relPath, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, needle) {
				return line
			}
		}
		t.Fatalf("%s: could not find line containing %q", relPath, needle)
		return ""
	}

	readmeLine := readLine("README.md", "Local stdio (`edgefetch mcp`")
	usageLine := readLine("docs/USAGE.md", "This local server has")

	for _, tl := range resp.Result.Tools {
		token := "`" + tl.Name + "`"
		if !strings.Contains(readmeLine, token) {
			t.Errorf("README.md local stdio line missing tool %s: %s", token, readmeLine)
		}
		if !strings.Contains(usageLine, token) {
			t.Errorf("docs/USAGE.md local server line missing tool %s: %s", token, usageLine)
		}
	}
	if strings.Contains(readmeLine, "`find_extractors`") {
		t.Errorf("README.md local stdio line must not list hub-only tool find_extractors: %s", readmeLine)
	}
}
