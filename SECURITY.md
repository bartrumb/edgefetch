# Security

EdgeFetch fetches pages chosen by language models and other people, from servers nobody here controls. This page says
how to report a problem, what the software defends against, and what it leaves to you.

## Report a vulnerability

Please do not open a public issue. Use [GitHub's private reporting form](https://github.com/bartrumb/edgefetch/security/advisories/new)
or write to [bot@edgefetch.dev](mailto:bot@edgefetch.dev).

Say which version or commit, which part (node, Go hub, Cloudflare hub, Home Assistant add-on, SDK), how to reproduce
it, and what an attacker gains. You will get an answer within 7 days, and updates until a fix or an advisory is out.
Fixes go into the next release.

## What we defend against

| Threat | Defence |
|---|---|
| A page or a caller makes a node reach your private network | Only `https` on port 443 to public names is allowed. The address is checked again when the socket connects, after DNS, on every redirect and for every request a rendered page makes |
| A page carries HTML, script links or instructions for the model | Markdown is sanitized before it leaves EdgeFetch, and text that looks like a prompt injection is flagged |
| A page is built to exhaust memory or CPU | Sizes, depth, pages and time are capped; parsers and expressions run in linear time |
| Someone on the network uses your hub or node | A token is required on every address except loopback (unless you pass `--allow-unauthenticated`), and tokens are compared in constant time |
| A stolen node token is used to act as another node, or to send false results | Each node can have its own token, tied to its name. A reply is accepted only for a job that node holds, with that job's one-time nonce |
| One user of a shared hub reads another's data | Private results, collections, crawls and connected services are stored per user. Requests with custom headers or cookies are never put in the shared cache |
| A release is tampered with | Checksums are signed with a key that only jobs running from a version tag can use, and archives and images carry GitHub build attestations |

Prompt-injection flags are a hint. A model that reads web pages can still be misled by them, so do not give it the
power to do harm without asking you.

## The parts in more detail

**Nodes** open no port. They connect out to the hub over TLS 1.2+ (`internal/ws/client.go` pins classic ECDHE curves `X25519`/`P-256`/`P-384` so post-quantum hybrid key shares do not push `ClientHello` packets past PPPoE, WireGuard, or VM NAT MTU limits) and accept only fetch jobs. They are not a general proxy.

**Private networks.** Blocked are loopback, private and carrier-grade ranges (so also Tailscale), link-local addresses
including cloud metadata, and IPv6 outside global unicast, along with the ranges that embed IPv4 addresses. For direct
and `socks5://` connections, the check runs in the dialer between DNS and `connect`, so a name that changes its address
in between does not get through. When an operator configures `socks5h://`, DNS resolution is delegated to the upstream
proxy, so EdgeFetch can only reject IP literals and local names; the proxy operator must enforce private-network egress
blocks. `Authorization` and `Cookie` headers are dropped when a redirect leaves the original site.

**The browser.** Chromium renders pages in its own sandbox and sends its traffic through a local proxy that applies the
same address rules. If the sandbox is not available, as in a container without the
[seccomp profile](deploy/seccomp/chromium-sandbox.json), rendering is switched off. `EDGEFETCH_ALLOW_NO_SANDBOX=1`
overrides that; `EDGEFETCH_REQUIRE_BROWSER_SANDBOX=1` forbids the override. Chromium and `pdftotext` start with a
minimal environment, so they do not see your tokens.

| Mode reported by `list_agents` | Chromium inner userns sandbox | UID & isolation notes |
|---|---|---|
| `browserSandbox: "on"` | Enabled | Separate browser sandbox processes inside the container or host OS (default when `deploy/seccomp/chromium-sandbox.json` is attached and unprivileged user namespaces are allowed). |
| `browserSandbox: "off"` (`browserConfinement` measured at runtime) | Disabled (`EDGEFETCH_ALLOW_NO_SANDBOX=1` / `allow_no_sandbox_browser`) | One shared Chromium process (up to 2 concurrent tabs by default, capped at 4, and 8 retained `interact` sessions) runs as UID `65532` alongside the Go node process; `browserConfinement` reports the controls actually measured from `/proc/self/attr/apparmor/current` (or `/proc/self/attr/current`) and `/proc/self/status` (`apparmor:<profile>+seccomp+loopback-proxy`, `selinux:<type>+seccomp+loopback-proxy`, `seccomp+loopback-proxy`, `unconfined+loopback-proxy` including Home Assistant OS hosts with `Seccomp: 0`, or `unverified+loopback-proxy` on older nodes that do not report runtime confinement). See native renderer RCE blast radius below. |

On Ubuntu 24.04+, `kernel.apparmor_restrict_unprivileged_userns=1` blocks Chromium's inner user-namespace sandbox inside
Docker even when `deploy/seccomp/chromium-sandbox.json` is attached. See
[docs/USAGE.md](docs/USAGE.md#troubleshooting) for host options.

When a container or Home Assistant OS node runs with Chromium's inner user-namespace sandbox disabled (`browserSandbox: "off"`),
`list_agents` reports the node's runtime-measured `browserConfinement` string (for example
`apparmor:docker-default+seccomp+loopback-proxy` or `unconfined+loopback-proxy`) instead of a hardcoded label. What that
posture enforces — and where its boundary ends — is:

- **Process, UID & parent-memory separation:** the worker/add-on drops from root to unprivileged UID `65532` before opening
  network connections, runs under whatever container MAC/AppArmor profile and seccomp filter the host loaded (blocking
  `ptrace` and `process_vm_readv` when present), and controls Chromium over an unnamed stdio pipe with no remote-debugging
  TCP port. In the all-in-one image, the Hub runs separately as UID `1000` with `/data/hub` `0700`, and on Linux
  `internal/priv` sets `PR_SET_DUMPABLE=0` and `PR_SET_NO_NEW_PRIVS=1` across all Go OS threads.
- **Credential isolation:** Chromium starts with a scrubbed minimal environment containing zero Hub, OAuth, vault, or API tokens.
- **Browser-context & profile isolation (uncompromised pages):** up to 2 concurrent tabs by default (capped at 4) and 8 retained `interact` sessions share
  one Chromium process under an ephemeral `/tmp/edgefetch-chrome-*` root directory (deleted on idle shutdown), with each session
  isolated in its own ephemeral CDP `BrowserContext` so cookies and web storage do not cross sessions during normal page loads.
- **Loopback-proxy SSRF gating (uncompromised pages only):** `--proxy-server`, `--host-resolver-rules`, `--disable-quic`, and
  WebRTC UDP restrictions route normal Chromium navigations, redirects, and subresource requests through `internal/browser/proxy.go`,
  which re-validates post-DNS resolved IPs to allow public `https` on port 443 only. These are user-space browser flags, not
  kernel network enforcement.
- **Residual native renderer RCE blast radius (`browserSandbox: "off"`):** without Chromium's inner `userns`/`seccomp` renderer
  sandbox, `--proxy-server`, `--host-resolver-rules`, and CDP `BrowserContext`s stop binding once native code runs in a
  compromised renderer. Chromium shares the Go worker's network namespace, and `addon/apparmor.txt` permits `network inet/inet6
  stream/dgram` so the Go worker and loopback proxy can operate, so a V8/Blink renderer exploit gains direct outbound TCP/UDP
  egress as UID `65532` (including your LAN, RFC 1918 / RFC 4193 ranges, and link-local `169.254.169.254`) and can inspect
  concurrent tabs/sessions sharing that Chromium process. Hub secrets (`VAULT_MASTER_KEY`, OAuth grants, `/data/hub` file store
  under UID `1000`) and non-dumpable Go parent memory remain isolated across the UID/`PR_SET_DUMPABLE` boundary. For hostile
  or untrusted targets, run Chromium with its OS sandbox enabled (`browserSandbox: "on"`, enforced via
  `EDGEFETCH_REQUIRE_BROWSER_SANDBOX=1`), or place `--no-sandbox` worker containers on an egress-filtered Docker network / VLAN
  with host firewall rules blocking private subnets (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `169.254.0.0/16`,
  `fc00::/7`, `fe80::/10`; see `deploy/docker/compose.agent.yaml` and [What is left to you](#what-is-left-to-you)).

**The local API** (`edgefetch serve`, `desktop`) works without a token on loopback only. It rejects requests with a
foreign `Host` or `Origin`, so a web page in your browser cannot use it.

**Hub sign-in.** OAuth clients may redirect to loopback addresses, or to `https` hosts listed in `OAUTH_REDIRECT_ALLOWLIST`
(exact host match unless written as `*.domain` or `.domain`, with an optional `/path` prefix; see
[docs/USAGE.md](docs/USAGE.md#ai-app-oauth-callback-hosts) for known AI-app callback hosts; custom schemes such as
`cursor://` are rejected). When Google's `oauth-redirect*.googleusercontent.com` relay hosts are listed, EdgeFetch
restricts them to Gemini's `/(r|a)/user_bound_custom-mcp-<id>` paths (no subdomains, query, fragment, dot segments,
non-443 ports, or encoded slashes) so arbitrary Google Cloud projects cannot claim those hosts. Setting
`EDGEFETCH_OAUTH_REGISTER_LOG=1` (off by default) logs secret-free refusal diagnostics for `/oauth/register` without
logging credentials, query strings, or the request body. Refresh tokens change on every use; for confidential clients
there is a 30-second idempotent refresh grace window to tolerate concurrent retries, and reusing an older token ends the
whole grant. GitHub sign-in is off until you configure it, admits invited accounts only by default, and identifies the
owner by numeric account id, because names can be taken over.

**The Home Assistant add-on** starts as root to lock its options file, then drops to an unprivileged user before it
opens a connection. An AppArmor profile limits it. It may call the Supervisor API, which it uses to announce itself in
hub mode; it has no access to the Home Assistant API and no host network.

**Site adapters** are YAML. They contain no code, and they cannot see secrets or choose a private address.

**Stored credential vault.** `VAULT_MASTER_KEY` is fed directly into `HKDF-SHA256` (no slow password stretching) and
must be high-entropy random bytes generated with `openssl rand -hex 32` — never a human passphrase. Back it up separately
from the database: losing the key makes stored credentials unrecoverable. Changing the key requires re-entering stored
secrets; if a master key is compromised, rotate it and revoke/rotate the downstream credentials encrypted under it.
Current AES-256-GCM envelopes bind user ID, row ID, and origin in AAD (blocking cross-user and cross-row ciphertext
substitution), but do not include a secret version counter, so an attacker with write access to the database could roll
back a single row to an older ciphertext captured under the same key.

**robots.txt** is a courtesy, not a security boundary, but people ask. Callers cannot switch it off. Hub and node
operators can exempt external public domains (a hostname entry such as `example.com`, or `*.example.com`, which is the
same entry: both cover the host and all its subdomains; public suffixes, shared-hosting domains whose subdomains belong
to other tenants such as `amazonaws.com` or `wordpress.com`, IP literals and internal/LAN hosts are refused) via
`ROBOTS_BYPASS_HOSTS` / `EDGEFETCH_ROBOTS_BYPASS_HOSTS` or `/admin` Settings, and each bypassed fetch is recorded. A
browser render checks the page's documents and the `http(s)` requests of its frames and workers; it cannot check
WebSocket handshakes, which the DevTools protocol does not let it pause. Explicit `429`, `5xx`, and non-timeout
mid-stream read errors on `/robots.txt` discard partial rules and hold requests for 60 seconds (`robots_unreachable`). A
5-second response-body tarpit timeout applies complete lines already received for 60 seconds, pre-header connect or DNS
timeouts proceed and re-check after 60 seconds, and missing (`4xx` other than `429`) or chains exceeding five redirects
proceed and cache for up to 24 hours. The browser extension in `extensions/browser-clipper` is a user-initiated tab
clipper only; remote browser-node mode has been removed.

## What is left to you

- Use random tokens of 32 bytes (`openssl rand -hex 32`), one per node, so that you can revoke one without the rest.
- Put nodes that render pages or read PDFs on a guest network or VLAN if the machine can reach things you care about.
  Browsers and PDF parsers have bugs, and a sandbox escape would land on that machine.
- Set `allowed_hosts` on a node that only ever needs a few sites.
- Keep the hub behind HTTPS. Nodes and SDKs refuse a plain `http` hub unless it is on the same machine, or a container
  name you allowed with `EDGEFETCH_ALLOW_INSECURE_DOCKER_HUB=1`.
- Update. Chromium in the images is as old as the image.

## Check a download

```bash
gh attestation verify edgefetch_<version>_linux_amd64.tar.gz --repo bartrumb/edgefetch
```

`checksums.txt` and `release-manifest.json` are also signed with the Ed25519 key in
[`keys/release-signing-pub.pem`](keys/release-signing-pub.pem). The same key is built into the program, and
`edgefetch update` checks the signature before it installs anything.

## Past findings

[docs/SECURITY-LOG.md](docs/SECURITY-LOG.md) describes the kinds of bugs found in this code so far.
