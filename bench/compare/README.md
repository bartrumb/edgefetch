# EdgeFetch vs Tavily, Firecrawl and TinyFish

Two live benchmarks that put EdgeFetch next to hosted web-data APIs. Both need API keys and make real requests; the
offline extraction benchmark is still `node bench/run-bench.mjs`.

| Track | Question it answers | Providers |
|---|---|---|
| Search | Do the returned snippets answer a factual company-news question? | EdgeFetch `/v1/search`, Tavily basic and advanced, Firecrawl `/v2/search`, TinyFish Search |
| Fetch | Given a URL, is the main content returned, and how compactly? | EdgeFetch `/v1/scrape`, Tavily Extract basic and advanced, Firecrawl `/v2/scrape`, TinyFetch |

## Setup

```sh
cp bench/compare/.env.example bench/compare/.env   # then fill in the keys you have
```

Keys are read from `bench/compare/.env` (gitignored) and never printed. A provider with no key is skipped.

## Search track

```sh
bench/compare/search/run-search.sh                    # all five endpoints, 100 questions, graded
bench/compare/search/run-search.sh --limit 10         # quick check
bench/compare/search/run-search.sh --search-only      # collect results without the LLM grading step
```

This reuses the [OB-Company-News](https://github.com/openbenchmarks-labs/OB-Company-News) harness (MIT), pinned to
commit `3795e8c`, with its extractor, judge, metrics and existing Tavily, Firecrawl and TinyFish adapters unchanged.
The script adds one adapter, [`search/edgefetch.py`](search/edgefetch.py), and runs the public 100-question split
([`openbenchmarks/OB-Company-News`](https://huggingface.co/datasets/openbenchmarks/OB-Company-News), pinned).

- **Protocol:** one request per question, question as written, snippets only. EdgeFetch's `includeRawContent` stays
  off because the protocol forbids fetching result pages.
- **Metrics:** extracted-answer accuracy, AR@1 and AR@5 (gold answer in the top 1 or 5 snippets), latency, snippet
  tokens and $ per 1,000 correct answers.
- **Comparability:** the published leaderboard uses a private 300-question set. Public-split numbers show the same
  ordering but are not the published scores; the rows carry their answers, so they are not contamination-free.
- **EdgeFetch is not one engine.** `/v1/search` fuses the upstream search providers its deployment has keys for
  (Serper, Brave, Tavily, SearXNG, Cloudflare, Ceramic). Each hit records its upstreams (`providers`, `via`), and a
  published EdgeFetch score must name them. `search/edgefetch.yaml` prices EdgeFetch at 0.0 meaning "not priced":
  set it to your upstream's per-query price first.
- **Cost of a full run:** about 300 Tavily credits (basic + advanced), 200 Firecrawl credits, and the extractor and
  judge model calls. TinyFish Search is free but capped at 30 requests a minute, so its 100 questions take ~4 min.

Requires Python 3.11+, git and curl.

**No OpenAI key or Bedrock access?** Collect with `--search-only` and grade with Claude instead:
[`search/claude-grade/`](search/claude-grade/PROMPTS.md) packs the results into anonymized, shuffled batches,
gives the harness's extraction and judging prompts word for word, and scores the verdicts. One grader for every
endpoint keeps the comparison fair within a run, but the scores are not comparable with the published board. Per-question verdicts from graded EdgeFetch runs are published in [`search/published/`](search/published/).

## Fetch track

```sh
node bench/compare/fetch/verify-gold.mjs                         # check the gold phrases against the live pages
node bench/compare/fetch/run-fetch.mjs                           # every provider with keys, all URLs
node bench/compare/fetch/run-fetch.mjs --providers edgefetch,tinyfish --limit 5
```

[`fetch/urls.json`](fetch/urls.json) holds 22 pages across docs, specs, reference, PDFs, JavaScript-rendered package
pages, a model card, a code host, a recipe, a Shopify product, civic and course catalogs, a bot-walled Q&A page and a
discussion thread. Each page lists gold phrases from its main content. `verify-gold.mjs` checks them against the raw
page source, so the gold set does not come from any provider's output. Pages whose raw source cannot show them
(bot walls, client rendering, PDFs) are marked `goldVerifiedBy` and were checked in a real browser or the document.

Per page and provider:

- **Success:** the provider returned at least 100 characters of content without an error.
- **Recall:** the share of the page's gold phrases in the output, after normalizing case, entities, emphasis and
  whitespace. A page is **correct** when recall is 100%.
- **Tokens:** output length at ~4 characters per token, the same rule for every provider. Fewer tokens at full recall
  means less boilerplate sent to the model.
- **Latency:** wall-clock time of the request, from the machine running the benchmark.
- **$ / 1K correct pages:** list price per page ÷ correct-page rate (sources in [`fetch/providers.mjs`](fetch/providers.mjs)).
  EdgeFetch is self-hosted and has no list price.

Every provider fetches live: TinyFetch `ttl: 0`, Firecrawl `maxAge: 0`, EdgeFetch `maxAgeMs: 0`. Requests are paced
per provider (Firecrawl's free plan allows 10 scrapes a minute). Results go to `bench/compare/results/` (gitignored):
`results.json` with every score and `summary.md` with the tables. Page contents are not saved.

## Before publishing

- Read each provider's terms. Some restrict benchmarking or competitive use of their outputs; TinyFish's terms bar
  using the service or its outputs to build a competing product.
- Name the date, the EdgeFetch version and its search upstreams, and the region the benchmark ran from.
- Recall checks that the content is present, not that the output is clean. Read a sample of outputs before claiming
  a quality win.
