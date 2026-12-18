package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRunWasmCLIExtractsMarkdownAndJSON(t *testing.T) {
	html := `<!doctype html><html><head><title>WASI Extractor</title><meta name="theme-color" content="#112233"></head><body><nav>Menu</nav><main><h1>WASI Extractor</h1><p>Preserves <code>Result&lt;T&gt;</code> in Wasm. Contact alice@example.com for details.</p><img src="https://example.com/a.png" alt="Logo"></main></body></html>`

	var out, errBuf bytes.Buffer
	rc := runWasmCLI([]string{"--url=https://example.com/docs"}, strings.NewReader(html), &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "`Result<T>`") || strings.Contains(out.String(), "Menu") {
		t.Fatalf("unexpected wasm markdown output (rc=%d): %s", rc, out.String())
	}

	out.Reset()
	rcJSON := runWasmCLI([]string{"--json", "--url=https://example.com/docs"}, strings.NewReader(html), &out, &errBuf)
	if rcJSON != 0 || !strings.Contains(out.String(), `"title": "WASI Extractor"`) || !strings.Contains(out.String(), "Result<T>") {
		t.Fatalf("unexpected wasm json output (rc=%d): %s", rcJSON, out.String())
	}

	// --full preserves <nav>Menu</nav>
	out.Reset()
	rcFull := runWasmCLI([]string{"--full"}, strings.NewReader(html), &out, &errBuf)
	if rcFull != 0 || !strings.Contains(out.String(), "Menu") {
		t.Fatalf("expected --full to preserve nav content (rc=%d): %s", rcFull, out.String())
	}

	// --branding includes branding metadata in JSON
	out.Reset()
	rcBrand := runWasmCLI([]string{"--branding", "--json", "--url=https://example.com/docs"}, strings.NewReader(html), &out, &errBuf)
	if rcBrand != 0 || !strings.Contains(out.String(), `"branding"`) || !strings.Contains(out.String(), "#112233") {
		t.Fatalf("expected --branding output (rc=%d): %s", rcBrand, out.String())
	}

	// --images includes image markdown
	out.Reset()
	rcImg := runWasmCLI([]string{"--images", "--url=https://example.com/docs"}, strings.NewReader(html), &out, &errBuf)
	if rcImg != 0 || !strings.Contains(out.String(), "https://example.com/a.png") {
		t.Fatalf("expected --images output (rc=%d): %s", rcImg, out.String())
	}

	// --redact-pii redacts email addresses
	out.Reset()
	rcPII := runWasmCLI([]string{"--redact-pii"}, strings.NewReader(html), &out, &errBuf)
	if rcPII != 0 || strings.Contains(out.String(), "alice@example.com") {
		t.Fatalf("expected --redact-pii to redact email (rc=%d): %s", rcPII, out.String())
	}

	// --query and --max-chars (valid, invalid, non-positive)
	out.Reset()
	rcQuery := runWasmCLI([]string{"--query=Wasm", "--max-chars=20"}, strings.NewReader(html), &out, &errBuf)
	if rcQuery != 0 || len(strings.TrimSpace(out.String())) == 0 || len(strings.TrimSpace(out.String())) > 20 {
		t.Fatalf("unexpected --query/--max-chars output (rc=%d): %q", rcQuery, out.String())
	}
	out.Reset()
	if rcInvalidMax := runWasmCLI([]string{"--max-chars=0", "--max-chars=-5", "--max-chars=abc"}, strings.NewReader("<main><p>Keep</p></main>"), &out, &errBuf); rcInvalidMax != 0 || !strings.Contains(out.String(), "Keep") {
		t.Fatalf("expected non-positive/invalid --max-chars to be ignored (rc=%d): %s", rcInvalidMax, out.String())
	}

	// --help and -h
	for _, flag := range []string{"--help", "-h"} {
		out.Reset()
		if rcHelp := runWasmCLI([]string{flag}, strings.NewReader(""), &out, &errBuf); rcHelp != 0 || !strings.Contains(out.String(), "Usage: edgefetch-wasm") {
			t.Fatalf("expected usage for %s (rc=%d): %s", flag, rcHelp, out.String())
		}
	}

	// Empty stdin without --json produces empty stdout (false branch of out != "")
	out.Reset()
	if rcEmpty := runWasmCLI(nil, strings.NewReader(""), &out, &errBuf); rcEmpty != 0 || out.Len() != 0 {
		t.Fatalf("expected empty output for empty stdin (rc=%d): %q", rcEmpty, out.String())
	}

	// Stdin read error returns 1 and writes error to stderr
	out.Reset()
	errBuf.Reset()
	if rcErr := runWasmCLI(nil, iotest.ErrReader(errors.New("boom")), &out, &errBuf); rcErr != 1 || !strings.Contains(errBuf.String(), "read stdin: boom") {
		t.Fatalf("expected read stdin error rc=1, got rc=%d stderr=%q", rcErr, errBuf.String())
	}
}

func TestWasmReactorExportsRoundTrip(t *testing.T) {
	if efPackInPtr(maxWasmPackInputBytes+1) != 0 {
		t.Fatal("expected efPackInPtr to reject payload exceeding maxWasmPackInputBytes")
	}
	if efPackInPtr(1024) == 0 {
		t.Fatal("expected non-zero efPackInPtr buffer pointer")
	}
	_ = efInPtr(1024)

	pat := `(?i)(?P<word>[a-z]+)-\d+`
	copy(wasmInBuf, pat)
	id := efRe2Compile(uint32(len(pat)))
	if id <= 0 {
		t.Fatalf("expected positive re2 handle, got %d", id)
	}
	subj := "🚀 HELLO-42!"
	copy(wasmInBuf, subj)
	if efRe2Test(id, uint32(len(subj))) != 1 {
		t.Fatal("expected efRe2Test match")
	}
	execLen := efRe2Exec(id, uint32(len(subj)))
	if execLen == 0 || efOutLen() != execLen {
		t.Fatalf("expected non-empty efRe2Exec JSON, got %d", execLen)
	}
	_ = efOutPtr()

	rpcReq := `{"op":"is_disallowed_link","payload":{"href":"javascript:alert(1)"}}`
	copy(wasmInBuf, rpcReq)
	callLen := efCall(uint32(len(rpcReq)))
	if callLen == 0 || !strings.Contains(string(wasmOutBuf[:callLen]), `"disallowed":true`) {
		t.Fatalf("unexpected efCall output: %q", string(wasmOutBuf[:callLen]))
	}

	rawMeta := `{"op":"has_unicode_tag","meta":null}`
	rawBody := "clean text"
	copy(wasmInBuf, rawMeta)
	copy(wasmInBuf[len(rawMeta):], rawBody)
	rawLen := efCallRaw(uint32(len(rawMeta)), uint32(len(rawMeta)+len(rawBody)))
	if rawLen == 0 || !strings.Contains(string(wasmOutBuf[:rawLen]), `"hit":false`) {
		t.Fatalf("unexpected efCallRaw output: %q", string(wasmOutBuf[:rawLen]))
	}

	strMeta := `{"op":"sanitize_markdown","meta":{"baseUrl":"https://example.com/"}}`
	strBody := "Hi <script>alert(1)</script>"
	copy(wasmInBuf, strMeta)
	copy(wasmInBuf[len(strMeta):], strBody)
	strLen := efCallRawStr(uint32(len(strMeta)), uint32(len(strMeta)+len(strBody)))
	if strLen == 0 || strings.Contains(string(wasmOutBuf[:strLen]), "<script") || !strings.HasPrefix(string(wasmOutBuf[:strLen]), "Hi") {
		t.Fatalf("unexpected efCallRawStr output: %q", string(wasmOutBuf[:strLen]))
	}

	// post_extract_html via efCallRaw with htmlByteLen meta-pair split
	paradoxHTML := `<!doctype html><html><head><title>Account Manager II | FedEx Careers</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Account Manager II","hiringOrganization":{"@type":"Organization","name":"FedEx"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Memphis","addressRegion":"TN","addressCountry":"US"}},"description":"Manage enterprise shipping accounts across regional territories."}</script><script>window.oliviaChatConfig = {"clientId":"fedex"};</script></head><body><h1>Account Manager II</h1></body></html>`
	curMD := "# Account Manager II"
	postMeta := `{"op":"post_extract_html","meta":{"baseUrl":"https://careers.fedex.com/account-manager-ii/job/P25-397759-1","htmlByteLen":` + strconv.Itoa(len(paradoxHTML)) + `}}`
	_ = efInPtr(uint32(len(postMeta) + len(paradoxHTML) + len(curMD)))
	copy(wasmInBuf, postMeta)
	copy(wasmInBuf[len(postMeta):], paradoxHTML)
	copy(wasmInBuf[len(postMeta)+len(paradoxHTML):], curMD)
	postLen := efCallRaw(uint32(len(postMeta)), uint32(len(postMeta)+len(paradoxHTML)+len(curMD)))
	if postLen == 0 || !strings.Contains(string(wasmOutBuf[:postLen]), `"ok":true`) || !strings.Contains(string(wasmOutBuf[:postLen]), `"extractorId":"paradox-olivia"`) {
		t.Fatalf("unexpected post_extract_html efCallRaw output: %q", string(wasmOutBuf[:postLen]))
	}
	// Non-matching page via post_extract_html raw meta-pair returns ok:false
	emptyHTML := `<!doctype html><html><head><title>Blank</title></head><body><p>Nothing special here.</p></body></html>`
	negMeta := `{"op":"post_extract_html","meta":{"baseUrl":"https://example.org/plain","htmlByteLen":` + strconv.Itoa(len(emptyHTML)) + `}}`
	_ = efInPtr(uint32(len(negMeta) + len(emptyHTML)))
	copy(wasmInBuf, negMeta)
	copy(wasmInBuf[len(negMeta):], emptyHTML)
	negLen := efCallRaw(uint32(len(negMeta)), uint32(len(negMeta)+len(emptyHTML)))
	if negLen == 0 || !strings.Contains(string(wasmOutBuf[:negLen]), `"ok":false`) {
		t.Fatalf("expected post_extract_html ok:false for non-matching page, got: %q", string(wasmOutBuf[:negLen]))
	}
}

func TestWasmManifestFormatTwinPageKeyOptIn(t *testing.T) {
	_ = efInPtr(16384)
	manifestJSON := `{"id":"test-pagekey-raw","name":"Test PageKey Raw","category":"commerce-social","description":"Test page-key raw RPC formatting.","domains":["shop-pagekey.example.com"],"exampleUrls":["https://shop-pagekey.example.com/item/42"],"auth_mode":"page-key","requires_page_key_opt_in":true,"match":{"pathPrefix":"/item/"},"twin":{"fetchUrl":"https://shop-pagekey.example.com/api/item.json","kind":"json","accept":"application/json","requires_page_key_opt_in":true,"auth_mode":"page-key"},"extract":{"titleTemplate":"{title}","vars":{"title":{"paths":["name"]},"summary":{"paths":["summary"]}},"bodyVar":"summary"}}`
	rawBody := `{"name":"Gravel Pro","summary":"Carbon gravel frame."}`

	callRaw := func(allowFlag string) string {
		meta := `{"op":"manifest_format_twin","meta":{"manifest":` + manifestJSON + `,"url":"https://shop-pagekey.example.com/item/42","origUrl":"https://shop-pagekey.example.com/item/42"` + allowFlag + `}}`
		_ = efInPtr(uint32(len(meta) + len(rawBody)))
		copy(wasmInBuf, meta)
		copy(wasmInBuf[len(meta):], rawBody)
		outLen := efCallRaw(uint32(len(meta)), uint32(len(meta)+len(rawBody)))
		if outLen == 0 {
			t.Fatalf("expected non-empty efCallRaw output")
		}
		return string(wasmOutBuf[:outLen])
	}

	// Default omitted MUST succeed (page-key default ON); explicit false MUST reject
	outDefault := callRaw("")
	if !strings.Contains(outDefault, `"ok":true`) || !strings.Contains(outDefault, "Gravel Pro") || !strings.Contains(outDefault, "Carbon gravel frame.") {
		t.Fatalf("expected page-key manifest_format_twin with omitted allowPageKeyTwins to succeed, got %s", outDefault)
	}
	if outFalse := callRaw(`,"allowPageKeyTwins":false`); !strings.Contains(outFalse, `"ok":false`) {
		t.Fatalf("expected page-key manifest_format_twin with allowPageKeyTwins:false to return ok:false, got %s", outFalse)
	}

	// Explicit allowPageKeyTwins: true MUST format twin doc
	outTrue := callRaw(`,"allowPageKeyTwins":true`)
	if !strings.Contains(outTrue, `"ok":true`) || !strings.Contains(outTrue, "Gravel Pro") || !strings.Contains(outTrue, "Carbon gravel frame.") {
		t.Fatalf("expected page-key manifest_format_twin with allowPageKeyTwins:true to succeed, got %s", outTrue)
	}

	// Verify resolve_twin with omitted allowPageKeyTwins defaults ON, while false opts out
	callResolve := func(allowFlag string) string {
		req := `{"op":"resolve_twin","payload":{"url":"https://latency-dsn.algolia.net/1/indexes/instant_search?query=apple"` + allowFlag + `}}`
		_ = efInPtr(uint32(len(req)))
		copy(wasmInBuf, req)
		outLen := efCall(uint32(len(req)))
		if outLen == 0 {
			t.Fatalf("expected non-empty efCall output")
		}
		return string(wasmOutBuf[:outLen])
	}
	if resDefault := callResolve(""); !strings.Contains(resDefault, `"matched":true`) {
		t.Fatalf("expected resolve_twin with omitted allowPageKeyTwins to match page-key twin, got %s", resDefault)
	}
	if resFalse := callResolve(`,"allowPageKeyTwins":false`); !strings.Contains(resFalse, `"matched":false`) {
		t.Fatalf("expected resolve_twin with allowPageKeyTwins:false to return matched:false, got %s", resFalse)
	}
}

func TestWasmPostExtractHTMLRawPairMatchesJSON(t *testing.T) {
	callRaw := func(baseURL, rawHTML, curMD string) string {
		meta := `{"op":"post_extract_html","meta":{"baseUrl":"` + baseURL + `","htmlByteLen":` + strconv.Itoa(len(rawHTML)) + `}}`
		_ = efInPtr(uint32(len(meta) + len(rawHTML) + len(curMD)))
		copy(wasmInBuf, meta)
		copy(wasmInBuf[len(meta):], rawHTML)
		copy(wasmInBuf[len(meta)+len(rawHTML):], curMD)
		outLen := efCallRaw(uint32(len(meta)), uint32(len(meta)+len(rawHTML)+len(curMD)))
		if outLen == 0 {
			t.Fatalf("expected non-empty efCallRaw output")
		}
		return string(wasmOutBuf[:outLen])
	}
	callJSON := func(baseURL, rawHTML, curMD string) string {
		payload, err := json.Marshal(map[string]any{"op": "post_extract_html", "payload": map[string]string{
			"rawHtml": rawHTML, "baseUrl": baseURL, "currentMd": curMD,
		}})
		if err != nil {
			t.Fatal(err)
		}
		_ = efInPtr(uint32(len(payload)))
		copy(wasmInBuf, payload)
		outLen := efCall(uint32(len(payload)))
		return string(wasmOutBuf[:outLen])
	}

	const pubmedHTML = `<h1>T</h1><div id="eng-abstract"><p>Abs</p></div>`
	raw := callRaw("https://pubmed.ncbi.nlm.nih.gov/123/", pubmedHTML, "")
	if !strings.Contains(raw, `"ok":true`) || !strings.Contains(raw, "Abs") {
		t.Fatalf("expected raw post_extract_html to match pubmed htmlRoute, got %s", raw)
	}
	if viaJSON := callJSON("https://pubmed.ncbi.nlm.nih.gov/123/", pubmedHTML, ""); viaJSON != raw {
		t.Fatalf("raw-pair and JSON post_extract_html diverged:\nraw:  %s\njson: %s", raw, viaJSON)
	}
	for _, base := range []string{"", "not a url", "https://unknown.example.com/"} {
		if out := callRaw(base, "<p>hi</p>", ""); !strings.Contains(out, `"ok":false`) {
			t.Fatalf("expected ok:false for baseUrl %q, got %s", base, out)
		}
	}
}

func TestWasmAdapterDiagnosticsAreOptIn(t *testing.T) {
	call := func(extra string) string {
		const html = "<h1>T</h1><p>redesigned page</p>"
		meta := `{"op":"post_extract_html","meta":{"baseUrl":"https://pubmed.ncbi.nlm.nih.gov/123/","htmlByteLen":` + strconv.Itoa(len(html)) + `}` + extra + `}`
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

func TestWasmDSLV2ManifestTwinAndHTMLBridge(t *testing.T) {
	yamlManifest := `
id: wasm-dslv2-e2e
name: WASM DSL v2 E2E
category: developer
dsl: 2
description: Verifies dsl:2 twin and htmlRoutes execution through cmd/edgefetch-wasm RPCs.
domains:
  - wasm-v2.example.com
exampleUrls:
  - https://wasm-v2.example.com/item/42
  - https://wasm-v2.example.com/doc/guide
routes:
  - match:
      exactSegments: true
      pathSegments:
        - item
        - param: id
          charset: digits
          minLen: 1
          maxLen: 16
    twin:
      id: wasm-dslv2-twin
      fetchUrl: https://wasm-v2.example.com/api/items/{id}.json
      kind: json
      accept: application/json
    dslV2:
      source:
        kind: json
      vars:
        title:
          paths: [title]
          trim: true
        status:
          paths: [state]
          steps:
            - op: lookup
              map:
                open: Active
                closed: Archived
              default: Unknown
      emit:
        titleTemplate: "{title}"
        bullets:
          - label: Status
            template: "{status}"
            whenVar: status
htmlRoutes:
  - id: wasm-dslv2-html
    match:
      exactSegments: true
      pathSegments: [doc, guide]
    mode: dsl_v2
    dslV2:
      source:
        kind: html
        html:
          dlKv:
            meta:
              css: "dl.meta"
      vars:
        heading:
          cssText: ["h1"]
          trim: true
      emit:
        titleTemplate: "{heading}"
        kvTables:
          - heading: Metadata
            path: meta
`
	valPayload, _ := json.Marshal(map[string]any{
		"op": "validate_manifest",
		"payload": map[string]any{
			"raw":    yamlManifest,
			"isJson": false,
		},
	})
	valResp, err := dispatchWasmRPC(valPayload)
	if err != nil {
		t.Fatalf("dispatchWasmRPC(validate_manifest): %v", err)
	}
	valMap, _ := valResp.(map[string]any)
	if valMap["ok"] != true || valMap["manifest"] == nil {
		t.Fatalf("validate_manifest failed: %#v", valResp)
	}
	manifestObj := valMap["manifest"]

	resPayload, _ := json.Marshal(map[string]any{
		"op": "manifest_resolve_twin",
		"payload": map[string]any{
			"manifest": manifestObj,
			"url":      "https://wasm-v2.example.com/item/42",
		},
	})
	resOut, err := dispatchWasmRPC(resPayload)
	if err != nil {
		t.Fatalf("dispatchWasmRPC(manifest_resolve_twin): %v", err)
	}
	resMap, _ := resOut.(map[string]any)
	if resMap["matched"] != true || resMap["fetchUrl"] != "https://wasm-v2.example.com/api/items/42.json" {
		t.Fatalf("unexpected manifest_resolve_twin output: %#v", resOut)
	}

	fmtMeta, _ := json.Marshal(map[string]any{
		"op": "manifest_format_twin",
		"meta": map[string]any{
			"manifest": manifestObj,
			"url":      "https://wasm-v2.example.com/item/42",
			"origUrl":  "https://wasm-v2.example.com/item/42",
		},
	})
	fmtOut, err := dispatchWasmRawRPC(fmtMeta, `{"title":"Item 42","state":"open"}`)
	if err != nil {
		t.Fatalf("dispatchWasmRawRPC(manifest_format_twin): %v", err)
	}
	fmtOutJSON, _ := json.Marshal(fmtOut)
	if !strings.Contains(string(fmtOutJSON), "**Status**: Active") {
		t.Fatalf("unexpected manifest_format_twin output: %s", string(fmtOutJSON))
	}

	htmlMeta, _ := json.Marshal(map[string]any{
		"op": "manifest_extract_html",
		"meta": map[string]any{
			"manifest": manifestObj,
			"baseUrl":  "https://wasm-v2.example.com/doc/guide",
		},
	})
	htmlRaw := `<!doctype html><html><body><h1>WASM Guide</h1><dl class="meta"><dt>Author</dt><dd>EdgeFetch</dd><dt>Edition</dt><dd>2026</dd></dl></body></html>`
	htmlOut, err := dispatchWasmRawRPC(htmlMeta, htmlRaw)
	if err != nil {
		t.Fatalf("dispatchWasmRawRPC(manifest_extract_html): %v", err)
	}
	htmlOutJSON, _ := json.Marshal(htmlOut)
	if !strings.Contains(string(htmlOutJSON), "| author | EdgeFetch |") {
		t.Fatalf("unexpected manifest_extract_html output: %s", string(htmlOutJSON))
	}
}
