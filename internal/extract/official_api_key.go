package extract

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// OfficialAPICaller is what a request and the hub's own settings can contribute to a keyed API request. APIKeys and
// Headers are the caller's JSON as it was sent: entries that are not text are ignored.
type OfficialAPICaller struct {
	APIKeys json.RawMessage   `json:"apiKeys"`
	Headers json.RawMessage   `json:"headers"`
	Env     map[string]string `json:"env"`
}

// CallerAPIKeys returns the keys in the caller's request, from the "apiKeys" field and the two key headers, under the
// names as sent and as normalized. A header wins over the field, and a name sent as it is stored over one that only
// normalizes to it.
func (c OfficialAPICaller) CallerAPIKeys() map[string]string {
	keys := map[string]string{}
	add := func(sent map[string]string) {
		names := sortedNames(sent)
		for _, name := range names {
			if key := CleanAPIKey(sent[name]); key != "" && strings.TrimSpace(name) != "" {
				keys[NormalizeProviderID(name)] = key
			}
		}
		for _, name := range names {
			if key := CleanAPIKey(sent[name]); key != "" && strings.TrimSpace(name) != "" {
				keys[strings.TrimSpace(name)] = key
			}
		}
	}
	add(textEntries(c.APIKeys))
	headers := textEntries(c.Headers)
	for _, name := range sortedNames(headers) {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "x-data-gov-api-key":
			add(map[string]string{"api-data-gov": headers[name]})
		case "x-edgefetch-api-keys":
			add(textEntries(json.RawMessage(headers[name])))
		}
	}
	return keys
}

func textEntries(raw json.RawMessage) map[string]string {
	var entries map[string]any
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	texts := make(map[string]string, len(entries))
	for name, value := range entries {
		if text, ok := value.(string); ok {
			texts[name] = text
		}
	}
	return texts
}

func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// OfficialAPIKey is a key for an official API, and where it was found: "caller", "env" or "demo". A hub that finds one
// in a user's vault calls that "vault".
type OfficialAPIKey struct {
	APIKey     string `json:"apiKey"`
	Source     string `json:"source"`
	EnvKeyName string `json:"envKeyName"`
}

// OfficialAPIKeyMissing says which setting an official API still needs.
type OfficialAPIKeyMissing struct {
	EnvKeyName string `json:"envKeyName"`
	Message    string `json:"message"`
}

// OfficialAPIKeyPlan says how to find the key for one request to an official API. The user's vault comes first, under
// VaultNames, then their MCP connectors, under ConnectorSlugs. Key is the one to use when neither has a key.
type OfficialAPIKeyPlan struct {
	Adapter        string                  `json:"adapter"`
	Provider       string                  `json:"provider"`
	EnvKeyName     string                  `json:"envKeyName"`
	VaultProvider  string                  `json:"vaultProvider"`
	Injection      OfficialAPIKeyInjection `json:"injection"`
	VaultNames     []string                `json:"vaultNames"`
	ConnectorSlugs []string                `json:"connectorSlugs"`
	Key            *OfficialAPIKey         `json:"key"`
	// MissingSecret is set when the API needs a second secret that nobody configured, whichever key is used.
	MissingSecret *OfficialAPIKeyMissing `json:"missingSecret"`
	// Unconfigured is the answer when there is no key at all.
	Unconfigured OfficialAPIKeyMissing `json:"unconfigured"`
}

// PlanOfficialAPIKey plans the key for the API of an adapter at targetURL.
func PlanOfficialAPIKey(adapterID, targetURL string, caller OfficialAPICaller) OfficialAPIKeyPlan {
	adapter := strings.ToLower(strings.TrimSpace(adapterID))
	spec := ResolveOfficialAPIProviderSpecForURL(adapter, targetURL)
	names := uniqueNames(append([]string{spec.VaultProvider, spec.Provider, NormalizeProviderID(adapter), spec.EnvKeyName}, spec.Aliases...))
	plan := OfficialAPIKeyPlan{
		Adapter:        adapter,
		Provider:       spec.Provider,
		EnvKeyName:     spec.EnvKeyName,
		VaultProvider:  spec.VaultProvider,
		Injection:      OfficialAPIKeyInjection{Kind: "query", Name: "key"},
		VaultNames:     uniqueNames(normalizedNames(names)),
		ConnectorSlugs: uniqueNames(normalizedNames([]string{spec.VaultProvider, spec.Provider, adapter})),
		Unconfigured: OfficialAPIKeyMissing{EnvKeyName: spec.EnvKeyName, Message: fmt.Sprintf(
			"Official API key required for %s (%s): configure per-user Vault key %q, pass payload.apiKeys[%q], or set Worker secret %s.",
			adapter, spec.Provider, spec.VaultProvider, spec.Provider, spec.EnvKeyName)},
	}
	if spec.DefaultInjection != nil {
		plan.Injection = *spec.DefaultInjection
	}
	callerKeys := caller.CallerAPIKeys()
	plan.Key = callerOrHubKey(spec, names, callerKeys, caller.Env)
	if spec.Provider == "podcast-index" && podcastIndexSecret(callerKeys, caller.Env) == "" {
		const name = "PODCASTINDEX_API_SECRET"
		plan.MissingSecret = &OfficialAPIKeyMissing{EnvKeyName: name, Message: fmt.Sprintf(
			"Official API secret required for %s (%s): pass payload.apiKeys[%q] or set Worker secret %s alongside %s.",
			adapter, spec.Provider, name, name, spec.EnvKeyName)}
	}
	return plan
}

func callerOrHubKey(spec OfficialAPIKeyProviderSpec, names []string, callerKeys, env map[string]string) *OfficialAPIKey {
	for _, name := range names {
		for _, sent := range []string{name, NormalizeProviderID(name)} {
			if key := callerKeys[sent]; key != "" {
				return &OfficialAPIKey{APIKey: key, Source: "caller", EnvKeyName: spec.EnvKeyName}
			}
		}
	}
	for _, name := range append([]string{spec.EnvKeyName}, spec.Aliases...) {
		if name != spec.EnvKeyName && !isEnvName(name) {
			continue
		}
		if key := CleanAPIKey(env[name]); key != "" {
			return &OfficialAPIKey{APIKey: key, Source: "env", EnvKeyName: name}
		}
	}
	if key := strings.TrimSpace(spec.FallbackDemoKey); key != "" {
		return &OfficialAPIKey{APIKey: key, Source: "demo", EnvKeyName: spec.EnvKeyName}
	}
	return nil
}

// isEnvName tells an alias that names a setting (LEGISCAN_API_KEY) from one that names a provider (legiscan).
func isEnvName(alias string) bool {
	for i := 0; i < len(alias); i++ {
		c := alias[i]
		if (c < 'A' || c > 'Z') && (i == 0 || (c != '_' && (c < '0' || c > '9'))) {
			return false
		}
	}
	return len(alias) >= 3
}

func normalizedNames(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = NormalizeProviderID(name)
	}
	return out
}

func uniqueNames(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// connectorKeyHeaders are the headers of an MCP connector that can hold an API key, most telling first.
var connectorKeyHeaders = []string{
	"x-api-key", "x-data-gov-api-key", "apikey", "api-key", "api_key", "authorization-key", "uspto-api-key",
	"x-goog-api-key", "webkey", "authorization",
}

// OfficialAPIKeyFromConnector returns the API key in the credentials of an MCP connector that a user connected for the
// same provider, or "". prefix is what the API wants in front of the key.
func OfficialAPIKeyFromConnector(accessToken string, headers map[string]string, prefix string) string {
	if accessToken != "" {
		return CleanAPIKey(accessToken)
	}
	for _, wanted := range connectorKeyHeaders {
		for _, name := range sortedNames(headers) {
			value := headers[name]
			if strings.ToLower(name) != wanted || strings.TrimSpace(value) == "" {
				continue
			}
			if wanted == "authorization" && prefix == "Bearer " {
				value = withoutBearer(value)
			}
			return CleanAPIKey(value)
		}
	}
	if len(headers) == 1 {
		for _, value := range headers {
			return CleanAPIKey(value)
		}
	}
	return ""
}

func withoutBearer(value string) string {
	value = strings.TrimSpace(value)
	const scheme = "bearer"
	if len(value) > len(scheme) && strings.EqualFold(value[:len(scheme)], scheme) && strings.ContainsRune(" \t", rune(value[len(scheme)])) {
		return value[len(scheme)+1:]
	}
	return value
}
