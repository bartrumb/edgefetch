# Signed requests, contact details and release checks

This page is for people who run their own hub or nodes. It covers how to sign requests so that sites can recognize
your fetcher, how to name a contact for public APIs, and how to check that a release is genuine.
[USAGE.md](USAGE.md) has the rest of the configuration.

## Signed requests (Web Bot Auth)

Request signing is a **hub-only** feature. You set one Ed25519 private key on the hub, and every connected worker node
(`--mode=agent`, Docker agent, or Home Assistant OS add-on) receives that key in memory over its authenticated
`/agent/ws` WebSocket connection. Nodes then sign outbound HTTP requests (including `robots.txt` checks) and top-level
browser page loads with [RFC 9421](https://www.rfc-editor.org/rfc/rfc9421) headers (`Signature-Agent`,
`Signature-Input`, and `Signature`). Each signature is valid for five minutes.

Standalone local runs (CLI, stdio MCP, and `--mode=server` without `--mode=hub`) do not sign requests. Web Bot Auth
requires a public HTTPS key directory on a domain you own, and releases include no shared private key because anyone
could extract it.

A signature proves identity and grants nothing by itself. Sites that block all automated traffic still block signed
requests, and EdgeFetch still stops there.

### 1. Generate a key pair

Run this somewhere private because it prints the private key:

```bash
edgefetch keygen-bot-auth
```

It prints `BOT_SIGNING_PRIVATE_KEY` (the secret seed), `BOT_SIGNING_PUBLIC_KEY`, and `BOT_KEY_ID`.

### 2. Set the key on your hub

You only configure the key in one place. Worker nodes need no signing environment variables and no add-on options.

- **Cloudflare Worker hub:**

  ```bash
  cd hub
  npx wrangler secret put BOT_SIGNING_PRIVATE_KEY
  ```

  Paste the value of `BOT_SIGNING_PRIVATE_KEY`. You can also save `BOT_SIGNING_PRIVATE_KEY` in the `/admin` secrets
  vault when `VAULT_MASTER_KEY` is configured. Optionally set `BOT_CONTACT_URL` to a page or `mailto:` address where
  site owners can reach you.

- **Self-hosted Go hub (`--mode=hub`) or Docker hub:**

  Set these environment variables on the hub:

  ```bash
  BOT_SIGNING_PRIVATE_KEY=<value from keygen-bot-auth>
  EDGEFETCH_PUBLIC_ORIGIN=https://<your-hub>
  BOT_CONTACT_URL=mailto:ops@example.com
  ```

  `EDGEFETCH_BOT_SIGNING_KEY` is still accepted on the Go hub as an alias for `BOT_SIGNING_PRIVATE_KEY`. The hub refuses
  to send the signing key over non-loopback `http://` connections.

Rotating or removing `BOT_SIGNING_PRIVATE_KEY` on the hub updates connected nodes automatically when they reconnect (or
immediately when updated through the Cloudflare hub's `/admin` secrets vault). Connected nodes receive the signing
key while connected so they can sign outbound requests locally; if a node is lost or replaced, rotate
`BOT_SIGNING_PRIVATE_KEY` on the hub and update your published key directory.

### 3. Check your public endpoints and nodes

Every hub serves three unauthenticated pages for site owners and verifiers:

| URL | Purpose |
|---|---|
| `https://<your-hub>/bot` | Public HTML bot documentation page (for Cloudflare's **Bot documentation URL** field). |
| `https://<your-hub>/.well-known/edgefetch-bot.json` | JSON policy document with active key IDs. |
| `https://<your-hub>/.well-known/http-message-signatures-directory` | Signed Ed25519 JWKS key directory (for Cloudflare's **Signature URL** field). |

Check the key directory:

```bash
curl -i https://<your-hub>/.well-known/http-message-signatures-directory
```

Expect status `200`, content type `application/http-message-signatures-directory+json`, headers `Content-Digest`,
`Signature-Input`, and `Signature`, and a JSON body with a non-empty `keys` array.

Check `/bot` in a browser or with `curl -i https://<your-hub>/bot` and expect status `200` with `text/html`. Then check
`/agents` or the MCP `list_agents` tool: connected nodes list `"bot-auth-v1"` in `capabilities` once they receive the
key.

If your hub sits behind Cloudflare, make sure Bot Fight Mode and WAF challenge rules do not challenge `/bot` or
`/.well-known/http-message-signatures-directory`.

### 4. Register with Cloudflare (BotBase)

Cloudflare lists approved Web Bot Auth bots in BotBase and marks matching signed requests as verified at the edge.

Open the submission form directly at
`https://dash.cloudflare.com/?to=/:account/application-security/botbase/form`, or navigate in the Cloudflare dashboard to
**Security Analytics > Bot analysis > BotBase > Submission form** (also under
**Security Settings > Bot Management > BotBase > Submission form**). Track review status at
**BotBase > Submission history** (`https://dash.cloudflare.com/?to=/:account/application-security/botbase/history`).

| Form field | What to enter |
|---|---|
| **Bot name** | A distinct name for your deployment (for example, `<Organization> EdgeFetch`). Do not imitate another bot. |
| **Bot documentation URL** | A public, no-login HTML page describing your bot: `https://<your-hub>/bot` (on the same domain as your key directory) or a page on your organization's site. Do **not** enter `/.well-known/http-message-signatures-directory` here. |
| **Operator** | Search for or add your **organization or business**. Cloudflare requires an organization or business entity, not an individual running a bot for personal use. |
| **Short description** | One to three plain sentences explaining what pages or feeds your deployment reads. State that it does not crawl to train AI models and that it obeys `robots.txt`, `Crawl-delay`, `Content-Signal`, and `Retry-After`. |
| **Access type** | Choose **Direct** if only your organization triggers requests from this hub. Choose **Intermediary** if external end users trigger requests through a multi-tenant service you operate. |
| **Categories** | Select the behaviors that match your use (such as **Feed Fetching**, **Search**, or **Agent**). Leave **Training** unselected unless you crawl for model training. |
| **Content use** | Choose **Immediate** (`use=immediate`) if you read transiently without storing, **Reference** (`use=reference`) if you index, excerpt, and link back, or **Full** (`use=full`) if you summarize and reproduce. |
| **Identity attestation method** | Select **Web Bot Auth**. |
| **Signature URL** | Enter the full key directory URL: `https://<your-hub>/.well-known/http-message-signatures-directory`. |

If your bot is already verified under another method, edit the existing entry under **BotBase > Bots directory > My
bots** instead of opening a duplicate submission. Cloudflare decides on each request, and the dashboard layout may
change over time.

### 5. Register with Shopify

Shopify gives signed bots higher rate limits on the stores it hosts, but only for a key directory registered with
Shopify itself; BotBase does not count. You need a Shopify store or organization account with the **Register and manage
web bots** permission. EdgeFetch recognizes Shopify stores by their responses and signs requests to them in the form
Shopify reads, which differs from the form Cloudflare reads.

1. In the Shopify admin, open **Settings > Users > Security** and choose **Add web bot** under **Web Bot Auth**.
2. Enter a bot name, your key directory URL, and the category that fits (such as **Feed fetcher**).
3. Copy the **Challenge** and sign it with your private key within an hour. This reads the key without showing it and
   prints only the signature (Node.js 22 or later):

   ```bash
   read -rp 'Challenge: ' CHALLENGE; read -rsp 'BOT_SIGNING_PRIVATE_KEY: ' KEY; echo
   CHALLENGE="$CHALLENGE" KEY="$KEY" node -e '
     const { createPrivateKey, sign } = require("node:crypto");
     const seed = Buffer.from(process.env.KEY.trim(), "base64url").subarray(0, 32);
     const der = Buffer.concat([Buffer.from("302e020100300506032b657004220420", "hex"), seed]);
     const key = createPrivateKey({ key: der, format: "der", type: "pkcs8" });
     console.log(sign(null, Buffer.from(process.env.CHALLENGE), key).toString("base64"));'
   unset KEY
   ```

4. Paste the result into **Signature** and save. The status should become **Active**.

Shopify may still limit a verified bot. See
[Identify bots with Web Bot Auth](https://shopify.dev/docs/api/usage/web-bot-auth).

### Other lists

- [Known Agents](https://knownagents.com) keeps a public list of crawlers and agents that site owners consult.
- Every hub serves `/.well-known/edgefetch-bot.json`, a machine-readable description of its policy on `robots.txt`,
  challenges, and model training, with the IDs of its active signing keys.

## Contact details for public APIs

Some public APIs ask clients to identify themselves in the User-Agent. Use your own address:

```bash
EDGEFETCH_USER_AGENT="ExampleOrg-EdgeFetch (ops@example.com)"
```

Set it on each node (the add-on option is `user_agent`).

| Service | What it asks for |
|---|---|
| SEC EDGAR | A name and a contact address in the User-Agent. |
| OpenAlex, Crossref | Optional. A `mailto:` address puts you in the "polite pool", which usually responds more steadily. |
| NCBI (PubMed) | A tool name and an email address. |

Both hubs call some of these public APIs directly for the `company` tool. Set `SEC_CONTACT` on the hub to your email
address, and it is added to the User-Agent of those calls.

## Check a release

Releases are built by GitHub Actions. `checksums.txt` is signed with the project's Ed25519 key, and each archive and
image has a GitHub build attestation. `edgefetch update` checks the signature before it installs anything, and
`npm run deploy` in `hub/` does the same for the files it downloads. To check by hand, download the archive,
`checksums.txt` and `checksums.txt.sig` from the
[latest release](https://github.com/bartrumb/edgefetch/releases/latest) into one directory. Take
[`release-signing-pub.pem`](../keys/release-signing-pub.pem) from the repository.

```bash
# The archive was built by this project's workflow on GitHub
gh attestation verify <archive> --owner bartrumb

# checksums.txt is signed with the release key (needs OpenSSL 3)
openssl pkeyutl -verify -pubin -inkey release-signing-pub.pem \
  -rawin -in checksums.txt -sigfile checksums.txt.sig

# The archive matches checksums.txt
sha256sum -c --ignore-missing checksums.txt
```

The SHA-256 of the public key in DER form is `2ed9e6f815d727738d51bc48c176f2b63d5176c92975f52943fefcf0afe03272`:

```bash
openssl pkey -pubin -in release-signing-pub.pem -outform DER | sha256sum
```

For a container image:

```bash
gh attestation verify oci://ghcr.io/bartrumb/edgefetch-agent:latest --owner bartrumb
```
