# Signed requests, contact details and release checks

This page is for people who run their own hub or nodes. It covers how to sign requests so that sites can recognize
your fetcher, how to name a contact for public APIs, and how to check that a release is genuine.
[USAGE.md](USAGE.md) has the rest of the configuration.

## Signed requests (Web Bot Auth)

A node can sign its requests with an Ed25519 key, following [RFC 9421](https://www.rfc-editor.org/rfc/rfc9421) and the
Web Bot Auth drafts. Your hub publishes the public key. A site or its firewall can then check that a request came from
you, and not from someone who copied your User-Agent.

A signature proves identity and grants nothing by itself. Sites that block all automated traffic still block signed
requests, and EdgeFetch still stops there. Keys are per operator: releases contain none, because a shared key could be
abused by anyone and would be blocked for everyone.

### Set it up

1. Create a key pair. This prints the private key, so run it somewhere private.

   ```bash
   edgefetch keygen-bot-auth
   ```

2. Give the hub the private key, so that it can publish and sign its key directory. On Cloudflare, in `hub/`:

   ```bash
   npx wrangler secret put BOT_SIGNING_PRIVATE_KEY
   ```

   Paste the value printed for `EDGEFETCH_BOT_SIGNING_KEY`. On a self-hosted hub, set that value as
   `EDGEFETCH_BOT_SIGNING_KEY` or `BOT_SIGNING_PRIVATE_KEY`. Set `BOT_CONTACT_URL` to a page or `mailto:` address where
   site owners can reach you.

3. Give every node the same key. Nodes make the requests to sites, so without this step nothing is signed.

   ```bash
   EDGEFETCH_BOT_SIGNING_KEY=<private key>
   EDGEFETCH_BOT_DIRECTORY_URL=https://<your-hub>/.well-known/http-message-signatures-directory
   ```

   The second setting is optional. Without it, the node derives the address from its first hub URL.

4. Check the directory:

   ```bash
   curl -i https://<your-hub>/.well-known/http-message-signatures-directory
   ```

   Expect status 200, the content type `application/http-message-signatures-directory+json`, the headers
   `Content-Digest`, `Signature-Input` and `Signature`, and a JSON body whose `keys` list is not empty.

Signed requests carry `Signature-Agent` (your hub's origin), `Signature-Input` (with `tag="web-bot-auth"`) and
`Signature`. Each signature is valid for five minutes.

### Register with Cloudflare

Cloudflare can list your fetcher as a verified bot. Sites that allow verified bots then let its signed requests through.

1. In the Cloudflare dashboard, open **Manage Account > Configurations > Bot Submission Form**.
2. Set **Verification Method** to **Request Signature**.
3. Under **Validation Instructions**, enter the address of your key directory.
4. Describe what you really use it for. EdgeFetch reads pages on request for a person or an agent. If you run it
   differently, say so. A link to [SECURITY.md](../SECURITY.md) answers most questions about `robots.txt` and
   challenges.

Cloudflare decides on each request, and the dashboard may have changed since this was written.

### Other lists

- [Known Agents](https://knownagents.com) keeps a public list of crawlers and agents that site owners consult.
- Every hub serves `/.well-known/edgefetch-bot.json`, a description of its policy on `robots.txt`, challenges and
  model training, with the IDs of its active signing keys.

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

On the Cloudflare hub, the `company` tool calls some of these APIs from the Worker itself. Set the Worker variable
`SEC_CONTACT` to your email address, and it is added to the User-Agent of those calls.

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
