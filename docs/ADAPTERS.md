# Site adapters

EdgeFetch ships 442 site adapters. Each one teaches it to read a site better than generic HTML extraction does:
by fetching the public API or feed behind a page, or by reading the structured data in the page itself. They cover
package registries and developer sites, AI model hubs, job boards, finance, public records, health and research, and
commerce. Adapters are MIT licensed.

An adapter is one YAML file and contains no code:

```
internal/extract/adapters/<category>/<id>/
  adapter.yaml      the adapter
  fixtures/*.json   recorded pages and the output they must give
  README.md         generated
```

`npm run adapter:compile` checks all of them and writes `internal/extract/manifests/compiled.json` and `compiled.json.gz`. The Go binary embeds `compiled.json.gz`, and so does the WebAssembly module that the Cloudflare hub runs, so both give the same result.

It needs Go as well as Node.js: `hub/scripts/compile-adapters.mjs` only reads the YAML, and `internal/adaptercompile` checks
every rule and writes the files, the JSON Schema included.

[adapters/DSL.md](adapters/DSL.md) is the reference for the format. This page covers the work around it. To have a
coding agent write an adapter, give it [ADAPTER-AGENT-PROMPT.md](ADAPTER-AGENT-PROMPT.md).

## Write an adapter

1. Check that nothing handles the URL yet. A platform adapter may already cover the host.

   ```bash
   ./edgefetch adapter-where https://rubygems.org/gems/rails
   ```

2. Read the site's `robots.txt` and check `docs/adapters/removed-adapters.json`. If the domain is listed there (enforced
   by `TestNoRemovedAdaptersOrDomainsReintroduced`), or if `robots.txt` disallows the API path and public pages (or says
   `ai-input=no`), do not write a keyless adapter.

3. Create the files. The default template is for an API or feed, `--html` is for pages.

   ```bash
   cd hub
   npm run adapter:new developer/my-registry
   npm run adapter:new jobs/my-board --html
   ```

   The first line of the file points editors at the JSON Schema, which gives completion and inline errors.

4. Edit `adapter.yaml`. Fixtures are re-run on every save:

   ```bash
   npm run adapter:dev -- my-registry
   ```

5. Record a live page, then add fixtures for edge cases and for pages that must give no output.

   ```bash
   npm run adapter:compile
   npm run adapter:test -- my-registry https://registry.example.org/pkg/edgefetch --record
   npm run adapter:check
   ```

6. Commit `adapter.yaml`, the fixtures and the adapter's file in `internal/extract/testdata/adapter_goldens`, and nothing
   else. See [Generated files](#generated-files).

Adapter requests and reports of broken adapters are welcome as GitHub issues. Code pull requests need an invitation
(`.github/VOUCHED.td`) and a sign-off (`git commit -s`); see [CONTRIBUTING.md](../.github/CONTRIBUTING.md).

## What an adapter may do

- Keyless adapters (`auth_mode: pub` or `html`) use public sources that need no key. Adapters that call key-gated official APIs declare `auth_mode: key` (requiring a user-supplied API key) or `auth_mode: page-key` (opt-in page-key extraction) and remain fixture-tested in CI.
- An adapter's request is an ordinary fetch. `robots.txt`, pacing and address checks apply to it on every redirect.
- The request goes to the adapter's own domain, or to a host on a short list that is reviewed in code.
- The engine has no network access and no scripting. Body size, rows, steps and text length are bounded, and regular
  expressions run in linear time.
- All output goes through one sanitizer. An adapter cannot emit raw HTML or a link that is not public `https`.
- The compiler rejects duplicate IDs, two adapters on one host, and wildcards over a public suffix such as `*.co.uk`.

A few adapters call a Go function through `uses: legacy/<name>`, for documents that the DSL does not cover.
[go_formatters.go](../internal/extract/go_formatters.go) lists them. New adapters do not use this without a maintainer's agreement.

## Find the adapter for a URL

`adapter-where` takes a URL, an adapter ID, or the name of a formatter mode or Go function. For a URL it prints the
candidates, the route that won, the URL that will be fetched and the HTML routes that follow.

```bash
./edgefetch adapter-where https://www.congress.gov/bill/118th-congress/house-bill/50
./edgefetch adapter-where rubygems
./edgefetch adapter-where --json formatSECXBRL
```

## Generated files

`bash scripts/generate.sh --list` names the generated files: `compiled.json` (and `compiled.json.gz`), `providers/compiled.json`, `adapter.schema.json`
and every adapter `README.md`. Pull requests must not change them, and the *Generated Files Guard*
check fails if they do. This keeps adapter pull requests from conflicting with each other. CI generates them before it runs
the tests.

To test locally, run `bash scripts/generate.sh`, and drop the results before you commit:

```bash
git fetch origin main && git restore --source=origin/main --staged --worktree -- $(bash scripts/generate.sh --list)
```

Fresh copies reach main through a separate pull request. After a push to main, the *Report stale generated files* workflow
says whether they changed. The maintainer then runs `bash scripts/regen-pr.sh`, which regenerates them in a temporary
worktree and opens a pull request from a `chore/regen-<sha>` branch. The guard accepts only such branches from the
maintainer, and CI checks that regenerating changes nothing.

## Commands

```bash
npm --prefix hub run adapter:compile       # validate all adapters and write the generated files
npm --prefix hub run adapter:check         # check that they are current, and scan fixtures for secrets
npm --prefix hub run adapter:test          # recorded, damaged and hostile pages, for every adapter
```
