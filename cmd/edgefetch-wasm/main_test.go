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

	rpcReq := `{"op":"wiki_parse_url","payload":{"url":"https://en.wikipedia.org/wiki/Bicycle"}}`
	copy(wasmInBuf, rpcReq)
	callLen := efCall(uint32(len(rpcReq)))
	if callLen == 0 || !strings.Contains(string(wasmOutBuf[:callLen]), `"Bicycle"`) {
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
