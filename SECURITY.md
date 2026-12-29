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
| `browserSandbox: "off"` (`browserConfinement: "container-mac+loopback-proxy"`) | Disabled (`EDGEFETCH_ALLOW_NO_SANDBOX=1` / `allow_no_sandbox_browser`) | Chromium shares UID `65532` with the Go worker process inside the container; relies on container MAC/AppArmor, unnamed stdio pipe, scrubbed env, ephemeral profile dir, and the loopback CONNECT proxy below. |

On Ubuntu 24.04+, `kernel.apparmor_restrict_unprivileged_userns=1` blocks Chromium's inner user-namespace sandbox inside
Docker even when `deploy/seccomp/chromium-sandbox.json` is attached. See
[docs/USAGE.md](docs/USAGE.md#troubleshooting) for host options.

When a container or Home Assistant OS node runs with Chromium's inner user-namespace sandbox disabled (`browserSandbox: "off"`),
`list_agents` reports `browserConfinement: "container-mac+loopback-proxy"`. The compensating isolation layers enforced on those
nodes are:

- **Process & MAC confinement:** the add-on drops from root to an unprivileged user (UID `65532`) before opening network connections, runs
  under its container MAC / AppArmor profile, and controls Chromium over an unnamed stdio pipe with no remote-debugging TCP port.
- **Credential isolation:** Chromium starts with a scrubbed minimal environment containing zero Hub, OAuth, vault, or API tokens.
- **Filesystem & session isolation:** each browser instance uses a fresh ephemeral temporary profile directory (no host cookies
  or saved logins) that is removed on exit.
- **Local-network / SSRF isolation:** Chromium has no direct DNS or egress; every navigation, redirect, and subresource request
  transits the node's loopback proxy, which re-validates post-DNS resolved IPs to allow public `https` on port 443 only.

**The local API** (`edgefetch serve`, `desktop`) works without a token on loopback only. It rejects requests with a
foreign `Host` or `Origin`, so a web page in your browser cannot use it.

**Hub sign-in.** OAuth clients may redirect to loopback addresses, or to `https` hosts in `OAUTH_REDIRECT_ALLOWLIST`
(see [docs/USAGE.md](docs/USAGE.md#ai-app-oauth-callback-hosts) for known AI-app callback hosts; custom schemes such as
`cursor://` are rejected). When Google's `oauth-redirect*.googleusercontent.com` relay hosts are listed, EdgeFetch
restricts them to Gemini's `/(r|a)/user_bound_custom-mcp-<id>` paths (no subdomains, query, fragment, dot segments,
non-443 ports, or encoded slashes) so arbitrary Google Cloud projects cannot claim those hosts. Setting
`EDGEFETCH_OAUTH_REGISTER_LOG=1` (off by default) logs secret-free refusal diagnostics for `/oauth/register` without
logging credentials, query strings, or the request body. Refresh
tokens change on every use, and a reused old one ends the whole grant. GitHub sign-in is off until you configure it,
admits invited accounts only by default, and identifies the owner by numeric account id, because names can be taken
over.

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
operators can exempt external public domains (explicit names or `*.domain`; IP literals and internal/LAN hosts remain
blocked) via `ROBOTS_BYPASS_HOSTS` / `EDGEFETCH_ROBOTS_BYPASS_HOSTS` or `/admin` Settings, and each bypassed fetch is
recorded. Explicit `429`, `5xx`, and non-timeout mid-stream read errors on `/robots.txt` discard partial rules and hold
requests for 60 seconds (`robots_unreachable`). A 5-second response-body tarpit timeout applies complete lines already
received for 60 seconds, pre-header connect or DNS timeouts proceed and re-check after 60 seconds, and missing (`4xx`
other than `429`) or chains exceeding five redirects proceed and cache for up to 24 hours. The browser extension in
`extensions/browser-clipper` is a user-initiated tab clipper only; remote browser-node mode has been removed.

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
