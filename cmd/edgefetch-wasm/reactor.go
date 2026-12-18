package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/rerank"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

const (
	maxWasmInputBytes     = (4 << 20) + (64 << 10)  // 4 MiB raw payload ceiling + 64 KiB RPC metadata allowance
	maxWasmPackInputBytes = (8 << 20) + (128 << 10) // 8 MiB verified adapter pack JSON ceiling + 128 KiB envelope allowance
	shrinkBufCapBytes     = 8 << 20                 // Release >8 MiB transient output buffers (matches WASM_EVICT_IO_BYTES)
	baseBufCapBytes       = 64 << 10
	re2RingCapacity       = 1024
	wasmRawStrUnchanged   = ^uint32(0)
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

type re2Slot struct {
	id int32
	re *regexp.Regexp
}

var (
	wasmInBuf  []byte
	wasmOutBuf []byte

	re2Table  [re2RingCapacity]re2Slot
	re2NextID int32 = 1

	jobsRPC       func(op string, payload json.RawMessage) (any, bool, error)
	jobsRawRPC    func(op string, meta json.RawMessage, rawStr string) (any, bool, error)
	catalogRPC    func(op string, payload json.RawMessage) (any, bool, error)
	catalogRawRPC func(op string, meta json.RawMessage, rawStr string) (any, bool, error)
	agentRPC      func(op string, payload json.RawMessage) (any, bool, error)
	agentRawRPC   func(op string, meta json.RawMessage, rawStr string) (any, bool, error)
	mcpRPC        func(op string, payload json.RawMessage) (any, bool, error)
	mcpRawRPC     func(op string, meta json.RawMessage, rawStr string) (any, bool, error)
	companyRPC    func(op string, payload json.RawMessage) (any, bool, error)
	salaryRPC     func(op string, payload json.RawMessage) (any, bool, error)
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

//go:wasmexport ef_pack_in_ptr
func efPackInPtr(size uint32) uint32 {
	if size > maxWasmPackInputBytes {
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

//go:wasmexport ef_out_len
func efOutLen() uint32 {
	return uint32(len(wasmOutBuf))
}

//go:wasmexport ef_re2_compile
func efRe2Compile(patLen uint32) int32 {
	if patLen > uint32(len(wasmInBuf)) {
		return 0
	}
	pat := string(wasmInBuf[:patLen])
	re, err := regexp.Compile(pat)
	if err != nil {
		return 0
	}
	id := re2NextID
	re2NextID++
	if re2NextID <= 0 {
		re2NextID = 1
	}
	slot := int((id - 1) % re2RingCapacity)
	re2Table[slot] = re2Slot{id: id, re: re}
	return id
}

func lookupRe2Handle(id int32) *regexp.Regexp {
	if id <= 0 {
		return nil
	}
	slot := &re2Table[int((id-1)%re2RingCapacity)]
	if slot.id != id {
		return nil
	}
	return slot.re
}

//go:wasmexport ef_re2_test
func efRe2Test(id int32, subjLen uint32) int32 {
	re := lookupRe2Handle(id)
	if re == nil {
		return -1
	}
	if subjLen > uint32(len(wasmInBuf)) {
		return 0
	}
	if re.Match(wasmInBuf[:subjLen]) {
		return 1
	}
	return 0
}

func byteOffsetToUTF16Index(b []byte, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(b) {
		byteOff = len(b)
	}
	u16 := 0
	i := 0
	for i < byteOff {
		c := b[i]
		if c < 0x80 {
			u16++
			i++
			continue
		}
		r, width := utf8.DecodeRune(b[i:byteOff])
		if width <= 0 {
			break
		}
		if r >= 0x10000 {
			u16 += 2
		} else {
			u16++
		}
		i += width
	}
	return u16
}

//go:wasmexport ef_re2_exec
func efRe2Exec(id int32, subjLen uint32) uint32 {
	re := lookupRe2Handle(id)
	if re == nil || subjLen > uint32(len(wasmInBuf)) {
		wasmOutBuf = wasmOutBuf[:0]
		return 0
	}
	subj := wasmInBuf[:subjLen]
	locs := re.FindSubmatchIndex(subj)
	if locs == nil {
		wasmOutBuf = wasmOutBuf[:0]
		return 0
	}
	groups := make([]*string, len(locs)/2)
	subNames := re.SubexpNames()
	var named map[string]*string
	for g := 0; g*2+1 < len(locs); g++ {
		s, e := locs[g*2], locs[g*2+1]
		var ptr *string
		if s >= 0 && e >= s {
			val := string(subj[s:e])
			ptr = &val
			groups[g] = ptr
		}
		if g > 0 && g < len(subNames) && subNames[g] != "" {
			if named == nil {
				named = make(map[string]*string)
			}
			named[subNames[g]] = ptr
		}
	}
	out := map[string]any{
		"matched": true,
		"index":   byteOffsetToUTF16Index(subj, locs[0]),
		"groups":  groups,
	}
	if named != nil {
		out["namedGroups"] = named
	}
	writeWasmJSON(out)
	return uint32(len(wasmOutBuf))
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
	case "sanitize_markdown":
		var m struct {
			BaseURL             string `json:"baseUrl"`
			AllowPdfPageMarkers bool   `json:"allowPdfPageMarkers"`
		}
		if len(env.Meta) > 0 {
			if err := json.Unmarshal(env.Meta, &m); err != nil {
				return "", false, err
			}
		}
		return extract.SanitizeMarkdownWithOptions(rawStr, m.BaseURL, m.AllowPdfPageMarkers), true, nil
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

	case "load_adapter_pack":
		var p struct {
			Envelope           extract.PackEnvelope `json:"envelope"`
			NowRFC3339         string               `json:"nowRFC3339"`
			EngineVersion      string               `json:"engineVersion"`
			DisableRemotePacks string               `json:"disableRemotePacks"`
			EnableRemotePacks  string               `json:"enableRemotePacks"`
			HasEnvOverrides    bool                 `json:"hasEnvOverrides"`
			// TestNarrowingBaselineManifests swaps the narrow-only/match-capture baseline for this call only, so the
			// hub runs the frozen pack_vectors.json against the same frozen baseline as Go (test-only).
			TestNarrowingBaselineManifests []extract.DeclarativeAdapterManifest `json:"testNarrowingBaselineManifests"`
		}
		if err := json.Unmarshal(env.Meta, &p); err != nil {
			return nil, err
		}
		if err := materializeManifestSetDSLV2(p.TestNarrowingBaselineManifests); err != nil {
			return nil, err
		}
		if len(p.TestNarrowingBaselineManifests) > 0 {
			restoreBase, bErr := extract.SetPackNarrowingBaselineForTests(p.TestNarrowingBaselineManifests)
			if bErr != nil {
				return nil, bErr
			}
			defer restoreBase()
		}
		now := time.Now().UTC()
		if strings.TrimSpace(p.NowRFC3339) != "" {
			if parsedNow, nErr := time.Parse(time.RFC3339, strings.TrimSpace(p.NowRFC3339)); nErr == nil {
				now = parsedNow.UTC()
			}
		}
		if strings.TrimSpace(p.EngineVersion) != "" {
			restoreVer := extract.SetEngineVersionForTests(p.EngineVersion)
			defer restoreVer()
		}
		if p.HasEnvOverrides {
			restoreEnv := extract.SetPackEnvLookupForTests(func(key string) string {
				switch key {
				case "EDGEFETCH_DISABLE_REMOTE_PACKS":
					return p.DisableRemotePacks
				case "EDGEFETCH_ENABLE_REMOTE_PACKS":
					return p.EnableRemotePacks
				default:
					return ""
				}
			})
			defer restoreEnv()
		}
		return extract.LoadVerifiedAdapterPackJSON([]byte(rawStr), p.Envelope, now), nil

	default:
		for _, fn := range []func(string, json.RawMessage, string) (any, bool, error){
			jobsRawRPC,
			catalogRawRPC,
			agentRawRPC,
			mcpRawRPC,
		} {
			if fn != nil {
				if out, handled, err := fn(env.Op, env.Meta, rawStr); handled {
					return out, err
				}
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
	case "psl_lookup":
		var p struct {
			Host string `json:"host"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		reg := extract.GetRegistrableDomain(p.Host)
		known, isKnown := extract.LookupKnownRegistrableDomain(p.Host)
		return map[string]any{
			"registrableDomain": reg,
			"isSuffix":          reg == "",
			"isPrivateShared":   extract.HasPrivateSharedHostingSuffix(p.Host),
			"knownRegistrable":  known,
			"isKnown":           isKnown,
		}, nil

	case "sanitize_markdown":
		var p struct {
			MD                  string `json:"md"`
			BaseURL             string `json:"baseUrl"`
			AllowPdfPageMarkers bool   `json:"allowPdfPageMarkers"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"out": extract.SanitizeMarkdownWithOptions(p.MD, p.BaseURL, p.AllowPdfPageMarkers),
		}, nil

	case "slice_checkpoints":
		var p struct {
			FullMD    string `json:"fullMd"`
			StepChars int    `json:"stepChars"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"checkpoints": extract.ComputeMarkdownSliceCheckpoints(p.FullMD, p.StepChars),
		}, nil

	case "sanitize_slice":
		var p struct {
			FullMD              string                            `json:"fullMd"`
			SafeOffset          int                               `json:"safeOffset"`
			SliceInput          string                            `json:"sliceInput"`
			AllowPdfPageMarkers bool                              `json:"allowPdfPageMarkers"`
			Checkpoints         []extract.MarkdownSliceCheckpoint `json:"checkpoints"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"out": extract.SanitizeMarkdownPageSliceUTF16(p.FullMD, p.SafeOffset, p.SliceInput, p.AllowPdfPageMarkers, p.Checkpoints),
		}, nil

	case "full_artifact_markdown":
		var p struct {
			FullMD string `json:"fullMd"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"out": extract.SanitizeFullMarkdownDocumentForArtifact(p.FullMD),
		}, nil

	case "strip_invisible":
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"out": extract.StripInvisibleSmugglingChars(p.Text)}, nil

	case "detect_prompt_injection":
		var p struct {
			Markdown string `json:"markdown"`
			RawHTML  string `json:"rawHtml"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return extract.DetectPromptInjection(p.Markdown, p.RawHTML), nil

	case "resolve_twin":
		var p struct {
			URL               string `json:"url"`
			AllowPageKeyTwins *bool  `json:"allowPageKeyTwins"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		m, ok := extract.ResolveDeclarativeTwinWithOptions(p.URL, extract.DeclarativeResolveOptions{
			AllowPageKeyTwins: p.AllowPageKeyTwins,
		})
		if !ok || m == nil {
			return map[string]any{"matched": false}, nil
		}
		out := map[string]any{
			"matched":                   true,
			"id":                        m.ID,
			"adapterId":                 m.AdapterID,
			"fetchUrl":                  m.FetchURL,
			"kind":                      string(m.Kind),
			"accept":                    m.Accept,
			"rawAccept":                 m.RawAccept(),
			"maxBytes":                  m.EffectiveMaxBytes(),
			"commerceMode":              m.CommerceMode(),
			"requiresPageKeyOptIn":      m.RequiresPageKeyOptIn,
			"authMode":                  m.AuthMode,
			"userAgentProfile":          m.UserAgentProfile,
			"minIntervalMs":             m.MinIntervalMs,
			"maxCacheTtlMs":             m.MaxCacheTtlMs,
			"maxConcurrent":             m.MaxConcurrent,
			"strictRobots":              m.StrictRobots,
			"allowCrossOriginRedirects": m.AllowCrossOriginRedirects(),
			"allowTruncatedStream":      m.AllowTruncatedStream(),
		}
		if m.FallbackFetchURL != "" {
			out["fallbackFetchUrl"] = m.FallbackFetchURL
		}
		if t := m.NotFoundText(); t != "" {
			out["notFoundText"] = t
		}
		if m.CompanionURL != "" {
			out["companion"] = map[string]any{
				"fetchUrl":  m.CompanionURL,
				"intoField": m.CompanionField,
				"accept":    m.CompanionAccept,
				"maxBytes":  m.CompanionMaxBytes,
			}
		}
		if m.Method != "" {
			out["method"] = m.Method
		}
		if m.RequestBody != "" {
			out["requestBody"] = m.RequestBody
		}
		if m.ContentType != "" {
			out["contentType"] = m.ContentType
		}
		if len(m.Headers) > 0 {
			out["headers"] = m.Headers
		}
		return out, nil

	case "rerank_prepare":
		// Builds the OpenRouter /api/v1/rerank body for the first rerank.Head(n) fused search hits; the Worker only
		// sends it. An unsupported model, empty query or fewer than two hits returns ok=false (keep fused order).
		var p struct {
			Model      string             `json:"model"`
			Query      string             `json:"query"`
			Candidates []rerank.Candidate `json:"candidates"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		body, err := rerank.BuildRequest(p.Model, p.Query, p.Candidates)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "body": string(body), "n": rerank.Head(len(p.Candidates)), "endpoint": rerank.Endpoint}, nil

	case "rerank_blend":
		// Validates the rerank reply and returns the blended order of the n candidates sent (indexes into the fused
		// order). A malformed reply returns ok=false so the Worker keeps the fused order.
		var p struct {
			N      int     `json:"n"`
			Reply  string  `json:"reply"`
			Weight float64 `json:"weight"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		scores, err := rerank.ParseResponse([]byte(p.Reply), p.N)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		order, blended := rerank.Blend(p.N, scores, p.Weight)
		return map[string]any{"ok": true, "order": order, "scores": blended}, nil

	case "search_plan":
		// Resolves a search request into providers, phases, per-provider inputs and filters (websearch.MakePlan).
		var p websearch.PlanInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return websearch.MakePlan(p), nil

	case "search_provider_request":
		// Builds one provider call from its manifest; the Worker attaches the secret named by secretEnv and sends it.
		var p struct {
			Provider string          `json:"provider"`
			Input    websearch.Input `json:"input"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		req, err := websearch.BuildRequest(p.Provider, p.Input)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "request": req}, nil

	case "search_provider_reply":
		// Parses one provider reply (status, Retry-After, body) into normalized hits or an error.
		var p struct {
			Provider   string          `json:"provider"`
			Input      websearch.Input `json:"input"`
			Status     int             `json:"status"`
			RetryAfter string          `json:"retryAfter"`
			Body       string          `json:"body"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return websearch.ParseReply(p.Provider, p.Input, p.Status, p.RetryAfter, []byte(p.Body)), nil

	case "search_provider_html_reply":
		// Parses a provider's HTML results page (its manifest's htmlFallback), used when JSON output is unavailable.
		var p struct {
			Provider string          `json:"provider"`
			Input    websearch.Input `json:"input"`
			Status   int             `json:"status"`
			Body     string          `json:"body"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return websearch.ParseHTMLReply(p.Provider, p.Input, p.Status, []byte(p.Body)), nil

	case "search_count":
		// Distinct filtered hits (the waterfall's thin-results check) and Wikipedia article hits.
		var p struct {
			Lists   []websearch.List  `json:"lists"`
			Filters websearch.Filters `json:"filters"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"matching":          websearch.CountMatching(p.Lists, p.Filters),
			"wikipediaArticles": websearch.CountWikipediaArticles(p.Lists),
		}, nil

	case "search_shape_collection":
		var p struct {
			Hits    []websearch.CollectionHit `json:"hits"`
			Filters websearch.Filters         `json:"filters"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"items": websearch.ShapeCollectionHits(p.Hits, p.Filters)}, nil

	case "search_shape_edgemap":
		var p struct {
			Entries     []websearch.MapEntry  `json:"entries"`
			Spec        websearch.EdgeMapSpec `json:"spec"`
			HasExternal bool                  `json:"hasExternal"`
			Domain      string                `json:"domain"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"items": websearch.ShapeEdgeMapEntries(p.Entries, p.Spec, p.HasExternal, p.Domain)}, nil

	case "search_fuse":
		// Reciprocal-rank fusion of all source lists into the candidate pool (websearch.Fuse).
		var p websearch.FuseInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"pool": websearch.Fuse(p)}, nil

	case "search_finalize":
		// Top results from the pool, in rerank order when given, with their scores.
		var p struct {
			Pool       []websearch.Entry `json:"pool"`
			MaxResults int               `json:"maxResults"`
			Order      []int             `json:"order"`
			Scores     []float64         `json:"scores"`
			Diversity  bool              `json:"diversity"`
			Detail     string            `json:"detail"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"results": websearch.Finalize(p.Pool, p.MaxResults, p.Order, p.Scores, websearch.FinalizeOptions{Diversity: p.Diversity, Detail: p.Detail})}, nil

	case "search_record":
		// Updates a provider's circuit with one call's outcome (hard failure, or an empty / slow answer).
		var p struct {
			State websearch.BreakerState `json:"state"`
			Call  websearch.CallRecord   `json:"call"`
			NowMs int64                  `json:"nowMs"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		failed := p.Call.Code != "" || websearch.SoftFailure(p.Call)
		next := websearch.BreakerRecord(p.State, failed, p.NowMs)
		return map[string]any{"state": next, "breaker": websearch.BreakerLabel(next, p.NowMs), "code": websearch.ErrorCode(p.Call.Code)}, nil

	case "search_summarize":
		// One search's telemetry row (without the query) and the compact trace returned to the caller.
		var p websearch.SummaryInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return websearch.Summarize(p), nil

	case "rerank_choose":
		// Resolves a search request's loose `rerank` option against SEARCH_RERANK_MODEL (see rerank.Choose).
		var p struct {
			Option          json.RawMessage `json:"option"`
			OperatorDefault string          `json:"operatorDefault"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return rerank.Choose(p.Option, p.OperatorDefault), nil

	case "eval_adapter_fixture":
		var p adapterFixtureEvalInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return evalAdapterFixture(p, defaultHTMLToMD), nil

	case "wasm_mem_stats":
		var cur runtime.MemStats
		runtime.ReadMemStats(&cur)
		return map[string]any{
			"init":    memStatsSnapshot(&initMemStats),
			"current": memStatsSnapshot(&cur),
		}, nil

	case "wiki_parse_url":
		var p struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"article": extract.ParseWikipediaArticleURL(p.URL)}, nil

	case "classify_waf":
		var p classify.WAFChallengeInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"match": classify.ClassifyWAFAndChallengeFull(p)}, nil

	case "classify_detect_only":
		var p struct {
			URL       string `json:"url"`
			AdapterID string `json:"adapterId"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return classify.ClassifyDetectOnly(p.URL, p.AdapterID), nil

	case "resolve_user_agent_profile":
		var p struct {
			Profile  string `json:"profile"`
			Host     string `json:"host"`
			Fallback string `json:"fallback"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{
			"userAgent": extract.ResolveEffectiveUserAgent(p.Profile, p.Host, p.Fallback),
		}, nil

	case "resolve_adapter_policy":
		var p struct {
			AdapterID string `json:"adapterId"`
			URL       string `json:"url"`
			MaxAgeMs  *int   `json:"maxAgeMs"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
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

	case "refine_blocked_map":
		var p classify.RefineBlockedMapInput
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		return map[string]any{"result": classify.RefineBlockedInfoMap(p)}, nil

	case "extract_structured_json":
		var p struct {
			RawHTML string                        `json:"rawHtml"`
			Doc     extract.ExtractedDocumentFull `json:"doc"`
			Schema  map[string]any                `json:"schema"`
			Prompt  string                        `json:"prompt"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		res, matched, unfilled := extract.ExtractStructuredJSONFromPageWithDiagnostics(p.RawHTML, p.Doc, p.Schema, p.Prompt)
		return map[string]any{
			"result":         res,
			"matchedFields":  matched,
			"unfilledFields": unfilled,
		}, nil

	case "adapter_where":
		var p struct {
			Target            string            `json:"target"`
			AllowPageKeyTwins *bool             `json:"allowPageKeyTwins"`
			InventoryJSON     string            `json:"inventoryJson"`
			ManifestPaths     map[string]string `json:"manifestPaths"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		var invBytes []byte
		if p.InventoryJSON != "" {
			invBytes = []byte(p.InventoryJSON)
		}
		rep, err := extract.WhereAdapter(p.Target, extract.AdapterWhereOptions{
			AllowPageKeyTwins: p.AllowPageKeyTwins,
			InventoryJSON:     invBytes,
			ManifestPaths:     p.ManifestPaths,
		})
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{
			"ok":     true,
			"report": rep,
			"text":   extract.FormatAdapterWhereText(rep),
		}, nil

	case "official_api_helper":
		var p struct {
			Kind          string                            `json:"kind"`
			Provider      string                            `json:"provider"`
			TargetURL     string                            `json:"targetUrl"`
			FetchURL      string                            `json:"fetchUrl"`
			NormalizedURL string                            `json:"normalizedUrl"`
			UserID        string                            `json:"userId"`
			APIKey        string                            `json:"apiKey"`
			CallerAPIKeys map[string]string                 `json:"callerApiKeys"`
			CallerHeaders map[string]string                 `json:"callerHeaders"`
			Env           map[string]string                 `json:"env"`
			BaseHeaders   map[string]string                 `json:"baseHeaders"`
			ExtraHeaders  map[string]string                 `json:"extraHeaders"`
			RandomNonce   string                            `json:"randomNonce"`
			Outbound      *extract.OfficialAPIOutboundInput `json:"outbound"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return nil, err
		}
		switch p.Kind {
		case "data_gov_ids":
			return map[string]any{"ids": extract.DataGovAdapterIDs()}, nil
		case "spec":
			return map[string]any{"spec": extract.ResolveOfficialAPIProviderSpec(p.Provider)}, nil
		case "spec_for_url":
			return map[string]any{"spec": extract.ResolveOfficialAPIProviderSpecForURL(p.Provider, p.TargetURL)}, nil
		case "extra":
			in := extract.OfficialAPIExtraInput{
				Provider:      p.Provider,
				TargetURL:     p.TargetURL,
				CallerAPIKeys: p.CallerAPIKeys,
				CallerHeaders: p.CallerHeaders,
				Env:           p.Env,
				BaseHeaders:   p.BaseHeaders,
				ExtraHeaders:  p.ExtraHeaders,
				RandomNonce:   p.RandomNonce,
			}
			hdrs := extract.ResolveOfficialAPIExtraHeaders(in)
			in.ExtraHeaders = hdrs
			secrets, podcastSecret := extract.ResolveOfficialAPIExtraSecrets(in)
			return extract.OfficialAPIExtraOutput{
				ExtraHeaders:          hdrs,
				ExtraSecrets:          secrets,
				PodcastIndexAPISecret: podcastSecret,
			}, nil
		case "extra_secrets":
			secrets, podcastSecret := extract.ResolveOfficialAPIExtraSecrets(extract.OfficialAPIExtraInput{
				Provider:      p.Provider,
				CallerAPIKeys: p.CallerAPIKeys,
				CallerHeaders: p.CallerHeaders,
				Env:           p.Env,
				ExtraHeaders:  p.ExtraHeaders,
			})
			return extract.OfficialAPIExtraOutput{
				ExtraSecrets:          secrets,
				PodcastIndexAPISecret: podcastSecret,
			}, nil
		case "sensitive_headers":
			return map[string]any{"secrets": extract.ExtractSensitiveHeaderSecrets(p.ExtraHeaders)}, nil
		case "same_endpoint":
			return map[string]any{"same": extract.IsSameAPIEndpointOriginAndPath(p.FetchURL, p.NormalizedURL)}, nil
		case "key_hint":
			return map[string]any{"hint": extract.MakeAPIKeyHint(p.APIKey)}, nil
		case "normalize":
			return map[string]any{
				"userId":   extract.NormalizeAPIKeyUserID(p.UserID),
				"provider": extract.NormalizeProviderID(p.Provider),
			}, nil
		case "build_outbound":
			if p.Outbound == nil {
				return extract.OfficialAPIOutboundOutput{OK: false}, nil
			}
			return extract.BuildOfficialAPIOutboundRequest(*p.Outbound), nil
		default:
			return nil, fmt.Errorf("unknown official_api_helper kind %q", p.Kind)
		}

	case "adapter_pack_status":
		var p struct {
			NowRFC3339         string `json:"nowRFC3339"`
			DisableRemotePacks string `json:"disableRemotePacks"`
			EnableRemotePacks  string `json:"enableRemotePacks"`
			HasEnvOverrides    bool   `json:"hasEnvOverrides"`
		}
		if len(env.Payload) > 0 {
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				return nil, err
			}
		}
		now := time.Now().UTC()
		if strings.TrimSpace(p.NowRFC3339) != "" {
			if parsedNow, nErr := time.Parse(time.RFC3339, strings.TrimSpace(p.NowRFC3339)); nErr == nil {
				now = parsedNow.UTC()
			}
		}
		if p.HasEnvOverrides {
			restoreEnv := extract.SetPackEnvLookupForTests(func(key string) string {
				switch key {
				case "EDGEFETCH_DISABLE_REMOTE_PACKS":
					return p.DisableRemotePacks
				case "EDGEFETCH_ENABLE_REMOTE_PACKS":
					return p.EnableRemotePacks
				default:
					return ""
				}
			})
			defer restoreEnv()
		}
		return extract.ActiveAdapterPackStatusWithHooks(now, nil, nil), nil

	case "reset_adapter_pack":
		var p struct {
			ResetHighestSeq bool    `json:"resetHighestSeq"`
			SetHighestSeq   *uint64 `json:"setHighestSeq"`
		}
		if len(env.Payload) > 0 {
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				return nil, err
			}
		}
		if p.ResetHighestSeq {
			extract.ResetAdapterPackStateForTests()
		} else {
			extract.ResetActiveAdapterPackToBaseline()
		}
		if p.SetHighestSeq != nil {
			extract.SetHighestSeenPackSeqForTests(*p.SetHighestSeq)
		}
		return extract.ActiveAdapterPackStatusWithHooks(time.Now().UTC(), nil, nil), nil

	default:
		for _, fn := range []func(string, json.RawMessage) (any, bool, error){
			jobsRPC,
			catalogRPC,
			agentRPC,
			mcpRPC,
			companyRPC,
			salaryRPC,
		} {
			if fn != nil {
				if out, handled, err := fn(env.Op, env.Payload); handled {
					return out, err
				}
			}
		}
		return nil, fmt.Errorf("unknown wasm op %q", env.Op)
	}
}

// materializeManifestSetDSLV2 decodes every lazily held `dslV2` spec of manifests decoded from RPC JSON, so a
// malformed spec still fails the call with the decode error rather than surfacing later as a non-matching route.
func materializeManifestSetDSLV2(ms []extract.DeclarativeAdapterManifest) error {
	for i := range ms {
		if err := extract.MaterializeDSLV2Specs(&ms[i]); err != nil {
			return err
		}
	}
	return nil
}
