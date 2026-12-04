package extract

// PlatformTwinAdapterFormatPrefix marks a Wave 2A platform companion twin whose payload is formatted by an
// adapter's own `dslV2` twin spec instead of a Go jsonMode. The hub passes the mode after `json:` to
// `format_wave2a_json`, so the full PlatformTwinCandidate.FormatMode is `json:adapter:<adapterId>`.
const PlatformTwinAdapterFormatPrefix = "adapter:"

// PlatformTwinAdapterFormatMode returns the PlatformTwinCandidate.FormatMode that formats with adapterID's dslV2 spec.
func PlatformTwinAdapterFormatMode(adapterID string) string {
	return "json:" + PlatformTwinAdapterFormatPrefix + adapterID
}

// FormatAdapterTwinDSLV2 formats a platform companion twin payload with the first twin route of adapterID
// that declares `dslV2`. The same YAML spec serves the adapter's own twin routes, so there is one formatter.
func FormatAdapterTwinDSLV2(adapterID string, rawBytes []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	if adapterID == "" || len(rawBytes) == 0 || len(rawBytes) > wave2aMaxJSONBytes {
		return nil, false
	}
	manifest := loadRegistry().byID[adapterID]
	if manifest == nil {
		return nil, false
	}
	for i := range manifest.Routes {
		if spec := manifest.Routes[i].DSLV2; spec != nil {
			return formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, map[string]string{})
		}
	}
	return nil, false
}
