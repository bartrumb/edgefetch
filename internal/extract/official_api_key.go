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

// OfficialAPIKeyAnswer is the key to use for an official API, or what is missing.
type OfficialAPIKeyAnswer struct {
	OK            bool   `json:"ok"`
	Adapter       string `json:"adapter"`
	Provider      string `json:"provider"`
	VaultProvider string `json:"vaultProvider"`
	// EnvKeyName is the setting that holds the key, or the one that is missing.
	EnvKeyName string                   `json:"envKeyName"`
	Injection  *OfficialAPIKeyInjection `json:"injection,omitempty"`
	APIKey     string                   `json:"apiKey,omitempty"`
	// Source is where the key was found: "vault", "caller", "env" or "demo".
	Source string `json:"source,omitempty"`
	// RequiresPrivateVisibility says that the key is the user's own, so what it reads is too.
	RequiresPrivateVisibility bool   `json:"requiresPrivateVisibility"`
	Outcome                   string `json:"outcome,omitempty"`
	Status                    int    `json:"status,omitempty"`
	Error                     string `json:"error,omitempty"`
	Message                   string `json:"message,omitempty"`
}

func (a OfficialAPIKeyAnswer) use(key, source string) OfficialAPIKeyAnswer {
	a.OK, a.APIKey, a.Source = true, key, source
	a.RequiresPrivateVisibility = source == "vault" || source == "caller"
	return a
}

func (a OfficialAPIKeyAnswer) need(setting, message string) OfficialAPIKeyAnswer {
	a.Injection, a.EnvKeyName, a.Message = nil, setting, message
	a.Outcome, a.Status, a.Error = "key_required", 422, "key_required"
	return a
}

// OfficialAPIKeyPlan says how to find the key for one request to an official API. The user's vault comes first, under
// VaultNames, then their MCP connectors, under ConnectorSlugs.
type OfficialAPIKeyPlan struct {
	VaultNames     []string `json:"vaultNames"`
	ConnectorSlugs []string `json:"connectorSlugs"`
	// Prefix is what the API wants in front of the key.
	Prefix string `json:"prefix"`
	// WithStored is the answer for a user who stored a key; the hub fills it in.
	WithStored OfficialAPIKeyAnswer `json:"withStored"`
	// WithoutStored is the answer for everybody else: the key in the request, the hub's own, or the provider's demo key.
	WithoutStored OfficialAPIKeyAnswer `json:"withoutStored"`
}

// PlanOfficialAPIKey plans the key for the API of an adapter at targetURL.
func PlanOfficialAPIKey(adapterID, targetURL string, caller OfficialAPICaller) OfficialAPIKeyPlan {
	adapter := strings.ToLower(strings.TrimSpace(adapterID))
	spec := ResolveOfficialAPIProviderSpecForURL(adapter, targetURL)
	names := uniqueNames(append([]string{spec.VaultProvider, spec.Provider, NormalizeProviderID(adapter), spec.EnvKeyName}, spec.Aliases...))
	injection := OfficialAPIKeyInjection{Kind: "query", Name: "key"}
	if spec.DefaultInjection != nil {
		injection = *spec.DefaultInjection
	}
	answer := OfficialAPIKeyAnswer{
		Adapter: adapter, Provider: spec.Provider, VaultProvider: spec.VaultProvider, EnvKeyName: spec.EnvKeyName, Injection: &injection,
	}
	plan := OfficialAPIKeyPlan{
		VaultNames:     uniqueNames(normalizedNames(names)),
		ConnectorSlugs: uniqueNames(normalizedNames([]string{spec.VaultProvider, spec.Provider, adapter})),
		Prefix:         injection.Prefix,
		WithStored:     answer.use("", "vault"),
	}
	callerKeys := caller.CallerAPIKeys()
	key, source, setting := callerOrHubKey(spec, names, callerKeys, caller.Env)
	if key == "" {
		plan.WithoutStored = answer.need(spec.EnvKeyName, fmt.Sprintf(
			"Official API key required for %s (%s): configure per-user Vault key %q, pass payload.apiKeys[%q], or set Worker secret %s.",
			adapter, spec.Provider, spec.VaultProvider, spec.Provider, spec.EnvKeyName))
	} else {
		plan.WithoutStored = answer.use(key, source)
		plan.WithoutStored.EnvKeyName = setting
	}
	if spec.Provider == "podcast-index" && podcastIndexSecret(callerKeys, caller.Env) == "" {
		const name = "PODCASTINDEX_API_SECRET"
		missing := answer.need(name, fmt.Sprintf(
			"Official API secret required for %s (%s): pass payload.apiKeys[%q] or set Worker secret %s alongside %s.",
			adapter, spec.Provider, name, name, spec.EnvKeyName))
		plan.WithStored = missing
		if key != "" {
			plan.WithoutStored = missing
		}
	}
	return plan
}

// callerOrHubKey finds the key of a request without a stored one, where it was, and the setting it belongs to.
func callerOrHubKey(spec OfficialAPIKeyProviderSpec, names []string, callerKeys, env map[string]string) (key, source, setting string) {
	for _, name := range names {
		for _, sent := range []string{name, NormalizeProviderID(name)} {
			if key := callerKeys[sent]; key != "" {
				return key, "caller", spec.EnvKeyName
			}
		}
	}
	for _, name := range append([]string{spec.EnvKeyName}, spec.Aliases...) {
		if name != spec.EnvKeyName && !isEnvName(name) {
			continue
		}
		if key := CleanAPIKey(env[name]); key != "" {
			return key, "env", name
		}
	}
	if key := strings.TrimSpace(spec.FallbackDemoKey); key != "" {
		return key, "demo", spec.EnvKeyName
	}
	return "", "", ""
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
