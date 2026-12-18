package mcpfed

import "fmt"

// SanitizeCallToolRPCResponse sanitizes a complete downstream JSON-RPC tools/call response (result or error)
// in a single Go pass, enforcing H3/M10 block, byte, depth, and secret-redaction budgets.
func SanitizeCallToolRPCResponse(
	rpcObj OrderedObject,
	serverSlug, serverName, remoteOrigin, toolName, sanitizeBaseURL, selfHost string,
	tokenRefreshed bool,
	activeSecret *VaultSecretPayload,
) (status int, body OrderedObject) {
	return SanitizeCallToolRPCResponseWithExtra(
		rpcObj, serverSlug, serverName, remoteOrigin, toolName,
		sanitizeBaseURL, selfHost, tokenRefreshed, activeSecret,
	)
}

// FirstPartyRegistryEntries returns every first-party preset (for listings and tests).
func FirstPartyRegistryEntries() []NormalizedMCPRegistryEntry {
	presets := firstPartyPresets()
	out := make([]NormalizedMCPRegistryEntry, 0, len(presets))
	for _, p := range presets {
		out = append(out, p.entry)
	}
	return out
}

// IsHubPlainConfigName reports whether a managed name is non-secret plain config.
func IsHubPlainConfigName(name string) bool { return hubPlainConfigNames[name] }

// CanonicalizeRobotsBypassHost validates and canonicalizes a single external public domain name for robots_bypass_hosts.
func CanonicalizeRobotsBypassHost(raw string) (string, error) {
	canon, hErr := ValidateAdminRobotsBypassHost(raw, false)
	if hErr != nil {
		return "", fmt.Errorf("%s: %s", hErr.Error, hErr.Message)
	}
	return canon, nil
}
