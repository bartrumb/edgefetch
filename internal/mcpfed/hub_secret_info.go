package mcpfed

// HubSecretInfo explains one admin-visible hub key: what it does, what it adds, and where an operator gets it.
// It is the single source for the /admin info buttons (via WASM `hub_secrets_catalog`) and the public
// edgefetch.dev API-keys page, so every managed and bootstrap name must have an entry (enforced by tests).
type HubSecretInfo struct {
	Name string `json:"name"`
	// What the key does inside EdgeFetch.
	What string `json:"what"`
	// Benefit of setting it (what works better or becomes available).
	Benefit string `json:"benefit"`
	// Obtain says where the value comes from.
	Obtain string `json:"obtain"`
	// URL is an optional https:// link for obtaining it or reading the provider's docs.
	URL string `json:"url,omitempty"`
}

var hubSecretInfo = map[string]HubSecretInfo{
	"SERPER_API_KEY": {
		What:    "Google results for the search tool through Serper.dev's SERP API.",
		Benefit: "Broad, fresh open-web results; the default first engine for search. Each query costs one Serper credit.",
		Obtain:  "Sign up at Serper.dev and copy the API key from the dashboard.",
		URL:     "https://serper.dev",
	},
	"BRAVE_API_KEY": {
		What:    "Brave Search API results for the search tool, from Brave's independent index.",
		Benefit: "A second independent index for better coverage and fallback when another engine is rate limited.",
		Obtain:  "Subscribe to a Brave Search API plan and create a key in the API dashboard.",
		URL:     "https://brave.com/search/api/",
	},
	"TAVILY_API_KEY": {
		What:    "Tavily Search API as a search fallback (basic depth, one credit per query).",
		Benefit: "Keeps search answering when the primary engines fail or return too few results.",
		Obtain:  "Create an account at Tavily and copy the API key.",
		URL:     "https://app.tavily.com",
	},
	"CERAMIC_API_KEY": {
		What:    "Direct Ceramic.ai search, used only when a request asks for providers: [\"ceramic\"].",
		Benefit: "Lets you compare or use Ceramic's index explicitly; never used by default.",
		Obtain:  "Request an API key from Ceramic.ai.",
		URL:     "https://ceramic.ai",
	},
	"SEARXNG_URL": {
		What:    "Base URL of a SearXNG metasearch instance you run, queried through its JSON API.",
		Benefit: "Keyless, self-hosted open-web search with no per-query cost. http:// is allowed only for localhost.",
		Obtain:  "Deploy SearXNG (with the json output format enabled) and enter its base URL.",
		URL:     "https://docs.searxng.org",
	},
	"EDGEFETCH_LLM_PROVIDER": {
		What:    "Which LLM provider the agent tool and /v1/agent use when a request does not name one.",
		Benefit: "Pins research and JSON-schema extraction to the provider you pay for or trust.",
		Obtain:  "Plain config: enter a provider name supported by your deployment (for example openai or anthropic).",
	},
	"EDGEFETCH_LLM_BASE_URL": {
		What:    "Base URL of an OpenAI-compatible chat API for the agent tool (Ollama, LM Studio, vLLM, a gateway).",
		Benefit: "Runs agent research on your own or a self-hosted model; per-request llm.baseUrl must match this prefix.",
		Obtain:  "Plain config: the /v1 base URL of your OpenAI-compatible server.",
	},
	"EDGEFETCH_LLM_API_KEY": {
		What:    "API key sent to EDGEFETCH_LLM_BASE_URL.",
		Benefit: "Authenticates the agent tool to a hosted OpenAI-compatible endpoint.",
		Obtain:  "From the provider behind EDGEFETCH_LLM_BASE_URL (leave unset for a local Ollama).",
	},
	"EDGEFETCH_LLM_MODEL": {
		What:    "Default model name for the agent tool.",
		Benefit: "Chooses the cost and quality trade-off for research and extraction without per-request settings.",
		Obtain:  "Plain config: a model id your configured provider serves.",
	},
	"OPENAI_API_KEY": {
		What:    "OpenAI models for the agent tool and LLM-assisted extraction.",
		Benefit: "Enables multi-step research and semantic JSON-schema extraction using OpenAI models.",
		Obtain:  "Create a secret key in the OpenAI platform dashboard.",
		URL:     "https://platform.openai.com/api-keys",
	},
	"OPENROUTER_API_KEY": {
		What:    "OpenRouter as the LLM provider for the agent tool.",
		Benefit: "One key for many hosted models, so you can switch models without new accounts.",
		Obtain:  "Create a key in your OpenRouter account.",
		URL:     "https://openrouter.ai/keys",
	},
	"ANTHROPIC_API_KEY": {
		What:    "Anthropic Claude models for the agent tool and LLM-assisted extraction.",
		Benefit: "Enables multi-step research and JSON-schema extraction using Claude.",
		Obtain:  "Create an API key in the Anthropic Console.",
		URL:     "https://console.anthropic.com/settings/keys",
	},
	"GEMINI_API_KEY": {
		What:    "Google Gemini models for the agent tool and LLM-assisted extraction.",
		Benefit: "Enables agent research using Gemini models.",
		Obtain:  "Create an API key in Google AI Studio.",
		URL:     "https://aistudio.google.com/apikey",
	},
	"OLLAMA_HOST": {
		What:    "URL of an Ollama server for local models in the agent tool.",
		Benefit: "Offline, no-cost agent research on your own hardware. http:// is allowed only for localhost.",
		Obtain:  "Install Ollama and enter its URL (default http://127.0.0.1:11434).",
		URL:     "https://ollama.com",
	},
	"FIRECRAWL_API_URL": {
		What:    "Firecrawl endpoint for the heavy-SPA scrape fallback (defaults to Firecrawl's cloud API when a key is set).",
		Benefit: "Lets a self-hosted Firecrawl handle JavaScript-heavy pages when no browser node is available.",
		Obtain:  "Plain config: the base URL of your self-hosted Firecrawl, or leave unset for the cloud API.",
		URL:     "https://docs.firecrawl.dev",
	},
	"FIRECRAWL_API_KEY": {
		What:    "Firecrawl API key for the heavy-SPA scrape fallback.",
		Benefit: "Rescues JavaScript-only pages that return empty HTML. Never used on robots.txt blocks, 403/429 responses or challenges.",
		Obtain:  "Create an API key in the Firecrawl dashboard.",
		URL:     "https://www.firecrawl.dev/app/api-keys",
	},
	"CRAWL4AI_API_URL": {
		What:    "URL of a self-hosted Crawl4AI server used as a rendering fallback.",
		Benefit: "Adds a self-hosted browser renderer for JavaScript-heavy pages.",
		Obtain:  "Plain config: deploy Crawl4AI and enter its base URL.",
		URL:     "https://docs.crawl4ai.com",
	},
	"CRAWL4AI_API_TOKEN": {
		What:    "Bearer token for an authenticated Crawl4AI instance.",
		Benefit: "Lets EdgeFetch call a Crawl4AI server that requires authentication.",
		Obtain:  "The API token configured on your Crawl4AI deployment.",
	},
	"PDF_OCR_URL": {
		What:    "Endpoint of an OCR service for scanned PDFs (used together with PDF_OCR_TOKEN).",
		Benefit: "Turns image-only PDF pages into text instead of returning them empty.",
		Obtain:  "Plain config: the base URL of your OCR service.",
	},
	"PDF_OCR_TOKEN": {
		What:    "Bearer token for the PDF OCR service at PDF_OCR_URL.",
		Benefit: "Authenticates OCR requests so scanned PDFs can be read.",
		Obtain:  "The token issued by your OCR service.",
	},
	"OTEL_EXPORTER_OTLP_HEADERS": {
		What:    "Headers (for example an API key) sent with OpenTelemetry traces to your OTLP collector.",
		Benefit: "Ships request traces to your own observability backend (Honeycomb, Grafana, etc.).",
		Obtain:  "From your observability vendor, in key=value form (for example x-honeycomb-team=...).",
		URL:     "https://opentelemetry.io/docs/specs/otel/protocol/exporter/",
	},
	"WEBHOOK_SECRET": {
		What:    "Default HMAC-SHA256 signing secret for async /v1/crawl webhooks.",
		Benefit: "Receivers can verify that webhook deliveries really came from this hub.",
		Obtain:  "Generate a random value (for example openssl rand -hex 32) and share it with the receiver.",
	},
	"GOOGLE_MAPS_API_KEY": {
		What:    "Google Places API (New) Text Search for the company tool when no Google Maps MCP is connected.",
		Benefit: "Adds business addresses, phone numbers and ratings to company lookups. Billed to your Google Cloud project.",
		Obtain:  "Enable the Places API (New) in Google Cloud and create an API key.",
		URL:     "https://developers.google.com/maps/documentation/places/web-service/get-api-key",
	},
	"GLAMA_API_KEY": {
		What:    "Glama MCP directory search for discover_mcps (skipped without a key).",
		Benefit: "Finds more remote MCP connectors than the official MCP Registry alone.",
		Obtain:  "Request API access from Glama.",
		URL:     "https://glama.ai",
	},
	"CLOUDFLARE_ACCOUNT_ID": {
		What:    "Cloudflare account that owns the Web Search (AI Gateway) usage, paired with CLOUDFLARE_WEBSEARCH_API_TOKEN.",
		Benefit: "Enables Cloudflare Web Search over REST when the Worker has no AI binding.",
		Obtain:  "Copy it from the Cloudflare dashboard (account home or any zone overview).",
		URL:     "https://developers.cloudflare.com/fundamentals/account/find-account-and-zone-ids/",
	},
	"CLOUDFLARE_WEBSEARCH_API_TOKEN": {
		What:    "Cloudflare API token for the Web Search API.",
		Benefit: "Adds Cloudflare Web Search (Ceramic, Exa or Linkup engines) as a search provider.",
		Obtain:  "Create a Cloudflare API token with AI Gateway permissions.",
		URL:     "https://dash.cloudflare.com/profile/api-tokens",
	},
	"CLOUDFLARE_AI_GATEWAY_ID": {
		What:    "AI Gateway id that Cloudflare Web Search requests go through (default: \"default\").",
		Benefit: "Routes search usage through the gateway where you track logs and spend.",
		Obtain:  "Plain config: the gateway name in Cloudflare AI > AI Gateway.",
		URL:     "https://developers.cloudflare.com/ai-gateway/",
	},
	"CLOUDFLARE_WEBSEARCH_PROVIDER": {
		What:    "Engine behind Cloudflare Web Search: ceramic, exa or linkup.",
		Benefit: "exa or linkup joins the default search fallback chain; ceramic stays opt-in per request.",
		Obtain:  "Plain config: choose one of ceramic, exa, linkup.",
	},
	"CLOUDFLARE_WEBSEARCH_BYOK_ALIAS": {
		What:    "Alias of your own engine key stored in AI Gateway (bring your own key).",
		Benefit: "Bills Web Search to your own Exa or Linkup account instead of Cloudflare's.",
		Obtain:  "Plain config: the alias you gave the provider key in AI Gateway.",
		URL:     "https://developers.cloudflare.com/ai-gateway/",
	},
	"CAPTCHA_TWOCAPTCHA_API_KEY": {
		What:    "2captcha API key for resolving interactive CAPTCHAs (reCAPTCHA, hCaptcha, Turnstile) on browser renders.",
		Benefit: "Lets a browser node pass interactive CAPTCHAs through 2captcha, used with CapSolver for failover.",
		Obtain:  "Create an account at 2captcha and copy the API key from the dashboard.",
		URL:     "https://2captcha.com",
	},
	"CAPTCHA_CAPSOLVER_API_KEY": {
		What:    "CapSolver API key for resolving interactive CAPTCHAs (reCAPTCHA, hCaptcha, Turnstile, AWS WAF) on browser renders.",
		Benefit: "Adds a second solving provider for redundancy and failover when 2captcha is unavailable or out of credits.",
		Obtain:  "Create an account at CapSolver and copy the API key from the dashboard.",
		URL:     "https://www.capsolver.com",
	},

	"CALLER_TOKEN": {
		What:    "Owner token for /admin, the REST API (/v1/*) and /mcp.",
		Benefit: "Required: it is how you and your tools authenticate to the hub.",
		Obtain:  "Generate 24+ random characters (openssl rand -hex 24) and set it at deployment.",
	},
	"CALLER_TOKEN_PREVIOUS": {
		What:    "Previous owner token, still accepted while you rotate CALLER_TOKEN.",
		Benefit: "Rotate the owner token without breaking clients that still use the old one; remove it after the switch.",
		Obtain:  "Set it to the old CALLER_TOKEN value during rotation.",
	},
	"MCP_TOKEN": {
		What:    "Separate bearer token accepted by /mcp and the API.",
		Benefit: "Give MCP clients their own token so you can revoke it without changing the owner token.",
		Obtain:  "Generate 24+ random characters and set it at deployment.",
	},
	"VAULT_MASTER_KEY": {
		What:    "Master key that encrypts stored MCP connector credentials, per-user API keys and these overrides (AES-256-GCM).",
		Benefit: "Required to save any secret from /admin. Changing it makes previously stored secrets unreadable.",
		Obtain:  "Generate 24+ random characters, set it at deployment and keep a backup.",
	},
	"SESSION_SECRET": {
		What:    "HS256 signing secret for admin session tokens (falls back to CALLER_TOKEN when unset).",
		Benefit: "Lets you rotate sessions independently of the owner token.",
		Obtain:  "Generate 24+ random characters and set it at deployment.",
	},
	"GITHUB_CLIENT_SECRET": {
		What:    "GitHub OAuth App client secret for multi-user sign-in.",
		Benefit: "Lets teammates sign in to /admin with GitHub instead of sharing the owner token.",
		Obtain:  "Create a GitHub OAuth App (Settings > Developer settings) and generate a client secret.",
		URL:     "https://github.com/settings/developers",
	},
	"AGENT_TOKEN": {
		What:    "Shared token crawler nodes present when they connect to the hub (WSS /agent/ws).",
		Benefit: "Required for your own crawler nodes to join; keeps strangers from registering workers.",
		Obtain:  "Generate 24+ random characters; use the same value on the hub and each node.",
	},
	"AGENT_TOKENS": {
		What:    "Per-node tokens as a JSON map {\"site-id\": \"token\"}, instead of one shared AGENT_TOKEN.",
		Benefit: "Revoke one node without re-keying the whole fleet.",
		Obtain:  "Generate a 24+ character token per node and set the JSON map at deployment.",
	},
	"BOT_SIGNING_PRIVATE_KEY": {
		What:    "Ed25519 private key for RFC 9421 Web Bot Auth request signatures.",
		Benefit: "Sites can cryptographically verify that requests come from your EdgeFetch deployment.",
		Obtain:  "Generate it with edgefetch keygen-bot-auth and publish the public key it prints.",
		URL:     "https://datatracker.ietf.org/doc/draft-meunier-web-bot-auth-architecture/",
	},
}

func hubSecretInfoFor(name string) *HubSecretInfo {
	info, ok := hubSecretInfo[name]
	if !ok {
		return nil
	}
	info.Name = name
	return &info
}

// HubSecretInfos returns info for every managed name (display order) followed by every bootstrap name.
func HubSecretInfos() []HubSecretInfo {
	out := make([]HubSecretInfo, 0, len(hubManagedSecretNames)+len(hubBootstrapSecretNames))
	for _, list := range [][]string{hubManagedSecretNames, hubBootstrapSecretNames} {
		for _, name := range list {
			info, ok := hubSecretInfo[name]
			if !ok {
				continue
			}
			info.Name = name
			out = append(out, info)
		}
	}
	return out
}
