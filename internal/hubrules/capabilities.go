package hubrules

// CapabilitiesInput carries only boolean binding/secret presence flags and the hub version; raw secret values never
// cross the boundary.
type CapabilitiesInput struct {
	Version           string `json:"version"`
	HasMeta           bool   `json:"hasMeta"`
	HasArtifacts      bool   `json:"hasArtifacts"`
	HasIngest         bool   `json:"hasIngest"`
	HasSearch         bool   `json:"hasSearch"`
	HasAIWebsearch    bool   `json:"hasAiWebsearch"`
	Serper            bool   `json:"serper"`
	Brave             bool   `json:"brave"`
	Tavily            bool   `json:"tavily"`
	Searxng           bool   `json:"searxng"`
	CloudflareAccount bool   `json:"cloudflareAccount"`
	CloudflareToken   bool   `json:"cloudflareToken"`
	Ceramic           bool   `json:"ceramic"`
	BotPrivateKey     bool   `json:"botPrivateKey"`
	BotPublicKey      bool   `json:"botPublicKey"`
}

// HubCapabilitiesFlags lists the 14 boolean capabilities reported by GET /v1/capabilities.
type HubCapabilitiesFlags struct {
	Fetch          bool `json:"fetch"`
	Scrape         bool `json:"scrape"`
	Extract        bool `json:"extract"`
	Map            bool `json:"map"`
	Crawl          bool `json:"crawl"`
	Interact       bool `json:"interact"`
	MCP            bool `json:"mcp"`
	OAuth          bool `json:"oauth"`
	Artifacts      bool `json:"artifacts"`
	Tracking       bool `json:"tracking"`
	IngestWorkflow bool `json:"ingestWorkflow"`
	Search         bool `json:"search"`
	WebSearch      bool `json:"webSearch"`
	WebBotAuth     bool `json:"webBotAuth"`
}

// HubCapabilities is the JSON payload returned by GET /v1/capabilities.
type HubCapabilities struct {
	Version         string               `json:"version"`
	Capabilities    HubCapabilitiesFlags `json:"capabilities"`
	SearchProviders []string             `json:"searchProviders"`
}

// BuildCapabilities derives the capability matrix and ordered search provider list from configured bindings and keys.
func BuildCapabilities(in CapabilitiesInput) HubCapabilities {
	cloudflareSearch := in.HasAIWebsearch || (in.CloudflareAccount && in.CloudflareToken)
	webProviders := make([]string, 0, 6)
	if in.Serper {
		webProviders = append(webProviders, "serper")
	}
	if in.Brave {
		webProviders = append(webProviders, "brave")
	}
	if in.Tavily {
		webProviders = append(webProviders, "tavily")
	}
	if in.Searxng {
		webProviders = append(webProviders, "searxng")
	}
	if cloudflareSearch {
		webProviders = append(webProviders, "cloudflare")
	}
	if in.Ceramic {
		webProviders = append(webProviders, "ceramic")
	}
	searchProviders := make([]string, 0, 2+len(webProviders))
	searchProviders = append(searchProviders, "edge-map")
	if in.HasSearch {
		searchProviders = append(searchProviders, "d1-fts5")
	}
	searchProviders = append(searchProviders, webProviders...)
	return HubCapabilities{
		Version: in.Version,
		Capabilities: HubCapabilitiesFlags{
			Fetch:          true,
			Scrape:         true,
			Extract:        true,
			Map:            true,
			Crawl:          in.HasMeta,
			Interact:       true,
			MCP:            true,
			OAuth:          true,
			Artifacts:      in.HasArtifacts,
			Tracking:       in.HasMeta,
			IngestWorkflow: in.HasIngest,
			Search:         in.HasSearch || len(webProviders) > 0,
			WebSearch:      len(webProviders) > 0,
			WebBotAuth:     in.BotPrivateKey || in.BotPublicKey,
		},
		SearchProviders: searchProviders,
	}
}
