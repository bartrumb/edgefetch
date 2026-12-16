package mcpfed

import (
	"encoding/json"
	"sort"
)

// HubManagedSecretsSettingKey is the persistent key in Go Hub hubstore under which the sealed
// managed-secret override rows are stored as a JSON map (name -> row).
const HubManagedSecretsSettingKey = "hub_managed_secrets"

// StoredHubSecretRow is one stored override. It never carries plaintext: Sealed is an "hs1"
// AES-256-GCM envelope sealed with the vault master key, and Fingerprint is a non-secret SHA-256
// prefix for admin display.
type StoredHubSecretRow struct {
	Sealed      string `json:"sealed,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	UpdatedAt   int64  `json:"updatedAt,omitempty"`
	UpdatedBy   string `json:"updatedBy,omitempty"`
}

// StoredHubSecrets maps a managed secret name to its stored row.
type StoredHubSecrets map[string]StoredHubSecretRow

// ParseStoredHubSecrets decodes a persisted JSON map, failing open to an empty map on malformed input.
func ParseStoredHubSecrets(raw string) StoredHubSecrets {
	m := StoredHubSecrets{}
	if raw == "" {
		return m
	}
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

// Marshal encodes the map for persistence (empty map -> "").
func (m StoredHubSecrets) Marshal() string {
	if len(m) == 0 {
		return ""
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// OverrideMetas returns the non-secret metadata rows, ordered by name for deterministic output.
func (m StoredHubSecrets) OverrideMetas() []HubSecretOverrideMeta {
	out := make([]HubSecretOverrideMeta, 0, len(m))
	for name, row := range m {
		out = append(out, HubSecretOverrideMeta{
			Name:        name,
			Fingerprint: row.Fingerprint,
			UpdatedAt:   row.UpdatedAt,
			UpdatedBy:   row.UpdatedBy,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SealedValue returns the sealed envelope for name, if stored.
func (m StoredHubSecrets) SealedValue(name string) (string, bool) {
	row, ok := m[name]
	return row.Sealed, ok
}
