package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"runtime"
	"runtime/debug"
	"strings"
	"unsafe"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/pathpattern"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const (
	maxWasmInputBytes   = (4 << 20) + (64 << 10) // 4 MiB raw payload ceiling + 64 KiB RPC metadata allowance
	shrinkBufCapBytes   = 8 << 20                // Release >8 MiB transient output buffers (matches WASM_EVICT_IO_BYTES)
	baseBufCapBytes     = 64 << 10
	wasmRawStrUnchanged = ^uint32(0)
)

var initMemStats runtime.MemStats

func init() {
	// Cloudflare Workers shares a hard 128 MiB ceiling across V8 heap + WebAssembly.Memory.
	// Go's runtime memory limit tracks Go heap + runtime metadata (excluding static WASI data segments),
	// so keeping it at 48 MiB bounds intra-call peak allocations while wasm-bridge.ts evicts after oversized calls.
	debug.SetMemoryLimit(48 << 20)
	// The hub reads the manifest registry view once per isolate; keep it so it is never re-derived after the
	// registry load (which decompresses the same bundle) has grown linear memory.
	runtime.ReadMemStats(&initMemStats)
}

func memStatsSnapshot(ms *runtime.MemStats) map[string]uint64 {
	return map[string]uint64{
		"alloc":        ms.Alloc,
		"totalAlloc":   ms.TotalAlloc,
		"sys":          ms.Sys,
		"heapAlloc":    ms.HeapAlloc,
		"heapSys":      ms.HeapSys,
		"heapIdle":     ms.HeapIdle,
		"heapInuse":    ms.HeapInuse,
		"heapReleased": ms.HeapReleased,
		"heapObjects":  ms.HeapObjects,
		"stackInuse":   ms.StackInuse,
		"stackSys":     ms.StackSys,
		"mSpanSys":     ms.MSpanSys,
		"mCacheSys":    ms.MCacheSys,
		"buckHashSys":  ms.BuckHashSys,
		"gcSys":        ms.GCSys,
		"otherSys":     ms.OtherSys,
		"nextGC":       ms.NextGC,
		"numGC":        uint64(ms.NumGC),
	}
}

var (
	wasmInBuf  []byte
	wasmOutBuf []byte
)

//go:wasmexport ef_in_ptr
func efInPtr(size uint32) uint32 {
	if size > maxWasmInputBytes {
		return 0
	}
	need := int(size)
	if need <= 0 {
		need = 1
	}
	if cap(wasmOutBuf) > shrinkBufCapBytes {
		wasmOutBuf = make([]byte, 0, baseBufCapBytes)
	}
	if cap(wasmInBuf) < need {
		allocCap := max(need, baseBufCapBytes)
		wasmInBuf = make([]byte, need, allocCap)
	} else if cap(wasmInBuf) > shrinkBufCapBytes && need <= shrinkBufCapBytes {
		allocCap := max(need, baseBufCapBytes)
		wasmInBuf = make([]byte, need, allocCap)
	} else {
		wasmInBuf = wasmInBuf[:need]
	}
	return uint32(uintptr(unsafe.Pointer(&wasmInBuf[0])))
}

//go:wasmexport ef_out_ptr
func efOutPtr() uint32 {
	if len(wasmOutBuf) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(&wasmOutBuf[0])))
}

// handlers are asked in turn for the operations that dispatchWasmRPC does not serve itself. Each reports whether the
// operation is one of its own.
var handlers = []func(op string, payload json.RawMessage) (any, bool, error){
	handleJobsRPC,
	handleCatalogRPC,
	handleAgentRPC,
	handleCallerInputRPC,
	handleFetchToolRPC,
	handleOfficialAPIRPC,
	handleMcpRPC,
	handleHubPolicyRPC,
	handleAdapterRPC,
	handleArtifactSearchRPC,
	handleFleetRPC,
	handleCompanyRPC,
	handleSalaryRPC,
}

// rawHandlers do the same for dispatchWasmRawRPC, whose operations get one large text next to their JSON.
var rawHandlers = []func(op string, meta json.RawMessage, text string) (any, bool, error){
	handleCatalogRawRPC,
	handleAgentRawRPC,
	handleMcpRawRPC,
	handleArtifactSearchRawRPC,
	handleArtifactSetRawRPC,
	handleHubTextRawRPC,
}

type wasmRPCEnvelope struct {
	Op      string          `json:"op"`
	Payload json.RawMessage `json:"payload"`
}

func writeWasmJSON(v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		wasmOutBuf = append(wasmOutBuf[:0], `{"error":"encode_failed"}`...)
		return
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	wasmOutBuf = append(wasmOutBuf[:0], raw...)
}

func releaseOversizedWasmInBuf() {
	if cap(wasmInBuf) > shrinkBufCapBytes {
		wasmInBuf = make([]byte, baseBufCapBytes)
	}
}

//go:wasmexport ef_call
func efCall(inLen uint32) (outLen uint32) {
	defer func() {
		if r := recover(); r != nil {
			writeWasmJSON(map[string]any{"error": fmt.Sprintf("wasm_panic: %v", r)})
			outLen = uint32(len(wasmOutBuf))
		}
		releaseOversizedWasmInBuf()
	}()
	if inLen > uint32(len(wasmInBuf)) {
		writeWasmJSON(map[string]any{"error": "invalid_input_length"})
		return uint32(len(wasmOutBuf))
	}
	resp, err := dispatchWasmRPC(wasmInBuf[:inLen])
	if err != nil {
		writeWasmJSON(map[string]any{"error": err.Error()})
		return uint32(len(wasmOutBuf))
	}
	writeWasmJSON(resp)
	return uint32(len(wasmOutBuf))
}

//go:wasmexport ef_call_raw
func efCallRaw(metaLen uint32, totalLen uint32) (outLen uint32) {
	defer func() {
		if r := recover(); r != nil {
			writeWasmJSON(map[string]any{"error": fmt.Sprintf("wasm_panic: %v", r)})
			outLen = uint32(len(wasmOutBuf))
		}
		releaseOversizedWasmInBuf()
	}()
	if totalLen > uint32(len(wasmInBuf)) || metaLen > totalLen {
		writeWasmJSON(map[string]any{"error": "invalid_input_length"})
		return uint32(len(wasmOutBuf))
	}
	var rawStr string
	if totalLen > metaLen {
		rawStr = unsafe.String(&wasmInBuf[metaLen], int(totalLen-metaLen))
	}
	resp, err := dispatchWasmRawRPCWithDiagnostics(wasmInBuf[:metaLen], rawStr)
	if err != nil {
		writeWasmJSON(map[string]any{"error": err.Error()})
		return uint32(len(wasmOutBuf))
	}
	writeWasmJSON(resp)
	return uint32(len(wasmOutBuf))
}

//go:wasmexport ef_call_raw_str
func efCallRawStr(metaLen uint32, totalLen uint32) (outLen uint32) {
	defer func() {
		if r := recover(); r != nil {
			wasmOutBuf = wasmOutBuf[:0]
			outLen = 0
		}
		releaseOversizedWasmInBuf()
	}()
	if totalLen > uint32(len(wasmInBuf)) || metaLen > totalLen {
		wasmOutBuf = wasmOutBuf[:0]
		return 0
	}
	var inputStr string
	if totalLen > metaLen {
		inputStr = unsafe.String(&wasmInBuf[metaLen], int(totalLen-metaLen))
	}
	outStr, allowUnchanged, err := dispatchWasmRawStrRPC(wasmInBuf[:metaLen], inputStr)
	if err != nil {
		wasmOutBuf = wasmOutBuf[:0]
		return 0
	}
	if allowUnchanged && outStr == inputStr {
		return wasmRawStrUnchanged
	}
	wasmOutBuf = append(wasmOutBuf[:0], outStr...)
	return uint32(len(wasmOutBuf))
}

func dispatchWasmRawStrRPC(metaBytes []byte, rawStr string) (string, bool, error) {
	var env struct {
		Op   string          `json:"op"`
		Meta json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal(metaBytes, &env); err != nil {
		return "", false, err
	}
	switch env.Op {
	case "full_artifact_markdown":
		return extract.SanitizeFullMarkdownDocumentForArtifact(rawStr), true, nil
	case "strip_invisible":
		return extract.StripInvisibleSmugglingChars(rawStr), true, nil
	case "redact_secrets_in_body":
		var p struct {
			Secrets []string `json:"secrets"`
		}
		if len(env.Meta) > 0 {
			if err := json.Unmarshal(env.Meta, &p); err != nil {
				return "", false, err
			}
		}
		return extract.RedactSecretsInBody(rawStr, p.Secrets), true, nil
	default:
		return "", false, fmt.Errorf("unknown raw_str op %q", env.Op)
	}
}

// dispatchWasmRawRPCWithDiagnostics adds `adapterDiagnostics` to the reply when the caller asks for it with
// `"diagnostics":true`. Asking per call keeps the reactor stateless, so a replaced instance needs no setup. The reactor
// is single-threaded, so the observer only sees this call.
func dispatchWasmRawRPCWithDiagnostics(metaBytes []byte, rawStr string) (any, error) {
	var req struct {
		Diagnostics bool `json:"diagnostics"`
	}
	if !bytes.Contains(metaBytes, []byte(`"diagnostics":true`)) || json.Unmarshal(metaBytes, &req) != nil || !req.Diagnostics {
		return dispatchWasmRawRPC(metaBytes, rawStr)
	}
	var found []extract.AdapterDiagnostic
	extract.SetAdapterDiagnosticsObserver(func(d extract.AdapterDiagnostic) { found = append(found, d) })
	defer extract.SetAdapterDiagnosticsObserver(nil)
	resp, err := dispatchWasmRawRPC(metaBytes, rawStr)
	if out, ok := resp.(map[string]any); ok && err == nil && len(found) > 0 {
		out["adapterDiagnostics"] = found
	}
	return resp, err
}

func dispatchWasmRawRPC(metaBytes []byte, rawStr string) (any, error) {
	var env struct {
		Op   string          `json:"op"`
		Meta json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal(metaBytes, &env); err != nil {
		return nil, err
	}
	switch env.Op {
	case "slice_checkpoints":
		var p struct {
			StepChars int `json:"stepChars"`
		}
		if len(env.Meta) > 0 {
			_ = json.Unmarshal(env.Meta, &p)
		}
		return map[string]any{
			"checkpoints": extract.ComputeMarkdownSliceCheckpoints(rawStr, p.StepChars),
		}, nil

	case "render_stored_page":
		in := docformat.StoredInput{Body: rawStr}
		if err := json.Unmarshal(env.Meta, &in); err != nil {
			return nil, err
		}
		return map[string]any{"page": docformat.RenderStored(in)}, nil

	case "eval_adapter_fixture":
		var p adapterFixtureEvalInput
		if err := json.Unmarshal(env.Meta, &p); err != nil {
			return nil, err
		}
		p.Body = rawStr
		return evalAdapterFixture(p, defaultHTMLToMD), nil

	case "validate_easyprivacy":
		var p struct {
			ByteLength           int      `json:"byteLength"`
			PreviousHostCount    int      `json:"previousHostCount"`
			ExtraNeverBlockHosts []string `json:"extraNeverBlockHosts"`
		}
		if len(env.Meta) > 0 {
			if err := json.Unmarshal(env.Meta, &p); err != nil {
				return nil, err
			}
		}
		byteLen := p.ByteLength
		if byteLen <= 0 {
			byteLen = len(rawStr)
		}
		return extract.ParseAndValidateEasyPrivacyGo(rawStr, byteLen, p.PreviousHostCount, p.ExtraNeverBlockHosts), nil

	case "detect_prompt_injection":
		if len(env.Meta) == 0 || string(env.Meta) == "null" {
			return extract.DetectPromptInjection(rawStr, ""), nil
		}
		var p struct {
			MDByteLen int `json:"mdByteLen"`
		}
		_ = json.Unmarshal(env.Meta, &p)
		split := p.MDByteLen
		if split < 0 {
			split = 0
		} else if split > len(rawStr) {
			split = len(rawStr)
		}
		return extract.DetectPromptInjection(rawStr[:split], rawStr[split:]), nil

	case "classify_waf":
		var p classify.WAFChallengeInput
		if len(env.Meta) > 0 {
			_ = json.Unmarshal(env.Meta, &p)
		}
		p.RawHTML = rawStr
		return map[string]any{"match": classify.ClassifyWAFAndChallengeFull(p)}, nil

	default:
		for _, handle := range rawHandlers {
			if out, handled, err := handle(env.Op, env.Meta, rawStr); handled {
				return out, err
			}
		}
		return nil, fmt.Errorf("unknown raw op %q", env.Op)
	}
}

func defaultHTMLToMD(frag, base string) (string, []string) {
	doc := extract.ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", extract.FullExtractOptions{
		BaseURL:         base,
		OnlyMainContent: false,
		IncludeImages:   true,
		IsFragment:      true,
	})
	return doc.Markdown, doc.Links
}

func dispatchWasmRPC(rawReq []byte) (any, error) {
	var env wasmRPCEnvelope
	if err := json.Unmarshal(rawReq, &env); err != nil {
		return nil, err
	}

	switch env.Op {
	case "sanitize_slice":
		return sanitizeSlice(env.Payload)
	case "full_artifact_markdown":
		return fullArtifactMarkdown(env.Payload)
	case "strip_invisible":
		return stripInvisible(env.Payload)
	case "rerank_prepare":
		return prepareRerank(env.Payload)
	case "rerank_blend":
		return blendRerank(env.Payload)
	case "search_plan":
		return planSearch(env.Payload)
	case "search_provider_request":
		return buildSearchProviderRequest(env.Payload)
	case "search_provider_reply":
		return parseSearchProviderReply(env.Payload)
	case "search_provider_html_reply":
		return parseSearchProviderHTMLReply(env.Payload)
	case "search_count":
		return countSearchHits(env.Payload)
	case "search_shape_collection":
		return shapeCollectionHits(env.Payload)
	case "search_shape_edgemap":
		return shapeEdgeMapEntries(env.Payload)
	case "search_fuse":
		return fuseSearchLists(env.Payload)
	case "search_finalize":
		return finalizeSearch(env.Payload)
	case "search_record":
		return recordSearchCall(env.Payload)
	case "search_summarize":
		return summarizeSearch(env.Payload)
	case "rerank_choose":
		return chooseRerank(env.Payload)
	case "eval_adapter_fixture":
		return evalAdapterFixtureOp(env.Payload)
	case "wasm_mem_stats":
		return wasmMemStats()
	case "path_patterns":
		return validatePathPatterns(env.Payload)
	case "wiki_parse_url":
		return parseWikiURL(env.Payload)
	case "classify_waf":
		return classifyWAF(env.Payload)
	case "check_public_url":
		return checkPublicURL(env.Payload)
	case "resolve_user_agent_profile":
		return resolveUserAgentProfile(env.Payload)
	case "resolve_adapter_policy":
		return resolveAdapterPolicy(env.Payload)
	default:
		for _, handle := range handlers {
			if out, handled, err := handle(env.Op, env.Payload); handled {
				return out, err
			}
		}
		return nil, fmt.Errorf("unknown wasm op %q", env.Op)
	}
}

func sanitizeSlice(payload json.RawMessage) (any, error) {
	var p struct {
		FullMD              string                            `json:"fullMd"`
		SafeOffset          int                               `json:"safeOffset"`
		SliceInput          string                            `json:"sliceInput"`
		AllowPdfPageMarkers bool                              `json:"allowPdfPageMarkers"`
		Checkpoints         []extract.MarkdownSliceCheckpoint `json:"checkpoints"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"out": extract.SanitizeMarkdownPageSliceUTF16(p.FullMD, p.SafeOffset, p.SliceInput, p.AllowPdfPageMarkers, p.Checkpoints),
	}, nil
}

func fullArtifactMarkdown(payload json.RawMessage) (any, error) {
	var p struct {
		FullMD string `json:"fullMd"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"out": extract.SanitizeFullMarkdownDocumentForArtifact(p.FullMD),
	}, nil
}

func stripInvisible(payload json.RawMessage) (any, error) {
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"out": extract.StripInvisibleSmugglingChars(p.Text)}, nil
}

func evalAdapterFixtureOp(payload json.RawMessage) (any, error) {
	var p adapterFixtureEvalInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return evalAdapterFixture(p, defaultHTMLToMD), nil
}

func wasmMemStats() (any, error) {
	var cur runtime.MemStats
	runtime.ReadMemStats(&cur)
	return map[string]any{
		"init":    memStatsSnapshot(&initMemStats),
		"current": memStatsSnapshot(&cur),
	}, nil
}

func validatePathPatterns(payload json.RawMessage) (any, error) {
	var p struct {
		Patterns any    `json:"patterns"`
		Field    string `json:"field"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	patterns, msg, ok := pathpattern.Validate(p.Patterns, p.Field)
	return map[string]any{"ok": ok, "patterns": patterns, "message": msg}, nil
}

func parseWikiURL(payload json.RawMessage) (any, error) {
	var p struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"article": extract.ParseWikipediaArticleURL(p.URL)}, nil
}

func classifyWAF(payload json.RawMessage) (any, error) {
	var p classify.WAFChallengeInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"match": classify.ClassifyWAFAndChallengeFull(p)}, nil
}

func checkPublicURL(payload json.RawMessage) (any, error) {
	var p struct {
		URL      string `json:"url"`
		SelfHost string `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return map[string]any{"reason": publichost.Invalid, "message": "invalid URL"}, nil
	}
	reason, message := publichost.CheckURL(u, p.SelfHost)
	return map[string]any{"reason": reason, "message": message}, nil
}

func resolveUserAgentProfile(payload json.RawMessage) (any, error) {
	var p struct {
		Profile  string `json:"profile"`
		Host     string `json:"host"`
		Fallback string `json:"fallback"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"userAgent": extract.ResolveEffectiveUserAgent(p.Profile, p.Host, p.Fallback),
	}, nil
}

func resolveAdapterPolicy(payload json.RawMessage) (any, error) {
	var p struct {
		AdapterID string `json:"adapterId"`
		URL       string `json:"url"`
		MaxAgeMs  *int   `json:"maxAgeMs"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	if p.MaxAgeMs != nil {
		return map[string]any{
			"clampedMaxAgeMs": extract.ClampMaxAgeMsByPolicy(*p.MaxAgeMs, p.URL, p.AdapterID),
		}, nil
	}
	if strings.TrimSpace(p.URL) != "" {
		return extract.ResolveAdapterPolicyForURL(p.URL), nil
	}
	return extract.ResolveAdapterPolicyByID(p.AdapterID), nil
}
