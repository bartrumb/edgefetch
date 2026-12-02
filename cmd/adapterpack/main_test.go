package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestAdapterPackCLIBuildSignVerifyAndDiffHosts(t *testing.T) {
	tmp := t.TempDir()
	baseRaw, err := extract.EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("EmbeddedCompiledManifestJSON: %v", err)
	}
	inPath := filepath.Join(tmp, "compiled.json")
	if err := os.WriteFile(inPath, baseRaw, 0o644); err != nil {
		t.Fatalf("write compiled.json: %v", err)
	}

	seed := sha256.Sum256([]byte("cli-test-only-ed25519-seed"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	seedB64 := base64.RawURLEncoding.EncodeToString(seed[:])

	keysJSON, _ := json.Marshal([]extract.PackSigningKey{{
		Kid:                "cli-test-kid",
		Alg:                "Ed25519",
		PublicKeyBase64URL: base64.RawURLEncoding.EncodeToString(pub),
	}})
	keysPath := filepath.Join(tmp, "keys.json")
	if err := os.WriteFile(keysPath, keysJSON, 0o644); err != nil {
		t.Fatalf("write keys.json: %v", err)
	}

	// 1. `adapterpack diff-hosts` against self -> empty JSON array `[]`
	var stdout, stderr bytes.Buffer
	code := runAdapterPackCLI([]string{"diff-hosts", "--candidate=" + inPath, "--json"}, &stdout, &stderr, nil)
	if code != 0 || strings.TrimSpace(stdout.String()) != "[]" {
		t.Fatalf("diff-hosts failed: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}

	// 2. `adapterpack build`
	outDir := filepath.Join(tmp, "dist")
	stdout.Reset()
	stderr.Reset()
	code = runAdapterPackCLI([]string{
		"build",
		"--in=" + inPath,
		"--out-dir=" + outDir,
		"--pack-seq=77",
		"--pack-version=2026.12.02.77",
		"--issued-at=2026-12-02T06:00:00Z",
		"--expires-at=2027-03-02T06:00:00Z",
	}, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("adapterpack build failed: code=%d err=%s", code, stderr.String())
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("readdir dist: %v", err)
	}
	var gzPath, sigPath string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json.gz") {
			gzPath = filepath.Join(outDir, e.Name())
		} else if strings.HasSuffix(e.Name(), ".sig.json") {
			sigPath = filepath.Join(outDir, e.Name())
		}
	}
	if gzPath == "" || sigPath == "" {
		t.Fatalf("expected .json.gz and .sig.json in %s, got %v", outDir, entries)
	}

	// Unsigned envelope MUST fail `adapterpack verify`!
	stdout.Reset()
	stderr.Reset()
	if verifyUnsigned := runAdapterPackCLI([]string{
		"verify", "--pack=" + gzPath, "--sig=" + sigPath, "--keys=" + keysPath, "--now=2026-12-15T00:00:00Z",
	}, &stdout, &stderr, nil); verifyUnsigned == 0 {
		t.Fatalf("expected unsigned pack to fail verify, got 0: %s", stdout.String())
	}

	// 3. `adapterpack sign`
	stdout.Reset()
	stderr.Reset()
	code = runAdapterPackCLI([]string{
		"sign", "--sig=" + sigPath, "--kid=cli-test-kid",
	}, &stdout, &stderr, func(k string) string {
		if k == "ADAPTER_PACK_SIGNING_KEY" {
			return seedB64
		}
		return ""
	})
	if code != 0 {
		t.Fatalf("adapterpack sign failed: code=%d err=%s", code, stderr.String())
	}

	// 4. `adapterpack verify` succeeds on signed artifact!
	stdout.Reset()
	stderr.Reset()
	code = runAdapterPackCLI([]string{
		"verify", "--pack=" + gzPath, "--sig=" + sigPath, "--keys=" + keysPath, "--now=2026-12-15T00:00:00Z",
	}, &stdout, &stderr, nil)
	if code != 0 || !strings.Contains(stdout.String(), `"status": "activated"`) {
		t.Fatalf("adapterpack verify failed: code=%d out=%s err=%s", code, stdout.String(), stderr.String())
	}
}
