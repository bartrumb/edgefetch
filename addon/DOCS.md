# EdgeFetch Home Assistant Add-on

`EdgeFetch` runs a single static Go binary (`CGO_ENABLED=0`), **streaming Poppler `pdftotext`** (`pdf-v1`, up to 256 MiB PDFs), optional **Headless Chromium** (`browser-v1`), and **all built-in keyless YAML site adapters** inside an AppArmor-confined, privilege-dropped (`65532:65532`, `NoNewPrivs=1`, `PR_SET_DUMPABLE=0`) Alpine container (~15 MB steady-state RAM).

## Operating Modes (`mode: worker | hub`)

The add-on supports two operating modes from a single image, defaulting to `worker`:

### 1. `worker` Mode (Default — Outbound-Only Edge Worker)

Connects outbound over `wss://` to an external EdgeFetch Hub (such as a Cloudflare Worker at `https://hub.example.com` or a remote self-hosted Go Hub) with **zero inbound listening ports**:

- **`mode`:** `worker`
- **`hub_url`:** Required (`https://hub.example.com`).
- **`agent_token`:** Required (`>= 24` characters). On a Cloudflare Hub, generate one for this node's `site_id` in the dashboard (**Fleet → Node Tokens**), or add it to the `AGENT_TOKENS` secret. A dashboard token works only together with the site ID it was generated for, so set `site_id` to that same value.
- **`site_id`:** Lowercase node identifier (default `site-ha-1`).
- **`max_jobs`:** Jobs the node runs at once, `1`-`4` (default `3`). Jobs for the same site always run one after another, and one slot stays free of page renders. Set `1` on a machine with little memory.

### 2. `hub` Mode (Self-Hosted Local Hub + Supervisor Auto-Discovery)

Runs the full pure-Go EdgeFetch Hub (`POST /v1/scrape`, `POST /v1/extract`, `POST /v1/map`, `POST /v1/search`, `/mcp`, `/admin`, and BM25 collections) directly inside Home Assistant OS with **no external cloud account required**:

- **`mode`:** `hub`
- **`caller_key`:** **Required** (`>= 24` characters, stored using the Home Assistant `password` schema). Hub mode **refuses to start** if `caller_key` is empty or shorter than 24 characters. Generate a strong secret (for example `openssl rand -hex 24`) and paste it into **Caller Key**.
- **Internal-Only Supervisor Networking:** `host_network` is `false` and **no host ports are exposed**. In `hub` mode, EdgeFetch binds strictly to the container's Home Assistant Supervisor internal bridge address (`172.30.32.0/23:8080`) so only Home Assistant Core and Supervisor-network peers can reach port `8080`, never devices on your LAN.
- **Persistent Storage (`/data/hub`):** Hub state, artifacts, and BM25 indexes persist across restarts and Home Assistant backups under `/data/hub` (`0700`, owned by `65532:65532`), while `/data/options.json` remains locked to `0600` (`root:root`).
- **Supervisor Auto-Discovery:** On startup in `hub` mode, EdgeFetch announces `{"service": "edgefetch", "config": {"host": "<container-hostname>", "port": 8080}}` to `POST http://supervisor/discovery` (**never** including `caller_key` in the discovery payload). Home Assistant automatically shows a **Discovered: EdgeFetch** card under **Settings → Devices & services** (`async_step_hassio`); click **Configure** and paste your `caller_key` to finish setup.

## `robots_bypass_hosts` (External Public Domains Only)

By default (`robots_bypass_hosts: []`), EdgeFetch strictly enforces RFC 9309 `/robots.txt` rules and `Content-Signal: ai-input=no` directives on every initial URL and every HTTP redirect hop, rejecting any `respectRobots: false` request (`400 robots_required`).

Adding an external public domain suffix to `robots_bypass_hosts` (for example `docs.example.com`) allows callers to pass `respectRobots: false` **only** when fetching that specific external public domain or its subdomains. IP literals, `localhost`, single-label internal hosts (`supervisor`, `homeassistant`), and internal/LAN suffixes (`.local`, `.home.arpa`, `.lan`, `.internal`, `.localdomain`, `.corp`, `.home`, `.arpa`, `.onion`) are rejected.

In `hub` mode (and on standalone Go or Cloudflare Hubs), the Hub owner can also view startup/add-on `robots_bypass_hosts` entries and dynamically add or remove owned external public hostnames at runtime from the **Settings** tab in the `/admin` Control Center (`Owned-Host robots.txt Bypass`), persisted across restarts.

- **Unverified-Domain Trust Boundary (Owner Attestation):** `robots_bypass_hosts` **does not perform cryptographic or automated domain-ownership verification** (such as DNS TXT or `/.well-known` challenges) today — adding a domain relies on **Hub owner attestation** that you operate the domain or hold explicit written authorization to crawl it.
- **Strict External Public FQDN Scope:** Wildcards (`*`), IP literals, single-label/internal/LAN hosts, public/shared-hosting suffixes (such as `github.io` or `myshopify.com`), and `strict_robots: true` site adapters are always rejected. It **never** bypasses SSRF, DNS-rebinding, redirect IP checks, or private/LAN restrictions.
- **Full Auditability in `trace` & Logs:** Every fetch (or redirect hop) that skips `robots.txt` via `robots_bypass_hosts` is recorded in **both** the caller-visible response `trace` (`step: "robots_bypass"`, `outcome: "robots_bypassed"`, `host`, `source: "robots_bypass_hosts"`) and Hub audit logs / OTel traces (`robots_bypass_used`, `edgefetch.robots.bypassed = true`). Normal `respectRobots: true` requests still check `robots.txt` and never emit `robots_bypass`.

> [!WARNING]
> **External public domains only — never bypasses SSRF or private/LAN network restrictions.** `robots_bypass_hosts` is strictly for external public domains that you personally own and operate (or hold explicit written authorization to crawl without `robots.txt` gating), attested by the Hub owner without automated DNS/`/.well-known` verification. Never add third-party websites or internal hosts to `robots_bypass_hosts`. Even when an external host is listed in `robots_bypass_hosts`, EdgeFetch **still enforces** public HTTPS (`:443`), `RejectNonPublicPeer` SSRF dial guards (blocking RFC 1918 LANs, `172.30.32.0/23` Supervisor addresses, loopback, link-local, IPv6 ULA, `.local`, and `.home.arpa`), hop-by-hop redirect validation, `strict_robots: true` site adapters, and immediate halt on anti-bot/CAPTCHA challenges.

## Anti-Bot Evasion (Opt-In, Off by Default)

By default EdgeFetch halts immediately on anti-bot/CAPTCHA challenges, honoring `robots.txt`, `Content-Signal: ai-input=no`, HTTP 402, and SSRF target validation. For challenge-heavy sites the operator may opt in to hardening:

- **`evasion` (`false`):** Enable stealth browser hardening plus identity-aware retry with exponential backoff on 403/429/challenge responses. Never bypasses `robots.txt`, `Content-Signal`, HTTP 402, or SSRF target validation.
- **`evasion_proxies` (`""`):** Optional comma-separated egress proxy URLs (`http://user:pass@host:8000,socks5://host:1080`) that rotate the network exit *upstream* of the SSRF target check (never around it).
- **`evasion_max_attempts` (`4`):** Total render attempts per URL, clamped to `1`-`8`.

> [!WARNING]
> **Strictly opt-in.** Enabling `evasion` never weakens RFC 9309 `/robots.txt` evaluation, `Content-Signal: ai-input=no`, `HTTP 402` non-payment, or dial-time SSRF `RejectNonPublicPeer` checks. Interactive CAPTCHAs are resolved only through a paid third-party solver (2captcha/CapSolver) whose keys you configure separately (`CAPTCHA_TWOCAPTCHA_API_KEY` / `CAPTCHA_CAPSOLVER_API_KEY`); silent proof-of-work challenges self-resolve by waiting for the token cookie.

In `hub` mode, the Hub owner can also toggle evasion for the hub's own in-process rendering from the **Settings** tab in the `/admin` Control Center (`Anti-Bot Evasion`), persisted across restarts. Remote worker nodes enable evasion with their own `evasion: true` option (or `EDGEFETCH_EVASION=1`).

## Upgrading from pre-`v2.7.2` (`EdgeFetch Fat`)

In `v2.7.2`, the add-on slug changed from `edgefetch_fat` to `edgefetch`. Because Home Assistant Supervisor identifies installed add-ons by slug, upgrading from an older *EdgeFetch Fat* installation requires a one-time cutover:

1. In Home Assistant, open **Settings → Add-ons → Add-on Store** and click **⋮ → Check for updates**.
2. Select and install **EdgeFetch** (`slug: edgefetch`) from the repository.
3. Copy your `hub_url`, `agent_token`, and `site_id` values from *EdgeFetch Fat* into the new **EdgeFetch** add-on configuration and start **EdgeFetch**.
4. Stop and uninstall the retired *EdgeFetch Fat* (`edgefetch_fat`) entry.

## Home Assistant OS Browser Sandbox Policy (Fail-Closed by Default, Opt-In Toggle)

On Home Assistant OS, Home Assistant Supervisor prohibits custom per-add-on seccomp profiles and blocks unprivileged user namespaces (`CLONE_NEWUSER`) required by Chromium's Linux process sandbox. By default, EdgeFetch keeps Chromium rendering **off (fail-closed)** (`allow_no_sandbox_browser: false`) while running HTTP/2 scraping, `pdf-v1`, `artifacts-v1`, and all built-in keyless YAML adapters locally at full speed.

- **Option A — Enable on Home Assistant OS (`allow_no_sandbox_browser: true`):** In the add-on **Configuration** tab, enable **Enable Headless Chromium under HAOS AppArmor** (`allow_no_sandbox_browser: true`) and restart the add-on. Chromium will advertise `browser-v1` (`interact` and `renderMode: "always"`/`"auto"`) while still confined by Home Assistant OS AppArmor, irreversible `65532:65532` privilege drop (`NoNewPrivs=1`), and the loopback `SSRFProxy`.
- **Option B — Full OS Process Sandbox on Docker / Linux / macOS / Windows:** Pair a standard `edgefetch-agent` worker running with `--security-opt seccomp=chromium-sandbox.json` (from `deploy/seccomp/chromium-sandbox.json`), where Chromium runs with its full OS user/PID/network namespace + seccomp-BPF sandbox enabled (`sandbox: "on"`).

## Capabilities Advertised to Hub

- `artifacts-v1` — Direct streaming gzip uploads to Hub artifact storage (`PUT /agent/artifacts/<blobSha256>`).
- `pdf-v1` — Layout-preserving UTF-8 PDF text extraction via `pdftotext -layout` over `stdin`/`stdout` (zero temp files on disk).
- `browser-v1` — Advertised automatically when Chromium's OS process sandbox initializes cleanly (`sandbox: "on"`), or on Home Assistant OS when `allow_no_sandbox_browser: true` is enabled in add-on configuration.

## Defense-in-Depth Isolation

1. **Privilege Drop & Secret Lockdown:** At startup, `/data/options.json` (`0600`) is locked to `root:root` via `O_NOFOLLOW` file descriptors (with `/data` locked to `0700` `root:root` in `worker` mode, or `0710` `0:65532` traverse-only with `/data/hub` at `0700` `65532:65532` in `hub` mode) before all Go runtime threads irreversibly drop to `65532:65532` with `PR_SET_NO_NEW_PRIVS=1` and `PR_SET_DUMPABLE=0`.
2. **Pre-Fetch & Pre-Render `robots.txt` Gate:** Every URL (and every `interact` `navigate` action on browser-capable workers) checks `/robots.txt` and per-host rate limits before dialing.
3. **Home LAN & Supervisor SSRF Guard (`PublicHTTPS`, `RejectNonPublicPeer` & `SSRFProxy`):** Both the Go HTTP/2 dialer and Chromium's `CONNECT` tunnel (`--proxy-server=http://127.0.0.1:<port>`, `--proxy-bypass-list=<-loopback>`, `--host-resolver-rules="MAP * ~NOTFOUND , EXCLUDE 127.0.0.1"`, `--disable-quic`) block `supervisor`, `homeassistant:8123`, `172.30.32.0/23`, RFC 1918 LANs, loopback, link-local/metadata IPs, IPv6 ULA, `.local`, and `.home.arpa` on initial URLs, redirects, and DNS answers.
4. **Anti-Challenge Stop (by default):** If a page displays a CAPTCHA or anti-bot challenge, EdgeFetch halts immediately (`outcome: "challenge"`) and never attempts to solve, click through, or wait out challenges. Opt-in `EDGEFETCH_EVASION=1` enables stealth hardening and identity rotation with backoff; it never bypasses `robots.txt`, `Content-Signal`, SSRF, or `402` non-payment, and CAPTCHA solvers remain out of scope.
