package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestWasmReactorExportsRoundTrip(t *testing.T) {
	_ = efInPtr(1024)

	rpcReq := `{"op":"search_step","payload":{"start":{"payload":{"query":""}}}}`
	copy(wasmInBuf, rpcReq)
	callLen := efCall(uint32(len(rpcReq)))
	if callLen == 0 || !strings.Contains(string(wasmOutBuf[:callLen]), `"status":400`) {
		t.Fatalf("unexpected efCall output: %q", string(wasmOutBuf[:callLen]))
	}
	if efOutPtr() != uint32(uintptr(unsafe.Pointer(&wasmOutBuf[0]))) {
		t.Fatal("ef_out_ptr does not point at the reply")
	}

	rawMeta := `{"op":"node_call_read","meta":null}`
	rawBody := `{"requests":[{"url":"https://shop.example.com/"}]}`
	copy(wasmInBuf, rawMeta)
	copy(wasmInBuf[len(rawMeta):], rawBody)
	rawLen := efCallRaw(uint32(len(rawMeta)), uint32(len(rawMeta)+len(rawBody)))
	if rawLen == 0 || !strings.Contains(string(wasmOutBuf[:rawLen]), `"shop.example.com"`) {
		t.Fatalf("unexpected efCallRaw output: %q", string(wasmOutBuf[:rawLen]))
	}

	strMeta := `{"op":"full_artifact_markdown","meta":null}`
	strBody := "Hi <script>alert(1)</script>"
	copy(wasmInBuf, strMeta)
	copy(wasmInBuf[len(strMeta):], strBody)
	strLen := efCallRawStr(uint32(len(strMeta)), uint32(len(strMeta)+len(strBody)))
	if strLen == 0 || strings.Contains(string(wasmOutBuf[:strLen]), "<script") || !strings.HasPrefix(string(wasmOutBuf[:strLen]), "Hi") {
		t.Fatalf("unexpected efCallRawStr output: %q", string(wasmOutBuf[:strLen]))
	}
}

func TestWasmAdapterDiagnosticsAreOptIn(t *testing.T) {
	call := func(extra string) string {
		const html = "<h1>T</h1><p>redesigned page</p>"
		meta := `{"op":"render_stored_page","meta":{"url":"https://pubmed.ncbi.nlm.nih.gov/123/","contentType":"text/html"}` + extra + `}`
		_ = efInPtr(uint32(len(meta) + len(html)))
		copy(wasmInBuf, meta)
		copy(wasmInBuf[len(meta):], html)
		return string(wasmOutBuf[:efCallRaw(uint32(len(meta)), uint32(len(meta)+len(html)))])
	}
	if out := call(""); strings.Contains(out, "adapterDiagnostics") {
		t.Fatalf("diagnostics must be off by default, got %s", out)
	}
	if out := call(`,"diagnostics":true`); !strings.Contains(out, `"outcome":"generic_fallback"`) {
		t.Fatalf("want a generic_fallback entry, got %s", out)
	}
	if out := call(""); strings.Contains(out, "adapterDiagnostics") {
		t.Fatalf("one call must not turn diagnostics on for the next, got %s", out)
	}
}

func TestWasip1DepsExcludeStdlibCrypto(t *testing.T) {
	if runtime.GOOS == "wasip1" {
		t.Skip("go toolchain subprocess not available inside wasip1")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not on PATH")
	}
	cmd := exec.Command(goBin, "list", "-deps", ".")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, string(out))
	}
	var forbidden []string
	for _, line := range strings.Split(string(out), "\n") {
		pkg := strings.TrimSpace(line)
		if pkg == "crypto" || strings.HasPrefix(pkg, "crypto/") {
			forbidden = append(forbidden, pkg)
		}
	}
	if len(forbidden) > 0 {
		t.Fatalf("GOOS=wasip1 GOARCH=wasm ./cmd/edgefetch-wasm must NOT import stdlib crypto/ (pulls in 32 MiB fips140/drbg.memory BSS): %v", forbidden)
	}
}

func TestArtifactSearchStartRejectsEmptyID(t *testing.T) {
	out, handled, err := handleArtifactSearchRPC("artifact_search_start", []byte(`{"id":"","format":"raw","args":{"text":"hello"}}`))
	if err != nil || !handled {
		t.Fatalf("artifact_search_start err=%v handled=%v", err, handled)
	}
	m, _ := out.(map[string]any)
	if m["ok"] != false || m["status"] != 400 || m["error"] != "invalid_artifact_id" {
		t.Fatalf("empty id must return 400 invalid_artifact_id, got %+v", m)
	}
}

func TestSearchStepPreservesUserIDForOAuthTenantCache(t *testing.T) {
	req := `{
		"start": {
			"payload": {"query": "EdgeFetch guide site:edgefetch.dev", "maxResults": 5},
			"userId": "gh_42",
			"private": true,
			"nowMs": 1700000000000,
			"configured": {"serper": true, "brave": true},
			"directSurface": true,
			"cacheName": "cache:d1"
		}
	}`
	out, handled, err := handleSearchRPC("search_step", []byte(req))
	if err != nil || !handled {
		t.Fatalf("handleSearchRPC err=%v handled=%v", err, handled)
	}
	res, _ := out.(map[string]any)
	if res == nil {
		t.Fatalf("expected map result, got %T", out)
	}
	// Marshal back to inspect the exact emitted SearchCalls JSON shape.
	_ = res
	rpcReq := `{"op":"search_step","payload":` + req + `}`
	_ = efInPtr(uint32(len(rpcReq)))
	copy(wasmInBuf, rpcReq)
	n := efCall(uint32(len(rpcReq)))
	raw := string(wasmOutBuf[:n])
	if !strings.Contains(raw, `"cache":{`) || !strings.Contains(raw, `"private:gh_42:`) {
		t.Fatalf("expected private:gh_42: cache lookup calls in search_step output (not bypass), got: %s", raw)
	}
}
