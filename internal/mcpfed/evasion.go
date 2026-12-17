package mcpfed

import (
	"encoding/json"
	"strings"
)

// EvasionSettingKey is the persistent key in Go Hub hubstore (and Cloudflare DO/D1 hub_settings) under
// which the owner-managed anti-bot evasion toggle is stored. It is strictly opt-in: the setting defaults
// to "off" and the effective evasion state also honors the immutable EDGEFETCH_EVASION environment flag.
const EvasionSettingKey = "evasion_enabled"

// StoredEvasionRecord is the JSON value persisted under EvasionSettingKey.
type StoredEvasionRecord struct {
	Enabled   bool   `json:"enabled"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
	UpdatedBy string `json:"updatedBy,omitempty"`
}

// EvasionView summarizes the immutable environment switch, the mutable Admin Console toggle, and their
// effective union, for GET /admin/settings/evasion and the Control Center card.
type EvasionView struct {
	Enabled      bool   `json:"enabled"`
	EnvEnabled   bool   `json:"envEnabled"`
	AdminEnabled bool   `json:"adminEnabled"`
	ProxiesSet   bool   `json:"proxiesSet"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
	UpdatedBy    string `json:"updatedBy,omitempty"`
}

// ParseStoredEvasionRecord decodes the persisted JSON setting, gracefully handling empty or corrupt
// values (returning the zero-value "off" record).
func ParseStoredEvasionRecord(storedJSON string) StoredEvasionRecord {
	trimmed := strings.TrimSpace(storedJSON)
	if trimmed == "" || trimmed == "null" {
		return StoredEvasionRecord{}
	}
	var rec StoredEvasionRecord
	if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
		return StoredEvasionRecord{}
	}
	return rec
}
