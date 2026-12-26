# Contributing

Bug reports, broken-page reports, adapter requests, and private security reports are welcome from everyone. Code pull requests go through a vouch gate (`VOUCHED.td`) because CI handles signing credentials.

## What helps most

- **A page that comes out wrong.** `edgefetch bug-report <url>` writes a report without your tokens.
- **A site that needs an adapter.** Send a few public example URLs.
- **A page wrongly reported as blocked**, or a block reported as a page. Attach the HTML if you can.
- **How it runs on your machine**: macOS, FreeBSD, OpenWrt, a NAS, a Raspberry Pi.

Report security problems privately, as [SECURITY.md](../SECURITY.md) explains. Everyone taking part follows the
[Code of Conduct](CODE_OF_CONDUCT.md).

## Sending code

Pull requests from accounts that are not in [`VOUCHED.td`](VOUCHED.td) are stopped before CI runs,
because CI handles credentials. Open an issue first, say what you want to change, and the maintainer will add you.

A site adapter is a good first change. Adapters are YAML files without code. Pick a
[`good first issue`](https://github.com/bartrumb/edgefetch/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22),
comment on it, and follow [docs/ADAPTERS.md](../docs/ADAPTERS.md). To have a coding agent write it, give the agent
[docs/ADAPTER-AGENT-PROMPT.md](../docs/ADAPTER-AGENT-PROMPT.md).

## Rules for changes

1. **Do not weaken politeness.** `robots.txt`, `Crawl-delay`, `Retry-After` and the private-network checks stay as
   strict as they are. An adapter may only use paths that the site's `robots.txt` allows.
2. **Do not get around blocks.** Disguising the browser, solving challenges and rotating proxies are out of scope. A
   refusal is the answer.
3. **No surprise traffic.** Commands contact nobody but the sites you ask for. Telemetry and update checks are opt-in,
   and `DO_NOT_TRACK=1` turns both off.
4. **Logic is written once, in Go.** The Cloudflare hub calls it through WebAssembly. TypeScript in `hub/` connects it
   to Cloudflare's services and does nothing more.
5. **Few dependencies.** Go has one module besides the standard library, the Worker has two packages. Ask before adding
   another.
6. **Every request has a deadline**, and every body is read or closed.
7. **A fix comes with a test** that failed before it. An adapter comes with a recorded fixture.

[AGENTS.md](../AGENTS.md) has the same rules in more detail for coding agents, and
[docs/INTERNALS.md](../docs/INTERNALS.md) explains how the parts work together.

## Running the checks

Go 1.26 or newer:

```bash
gofmt -l cmd internal
go vet ./...
go test ./...
```

The Cloudflare hub needs Node.js 22.5 or newer, and Go:

```bash
cd hub
npm ci
npm run type-check
npm test
```

Adapters, also from `hub/`:

```bash
npm run adapter:check
npm run adapter:test
```

## License

Sign off each commit (`git commit -s`) to certify the [Developer Certificate of Origin](https://developercertificate.org/).
You license your change under the [MIT License](../LICENSE), which covers the entire repository (CLI, worker nodes, hubs,
SDKs, and site adapters). There is no separate agreement to sign.
