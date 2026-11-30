package mcpfed

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHubSecretInfoCoversEveryAdminName(t *testing.T) {
	infos := HubSecretInfos()
	byName := map[string]HubSecretInfo{}
	for _, in := range infos {
		byName[in.Name] = in
	}
	for _, list := range [][]string{HubManagedSecretNames(), HubBootstrapSecretNames()} {
		for _, name := range list {
			in, ok := byName[name]
			if !ok {
				t.Errorf("%s has no HubSecretInfo entry; add what/benefit/obtain to hub_secret_info.go", name)
				continue
			}
			if strings.TrimSpace(in.What) == "" || strings.TrimSpace(in.Benefit) == "" || strings.TrimSpace(in.Obtain) == "" {
				t.Errorf("%s: what, benefit and obtain must all be set: %+v", name, in)
			}
			if in.URL != "" && !strings.HasPrefix(in.URL, "https://") {
				t.Errorf("%s: info URL must be https://, got %q", name, in.URL)
			}
		}
	}
	if len(infos) != len(HubManagedSecretNames())+len(HubBootstrapSecretNames()) {
		t.Errorf("HubSecretInfos has %d entries for %d names (stale entry for a removed name?)", len(infos), len(HubManagedSecretNames())+len(HubBootstrapSecretNames()))
	}
	if len(hubSecretInfo) != len(infos) {
		t.Errorf("hubSecretInfo has %d entries but only %d names are listed; remove entries for names no longer in the allowlists", len(hubSecretInfo), len(infos))
	}
}

// docs/api-keys.json is the public export of HubSecretInfos (edgefetch.dev's API-keys page syncs it). Regenerate
// with: EDGEFETCH_UPDATE_GOLDEN=1 go test ./internal/mcpfed/ -run TestHubSecretInfoDocsExport
func TestHubSecretInfoDocsExport(t *testing.T) {
	type exportRow struct {
		HubSecretInfo
		Kind string `json:"kind"`
	}
	managed := map[string]bool{}
	for _, n := range HubManagedSecretNames() {
		managed[n] = true
	}
	var rows []exportRow
	for _, in := range HubSecretInfos() {
		kind := "deployment"
		if managed[in.Name] {
			kind = "secret"
			if IsHubPlainConfigName(in.Name) {
				kind = "config"
			}
		}
		rows = append(rows, exportRow{HubSecretInfo: in, Kind: kind})
	}
	want, err := json.MarshalIndent(map[string]any{
		"generatedBy": "internal/mcpfed/hub_secret_info.go (go test ./internal/mcpfed/ -run TestHubSecretInfoDocsExport)",
		"keys":        rows,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.Join("..", "..", "docs", "api-keys.json")
	if os.Getenv("EDGEFETCH_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Fatalf("docs/api-keys.json is stale; regenerate with EDGEFETCH_UPDATE_GOLDEN=1 go test ./internal/mcpfed/ -run TestHubSecretInfoDocsExport (read err: %v)", err)
	}
}
