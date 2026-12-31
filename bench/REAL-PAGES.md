# Real pages

edgefetch 2.9.33, run on 2026-12-31 from one home connection with `node bench/real-pages.mjs`.

**21 of 22 pages matched all chosen key phrases.** Median time 0.5 seconds, including the `robots.txt` check.

Results are split so full-page HTML/PDF extraction is not mixed with structured official API-twin responses (which can be much smaller than the HTML page they replace, or larger when expanding comments/data).

## Table A: Full-Page HTML & PDF Extraction (13 pages)

Origin HTML pages (including HTML layout adapters) and PDF documents fetched directly. Across the 11 Table A pages a plain HTTP client could also download, Markdown was a median **13%** of raw HTML and **102%** of visible text. On the 11 Table A HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **9/11** vs EdgeFetch **11/11** (paired median across 11 pages both fetched: Readability 3,560 tokens vs EdgeFetch 3,801 tokens).

| Page | Extractor | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [go-effective](https://go.dev/doc/effective_go) | generic | 3 / 3 | 35,718 | 24,715 | 3/3 (23,824) | 25,536 | 0.6 |
| [mdn-429](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Status/429) | generic | 2 / 2 | 52,649 | 2,909 | 2/2 (410) | 583 | 0.7 |
| [python-asyncio](https://docs.python.org/3/library/asyncio.html) | `readthedocs-sphinx` | 2 / 2 | 6,361 | 989 | 2/2 (483) | 1,374 | 0.2 |
| [k8s-overview](https://kubernetes.io/docs/concepts/overview/) | generic | 2 / 2 | 128,756 | 8,704 | 2/2 (2,374) | 2,612 | 0.9 |
| [pg-select](https://www.postgresql.org/docs/current/sql-select.html) | generic | 2 / 2 | 29,533 | 15,636 | 1/2 (13,390) | 16,920 | 0.6 |
| [rfc9110](https://www.rfc-editor.org/rfc/rfc9110.html) | `ietf-rfc` | 2 / 2 | 296,225 | 112,921 | 2/2 (105,382) | 115,341 | 0.3 |
| [wiki-robots](https://en.wikipedia.org/wiki/Robots.txt) | `mediawiki` | 2 / 2 | 83,644 | 7,786 | 2/2 (6,149) | 10,545 | 0.4 |
| [arxiv-attention-pdf](https://arxiv.org/pdf/1706.03762) | generic | 2 / 2 | n/a | n/a | n/a | 9,960 | 0.2 |
| [irs-w9-pdf](https://www.irs.gov/pub/irs-pdf/fw9.pdf) | generic | 2 / 2 | n/a | n/a | n/a | 9,450 | 0.3 |
| [hf-bert](https://huggingface.co/google-bert/bert-base-uncased) | `huggingface-card` | 2 / 2 | 65,777 | 6,538 | 1/2 (2,218) | 2,635 | 0.3 |
| [recipe-budgetbytes](https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/) | `schema-recipe` | 2 / 2 | 271,709 | 6,172 | 2/2 (3,560) | 680 | 0.9 |
| [civicplus-gulfshores](https://www.gulfshoresal.gov/AgendaCenter) | `civicplus` | 2 / 2 | 49,476 | 1,637 | 2/2 (738) | 3,801 | 0.4 |
| [courseleaf-unc](https://catalog.unc.edu/courses/comp/) | `courseleaf` | 2 / 2 | 65,497 | 17,097 | 2/2 (13,201) | 13,069 | 5.4 |

## Table B: Official API-Twin Resolution (9 pages)

Pages resolved to an official JSON, XML, RSS, or raw Markdown API endpoint (`contentSource: "twin:<id>"`). Across the 6 Table B pages a plain HTTP client could also download, Markdown was a median **7%** of raw HTML and **93%** of visible text. On the 7 Table B HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **5/7** vs EdgeFetch **6/7** (paired median across 6 pages both fetched: Readability 1,312 tokens vs EdgeFetch 1,880 tokens).

| Page | Source / Adapter | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [npm-react](https://www.npmjs.com/package/react) | `twin:npm-registry` | 2 / 2 | n/a | n/a | n/a | 361 | 1.1 |
| [crates-serde](https://crates.io/crates/serde) | `twin:crates-io` | 2 / 2 | 1,434 | 9 | 0/2 (0) | 805 | 2.5 |
| [pypi-requests](https://pypi.org/project/requests/) | `twin:pypi-project` (ok) | 2 / 2 | 83,559 | 5,412 | 2/2 (982) | 1,952 | 0.3 |
| [packagist-monolog](https://packagist.org/packages/monolog/monolog) | `twin:packagist` | 2 / 2 | 21,684 | 1,927 | 2/2 (1,641) | 1,808 | 2.4 |
| [dockerhub-postgres](https://hub.docker.com/_/postgres) | `twin:docker-hub` | 2 / 2 | 128,817 | 5,037 | 2/2 (4,575) | 7,193 | 2.3 |
| [gh-go-readme](https://github.com/golang/go) | `twin:github-repo` | 2 / 2 | 64,320 | 1,215 | 2/2 (316) | 364 | 0.5 |
| [shopify-allbirds](https://www.allbirds.com/products/mens-wool-runner-nz) | twin (rate_limited) | no: rate_limited | 210,763 | 26,316 | 2/2 (364) | 0 | 0.3 |
| [so-sorted-array](https://stackoverflow.com/questions/11227809/why-is-processing-a-sorted-array-faster-than-processing-an-unsorted-array) | `twin:stackexchange-qa` | 2 / 2 | n/a | n/a | n/a | 7,911 | 0.4 |
| [hn-dropbox](https://news.ycombinator.com/item?id=8863) | `twin:hackernews` | 2 / 2 | 24,921 | 7,093 | 1/2 (5,780) | 6,505 | 1.8 |

---

**Methodology & limitations:**
- Single home connection, internal 22-page set, no retries. Individual timings vary with cold DNS/TLS/edge latency (for example, `go.dev/doc/effective_go` took ~5.5 s on a cold run and ~0.4 s on an immediate repeat).
- Sizes are approximate tokens (4 characters per token). `n/a` in **HTML / Visible text** means the site refused a plain HTTP GET (non-2xx) or returned a PDF/non-HTML document; `n/a` in **Readability** means no plain HTML body was available for `@mozilla/readability`.
- **Readability** column runs `@mozilla/readability` (via `linkedom`) on the same plain HTTP GET HTML response with whitespace collapsed identically to **Visible text**. `plainFetch` sends the same honest `EdgeFetch (bot@edgefetch.dev)` User-Agent with `>= 1 s` per-host spacing (never spoofing a browser UA), so WAF-gated HTML pages return `n/a` while official API twins succeed. Token medians are computed strictly across paired rows where both tools succeeded (never averaging `0`-token failures into medians), and Table A vs Table B membership is fixed statically per target in `bench/compare/fetch/urls.json` so failed twins stay in Table B. To populate Readability locally, install both packages in `READABILITY_DIR` (defaults to `/tmp/readability-bench`): `mkdir -p /tmp/readability-bench && npm --prefix /tmp/readability-bench init -y && npm --prefix /tmp/readability-bench install @mozilla/readability linkedom`.
- **Key Phrases Matched** only checks whether 1–3 phrases chosen from the page source appear in the output. It does not prove that nothing was missed or that no extra boilerplate remained.
- Markdown can exceed visible text because it preserves link URLs, code formatting, or API fields.

