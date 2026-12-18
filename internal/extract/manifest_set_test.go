package extract

// EmbeddedCompiledManifestJSON returns a fresh copy of the binary's embedded manifests/compiled.json baseline bytes.
func EmbeddedCompiledManifestJSON() ([]byte, error) {
	return gunzipEmbeddedCompiledManifests()
}

// ValidateDeclarativeManifests enforces full compiler-equivalent security invariants across a manifest slice:
// per-manifest schema/host/twin/catalog validation, approved wildcard allowlist, reserved core ATS domains,
// exactOwners uniqueness + MatchesApprovedWildcard collision rejection, and same-registrable-domain twin.fetchUrl
// checks.
func ValidateDeclarativeManifests(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		m := manifests[i]
		if err := validateManifestRulesGo(&m); err != nil {
			return err
		}
	}
	return ValidateDeclarativeManifestSetClaims(manifests)
}

// ValidateDeclarativeManifestSetClaims checks manifests, already valid one by one, against each other.
func ValidateDeclarativeManifestSetClaims(manifests []DeclarativeAdapterManifest) error {
	var claims ManifestClaims
	for i := range manifests {
		if err := claims.Add(&manifests[i]); err != nil {
			return err
		}
	}
	return nil
}
