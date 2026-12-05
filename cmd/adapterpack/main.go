package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/packverify"
)

func main() {
	os.Exit(runAdapterPackCLI(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func runAdapterPackCLI(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if getenv == nil {
		getenv = os.Getenv
	}
	if len(args) == 0 {
		printAdapterPackUsage(stdout)
		return 0
	}
	switch args[0] {
	case "help", "-h", "--help":
		printAdapterPackUsage(stdout)
		return 0
	case "build":
		return runBuildCmd(args[1:], stdout, stderr)
	case "sign":
		return runSignCmd(args[1:], stdout, stderr, getenv)
	case "verify":
		return runVerifyCmd(args[1:], stdout, stderr)
	case "diff-hosts":
		return runDiffHostsCmd(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "adapterpack: unknown subcommand %q (expected build, sign, verify, or diff-hosts)\n", args[0])
		return 2
	}
}

func printAdapterPackUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `Usage:
  adapterpack build      --in=<compiled.json> --out-dir=<dir> --pack-seq=<N> [--pack-version=YYYY.MM.DD.N] [--git-tag=pack-v...] [--min-engine=X.Y.Z] [--approved-host-changes=changes.json] [--baseline=compiled.json]
  adapterpack sign       --sig=<pack.sig.json> --kid=<kid> [--key-env=ADAPTER_PACK_SIGNING_KEY | --key-file=<seed.key>]
  adapterpack verify     --pack=<pack.json.gz> --sig=<pack.sig.json> [--keys=<keys.json>] [--now=RFC3339] [--highest-seq=N]
  adapterpack diff-hosts --candidate=<compiled.json> [--baseline=<compiled.json>] [--json]`)
}

func marshalDeterministicIndented(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(buf.Bytes(), []byte("\r\n"), []byte("\n")), nil
}

func runBuildCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapterpack build", flag.ContinueOnError)
	fs.SetOutput(stderr)

	inPath := fs.String("in", "internal/extract/manifests/compiled.json", "input compiled.json path")
	baselinePath := fs.String("baseline", "", "optional baseline compiled.json path (defaults to embedded compiled.json)")
	outDir := fs.String("out-dir", ".", "output directory for .json.gz and .sig.json artifacts")
	packSeq := fs.Uint64("pack-seq", 0, "monotonically increasing packSeq (>= 1)")
	packVersion := fs.String("pack-version", "", "pack version string (e.g. 2026.12.02.1)")
	gitTag := fs.String("git-tag", "", "protected git tag (defaults to pack-v<pack-version>)")
	minEngine := fs.String("min-engine", extract.DefaultEngineVersion, "minimum engine semver")
	maxDSL := fs.Uint("max-dsl", extract.MaxSupportedPackDSLVersion, "maximum DSL version")
	issuedAtStr := fs.String("issued-at", "", "optional RFC3339 issuedAt timestamp (defaults to UTC now)")
	expiresAtStr := fs.String("expires-at", "", "optional RFC3339 expiresAt timestamp (defaults to issuedAt + 90d)")
	approvedPath := fs.String("approved-host-changes", "", "optional JSON file of ApprovedHostMatchChange array")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *packSeq == 0 {
		_, _ = fmt.Fprintln(stderr, "adapterpack build: --pack-seq (>= 1) is required")
		return 2
	}

	rawIn, err := os.ReadFile(*inPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build: read %s: %v\n", *inPath, err)
		return 1
	}
	var rawBaseline []byte
	if strings.TrimSpace(*baselinePath) != "" {
		rawBaseline, err = os.ReadFile(*baselinePath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack build: read baseline %s: %v\n", *baselinePath, err)
			return 1
		}
	}
	var approved []extract.ApprovedHostMatchChange
	if strings.TrimSpace(*approvedPath) != "" {
		ab, aErr := os.ReadFile(*approvedPath)
		if aErr != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack build: read approved-host-changes %s: %v\n", *approvedPath, aErr)
			return 1
		}
		if jErr := json.Unmarshal(ab, &approved); jErr != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack build: decode approved-host-changes: %v\n", jErr)
			return 1
		}
	}

	var issuedAt, expiresAt time.Time
	if strings.TrimSpace(*issuedAtStr) != "" {
		issuedAt, err = time.Parse(time.RFC3339, strings.TrimSpace(*issuedAtStr))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack build: invalid --issued-at: %v\n", err)
			return 2
		}
	}
	if strings.TrimSpace(*expiresAtStr) != "" {
		expiresAt, err = time.Parse(time.RFC3339, strings.TrimSpace(*expiresAtStr))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack build: invalid --expires-at: %v\n", err)
			return 2
		}
	}

	gzBytes, env, stem, err := packverify.BuildUnsignedPack(rawIn, packverify.BuildOptions{
		PackVersion:              *packVersion,
		PackSeq:                  *packSeq,
		GitTag:                   *gitTag,
		IssuedAt:                 issuedAt,
		ExpiresAt:                expiresAt,
		MinEngineVersion:         *minEngine,
		MaxDSLVersion:            uint32(*maxDSL),
		ApprovedHostMatchChanges: approved,
		BaselineJSON:             rawBaseline,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build failed: %v\n", err)
		return 1
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build: mkdir %s: %v\n", *outDir, err)
		return 1
	}
	gzOut := filepath.Join(*outDir, stem+".json.gz")
	sigOut := filepath.Join(*outDir, stem+".sig.json")
	sigJSON, err := marshalDeterministicIndented(env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build: marshal envelope: %v\n", err)
		return 1
	}
	if err := os.WriteFile(gzOut, gzBytes, 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build: write %s: %v\n", gzOut, err)
		return 1
	}
	if err := os.WriteFile(sigOut, sigJSON, 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack build: write %s: %v\n", sigOut, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Built %s (%d bytes gzip / %d bytes raw) and unsigned %s (packSeq=%d).\n",
		filepath.ToSlash(gzOut), len(gzBytes), env.PayloadBytes, filepath.ToSlash(sigOut), env.PackSeq)
	return 0
}

func runSignCmd(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("adapterpack sign", flag.ContinueOnError)
	fs.SetOutput(stderr)

	sigPath := fs.String("sig", "", "path to .sig.json envelope file")
	kid := fs.String("kid", "", "key identifier (e.g. ef-pack-2026-q4)")
	keyEnv := fs.String("key-env", "ADAPTER_PACK_SIGNING_KEY", "environment variable holding Ed25519 private key/seed")
	keyFile := fs.String("key-file", "", "optional file path holding Ed25519 private key/seed")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*sigPath) == "" || strings.TrimSpace(*kid) == "" {
		_, _ = fmt.Fprintln(stderr, "adapterpack sign: --sig and --kid are required")
		return 2
	}

	var keyRaw string
	if strings.TrimSpace(*keyFile) != "" {
		kb, err := os.ReadFile(*keyFile)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack sign: read key-file: %v\n", err)
			return 1
		}
		keyRaw = string(kb)
	} else {
		keyRaw = getenv(*keyEnv)
	}
	priv, err := packverify.ParseEd25519PrivateKey(keyRaw)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign: %v\n", err)
		return 1
	}

	rawEnv, err := os.ReadFile(*sigPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign: read %s: %v\n", *sigPath, err)
		return 1
	}
	var env extract.PackEnvelope
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(rawEnv)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign: decode %s: %v\n", *sigPath, err)
		return 1
	}
	if err := packverify.SignPackEnvelope(&env, *kid, priv); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign failed: %v\n", err)
		return 1
	}
	outBytes, err := marshalDeterministicIndented(env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign: encode: %v\n", err)
		return 1
	}
	if err := os.WriteFile(*sigPath, outBytes, 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack sign: write %s: %v\n", *sigPath, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Signed %s with kid=%s (%d total signature(s)).\n", filepath.ToSlash(*sigPath), *kid, len(env.Signatures))
	return 0
}

func runVerifyCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapterpack verify", flag.ContinueOnError)
	fs.SetOutput(stderr)

	packPath := fs.String("pack", "", "path to .json.gz pack payload")
	sigPath := fs.String("sig", "", "path to .sig.json signature envelope")
	keysPath := fs.String("keys", "", "optional JSON file of PackSigningKey array (for test/staging verification)")
	nowStr := fs.String("now", "", "optional RFC3339 evaluation timestamp (defaults to UTC now)")
	highestSeq := fs.Uint64("highest-seq", 0, "optional simulated highestSeenPackSeq")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*packPath) == "" || strings.TrimSpace(*sigPath) == "" {
		_, _ = fmt.Fprintln(stderr, "adapterpack verify: --pack and --sig are required")
		return 2
	}

	gzBytes, err := os.ReadFile(*packPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack verify: read %s: %v\n", *packPath, err)
		return 1
	}
	sigBytes, err := os.ReadFile(*sigPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack verify: read %s: %v\n", *sigPath, err)
		return 1
	}

	if strings.TrimSpace(*keysPath) != "" {
		kb, kErr := os.ReadFile(*keysPath)
		if kErr != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack verify: read keys %s: %v\n", *keysPath, kErr)
			return 1
		}
		var keys []extract.PackSigningKey
		if jErr := json.Unmarshal(kb, &keys); jErr != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack verify: decode keys: %v\n", jErr)
			return 1
		}
		restore := extract.SetTestAdapterPackKeys(keys)
		defer restore()
	}

	now := time.Now().UTC()
	if strings.TrimSpace(*nowStr) != "" {
		now, err = time.Parse(time.RFC3339, strings.TrimSpace(*nowStr))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack verify: invalid --now: %v\n", err)
			return 2
		}
	}

	restoreEnv := extract.SetPackEnvLookupForTests(func(string) string { return "" })
	defer restoreEnv()
	extract.ResetAdapterPackStateForTests()
	defer extract.ResetAdapterPackStateForTests()
	if *highestSeq > 0 {
		extract.SetHighestSeenPackSeqForTests(*highestSeq)
	}

	res := packverify.VerifyAndLoadAdapterPack(gzBytes, sigBytes, now)
	outJSON, _ := marshalDeterministicIndented(res)
	_, _ = stdout.Write(outJSON)
	if !res.OK {
		return 1
	}
	return 0
}

func runDiffHostsCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapterpack diff-hosts", flag.ContinueOnError)
	fs.SetOutput(stderr)

	candPath := fs.String("candidate", "", "candidate compiled.json path")
	basePath := fs.String("baseline", "", "optional baseline compiled.json path (defaults to embedded compiled.json)")
	wantJSON := fs.Bool("json", false, "emit JSON array of ApprovedHostMatchChange entries")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*candPath) == "" {
		_, _ = fmt.Fprintln(stderr, "adapterpack diff-hosts: --candidate is required")
		return 2
	}

	candRaw, err := os.ReadFile(*candPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: read candidate %s: %v\n", *candPath, err)
		return 1
	}
	var baseRaw []byte
	if strings.TrimSpace(*basePath) != "" {
		baseRaw, err = os.ReadFile(*basePath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: read baseline %s: %v\n", *basePath, err)
			return 1
		}
	} else {
		baseRaw, err = extract.EmbeddedCompiledManifestJSON()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: embedded baseline: %v\n", err)
			return 1
		}
	}

	type bundleLite struct {
		Version   int                                  `json:"version"`
		Manifests []extract.DeclarativeAdapterManifest `json:"manifests"`
	}
	var baseB, candB bundleLite
	if err := json.Unmarshal(baseRaw, &baseB); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: decode baseline: %v\n", err)
		return 1
	}
	if err := json.Unmarshal(candRaw, &candB); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: decode candidate: %v\n", err)
		return 1
	}
	for _, side := range []struct {
		name string
		ms   []extract.DeclarativeAdapterManifest
	}{{"baseline", baseB.Manifests}, {"candidate", candB.Manifests}} {
		for i := range side.ms {
			if err := extract.MaterializeDSLV2Specs(&side.ms[i]); err != nil {
				_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts: decode %s: %v\n", side.name, err)
				return 1
			}
		}
	}

	diffs, err := extract.DiffPackHostMatches(baseB.Manifests, candB.Manifests)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapterpack diff-hosts failed: %v\n", err)
		return 1
	}
	if diffs == nil {
		diffs = []extract.ApprovedHostMatchChange{}
	}
	if *wantJSON {
		jb, _ := marshalDeterministicIndented(diffs)
		_, _ = stdout.Write(jb)
		return 0
	}
	if len(diffs) == 0 {
		_, _ = fmt.Fprintln(stdout, "No host match-capture changes detected against baseline.")
		return 0
	}
	for _, d := range diffs {
		_, _ = fmt.Fprintf(stdout, "%s: %q -> %q\n", d.Host, d.OldAdapterID, d.NewAdapterID)
	}
	return 0
}
