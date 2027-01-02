# Real pages

edgefetch 2.9.37, run on 2027-01-02 from one home connection with `node bench/real-pages.mjs`.

**19 of 22 pages matched all chosen key phrases.** Median time 0.9 seconds, including the `robots.txt` check.

Results are split so full-page HTML/PDF extraction is not mixed with structured official API-twin responses (which can be much smaller than the HTML page they replace, or larger when expanding comments/data).

## Table A: Full-Page HTML & PDF Extraction (13 pages)

Origin HTML pages (including HTML layout adapters) and PDF documents fetched directly. Across the 7 Table A pages a plain HTTP client could also download, Markdown was a median **4%** of raw HTML and **40%** of visible text. On the 9 Table A HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **7/9** vs EdgeFetch **7/9** (paired median across 7 pages both fetched: Readability 2,374 tokens vs EdgeFetch 2,612 tokens).

| Page | Extractor | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [go-effective](https://go.dev/doc/effective_go) | generic | 3 / 3 | n/a | n/a | n/a | 25,534 | 0.6 |
| [mdn-429](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Status/429) | generic | 2 / 2 | 52,649 | 2,909 | 2/2 (410) | 583 | 0.9 |
| [python-asyncio](https://docs.python.org/3/library/asyncio.html) | `readthedocs-sphinx` | 2 / 2 | 6,361 | 989 | 2/2 (483) | 1,374 | 0.3 |
| [k8s-overview](https://kubernetes.io/docs/concepts/overview/) | generic | 2 / 2 | 128,756 | 8,704 | 2/2 (2,374) | 2,612 | 5.9 |
| [pg-select](https://www.postgresql.org/docs/current/sql-select.html) | generic | 2 / 2 | 29,533 | 15,636 | 1/2 (13,390) | 16,920 | 1.4 |
| [rfc9110](https://www.rfc-editor.org/rfc/rfc9110.html) | generic | no: error | 296,225 | 112,921 | 2/2 (105,382) | 0 | 15.2 |
| [wiki-robots](https://en.wikipedia.org/wiki/Robots.txt) | `mediawiki` | 2 / 2 | 83,644 | 7,786 | 2/2 (6,149) | 10,545 | 0.4 |
| [arxiv-attention-pdf](https://arxiv.org/pdf/1706.03762) | generic | 2 / 2 | n/a | n/a | n/a | 9,960 | 0.3 |
| [irs-w9-pdf](https://www.irs.gov/pub/irs-pdf/fw9.pdf) | generic | 2 / 2 | n/a | n/a | n/a | 9,450 | 0.4 |
| [hf-bert](https://huggingface.co/google-bert/bert-base-uncased) | `huggingface-card` | 2 / 2 | 65,781 | 6,630 | 1/2 (2,218) | 2,635 | 0.4 |
| [recipe-budgetbytes](https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/) | `schema-recipe` | 2 / 2 | 271,721 | 6,169 | 2/2 (3,560) | 680 | 0.9 |
| [civicplus-gulfshores](https://www.gulfshoresal.gov/AgendaCenter) | `civicplus` | 2 / 2 | n/a | n/a | n/a | 3,801 | 0.5 |
| [courseleaf-unc](https://catalog.unc.edu/courses/comp/) | generic | no: error | 65,497 | 17,097 | 2/2 (13,201) | 0 | 15.2 |

## Table B: Official API-Twin Resolution (9 pages)

Pages resolved to an official JSON, XML, RSS, or raw Markdown API endpoint (`contentSource: "twin:<id>"`). Across the 5 Table B pages a plain HTTP client could also download, Markdown was a median **6%** of raw HTML and **94%** of visible text. On the 5 Table B HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **4/5** vs EdgeFetch **5/5** (paired median across 4 pages both fetched: Readability 1,312 tokens vs EdgeFetch 1,880 tokens).

| Page | Source / Adapter | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [npm-react](https://www.npmjs.com/package/react) | `twin:npm-registry` | 2 / 2 | n/a | n/a | n/a | 361 | 5.6 |
| [crates-serde](https://crates.io/crates/serde) | `twin:crates-io` | 2 / 2 | 1,461 | 9 | 0/2 (0) | 805 | 7.6 |
| [pypi-requests](https://pypi.org/project/requests/) | `twin:pypi-project` (ok) | 2 / 2 | 83,559 | 5,412 | 2/2 (982) | 1,952 | 0.4 |
| [packagist-monolog](https://packagist.org/packages/monolog/monolog) | `twin:packagist` | 2 / 2 | 21,684 | 1,927 | 2/2 (1,641) | 1,808 | 2.6 |
| [dockerhub-postgres](https://hub.docker.com/_/postgres) | `twin:docker-hub` | 2 / 2 | 128,833 | 5,037 | 2/2 (4,575) | 7,192 | 2.4 |
| [gh-go-readme](https://github.com/golang/go) | `twin:github-repo` | 2 / 2 | 64,316 | 1,215 | 2/2 (316) | 364 | 0.6 |
| [shopify-allbirds](https://www.allbirds.com/products/mens-wool-runner-nz) | twin (rate_limited) | no: rate_limited | n/a | n/a | n/a | 0 | 0.3 |
| [so-sorted-array](https://stackoverflow.com/questions/11227809/why-is-processing-a-sorted-array-faster-than-processing-an-unsorted-array) | `twin:stackexchange-qa` | 2 / 2 | n/a | n/a | n/a | 7,988 | 16.2 |
| [hn-dropbox](https://news.ycombinator.com/item?id=8863) | `twin:hackernews` | 2 / 2 | n/a | n/a | n/a | 6,505 | 1.1 |

---

**Methodology & limitations:**
- Single home connection, internal 22-page set, no retries. Individual timings vary with cold DNS/TLS/edge latency (for example, `go.dev/doc/effective_go` took ~5.5 s on a cold run and ~0.4 s on an immediate repeat).
- Sizes are approximate tokens (4 characters per token). `n/a` in **HTML / Visible text** means the site refused a plain HTTP GET (non-2xx) or returned a PDF/non-HTML document; `n/a` in **Readability** means no plain HTML body was available for `@mozilla/readability`.
- **Readability** column runs `@mozilla/readability` (via `linkedom`) on the same plain HTTP GET HTML response with whitespace collapsed identically to **Visible text**. `plainFetch` sends the same honest `EdgeFetch (bot@edgefetch.dev)` User-Agent with `>= 1 s` per-host spacing (never spoofing a browser UA), so WAF-gated HTML pages return `n/a` while official API twins succeed. Token medians are computed strictly across paired rows where both tools succeeded (never averaging `0`-token failures into medians), and Table A vs Table B membership is fixed statically per target in `bench/compare/fetch/urls.json` so failed twins stay in Table B. To populate Readability locally, install both packages in `READABILITY_DIR` (defaults to `/tmp/readability-bench`): `mkdir -p /tmp/readability-bench && npm --prefix /tmp/readability-bench init -y && npm --prefix /tmp/readability-bench install @mozilla/readability linkedom`.
- **Key Phrases Matched** only checks whether 1–3 phrases chosen from the page source appear in the output. It does not prove that nothing was missed or that no extra boilerplate remained.
- Markdown can exceed visible text because it preserves link URLs, code formatting, or API fields.
