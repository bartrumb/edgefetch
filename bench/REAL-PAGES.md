# Real pages

edgefetch 2.9.30, run on 2026-12-28 from one home connection with `node bench/real-pages.mjs`.

**22 of 22 pages matched all chosen key phrases.** Median time 0.5 seconds, including the `robots.txt` check.

Results are split so full-page HTML/PDF extraction is not mixed with structured official API-twin responses (which can be much smaller than the HTML page they replace, or larger when expanding comments/data).

## Table A: Full-Page HTML & PDF Extraction (14 pages)

Origin HTML pages (including HTML layout adapters) and PDF documents fetched directly. Across the 12 Table A pages a plain HTTP client could also download, Markdown was a median **13%** of raw HTML and **102%** of visible text. On the 12 Table A HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **10/12** (median 4,608 tokens) vs EdgeFetch **12/12** (median 6,665 tokens).

| Page | Extractor | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [go-effective](https://go.dev/doc/effective_go) | generic | 3 / 3 | 35,718 | 24,715 | 3/3 (24,883) | 25,536 | 0.8 |
| [mdn-429](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Status/429) | generic | 2 / 2 | 52,649 | 2,909 | 2/2 (4,608) | 895 | 0.8 |
| [python-asyncio](https://docs.python.org/3/library/asyncio.html) | `readthedocs-sphinx` | 2 / 2 | 6,361 | 989 | 2/2 (480) | 1,374 | 0.3 |
| [k8s-overview](https://kubernetes.io/docs/concepts/overview/) | generic | 2 / 2 | 128,756 | 8,704 | 2/2 (2,372) | 2,612 | 6.0 |
| [pg-select](https://www.postgresql.org/docs/current/sql-select.html) | generic | 2 / 2 | 29,533 | 15,636 | 1/2 (14,192) | 17,502 | 1.5 |
| [rfc9110](https://www.rfc-editor.org/rfc/rfc9110.html) | `ietf-rfc` | 2 / 2 | 296,225 | 112,921 | 2/2 (130,583) | 115,341 | 0.4 |
| [wiki-robots](https://en.wikipedia.org/wiki/Robots.txt) | `mediawiki` | 2 / 2 | 83,644 | 7,786 | 2/2 (6,186) | 10,540 | 0.4 |
| [arxiv-attention-pdf](https://arxiv.org/pdf/1706.03762) | generic | 2 / 2 | n/a | n/a | n/a | 9,960 | 0.4 |
| [irs-w9-pdf](https://www.irs.gov/pub/irs-pdf/fw9.pdf) | generic | 2 / 2 | n/a | n/a | n/a | 9,450 | 0.4 |
| [pypi-requests](https://pypi.org/project/requests/) | `pypi-project` | 2 / 2 | 83,559 | 5,412 | 2/2 (1,405) | 1,952 | 0.4 |
| [recipe-budgetbytes](https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/) | `schema-recipe` | 2 / 2 | 184,346 | 6,173 | 2/2 (3,629) | 680 | 0.9 |
| [shopify-allbirds](https://www.allbirds.com/products/mens-wool-runner-nz) | `shopify` | 2 / 2 | 211,535 | 26,316 | 2/2 (925) | 1,404 | 6.4 |
| [civicplus-gulfshores](https://www.gulfshoresal.gov/AgendaCenter) | `civicplus` | 2 / 2 | 81,805 | 3,797 | 0/2 (2,606) | 6,665 | 1.3 |
| [courseleaf-unc](https://catalog.unc.edu/courses/comp/) | `courseleaf` | 2 / 2 | 65,497 | 17,097 | 2/2 (13,394) | 13,069 | 0.5 |

## Table B: Official API-Twin Resolution (8 pages)

Pages resolved to an official JSON, XML, RSS, or raw Markdown API endpoint (`contentSource: "twin:<id>"`). Across the 6 Table B pages a plain HTTP client could also download, Markdown was a median **6%** of raw HTML and **92%** of visible text. On the 6 Table B HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **2/6** (median 4,603 tokens) vs EdgeFetch **6/6** (median 2,635 tokens).

| Page | Source / Adapter | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|---:|
| [npm-react](https://www.npmjs.com/package/react) | `twin:npm-registry` | 2 / 2 | n/a | n/a | n/a | 361 | 0.4 |
| [crates-serde](https://crates.io/crates/serde) | `twin:crates-io` | 2 / 2 | 1,434 | 9 | 0/2 (0) | 196 | 0.3 |
| [packagist-monolog](https://packagist.org/packages/monolog/monolog) | `twin:packagist` | 2 / 2 | 21,684 | 1,927 | 2/2 (8,559) | 68 | 0.2 |
| [dockerhub-postgres](https://hub.docker.com/_/postgres) | `twin:docker-hub` | 2 / 2 | 128,818 | 5,038 | 2/2 (4,603) | 7,193 | 2.4 |
| [hf-bert](https://huggingface.co/google-bert/bert-base-uncased) | `twin:huggingface-card` | 2 / 2 | 65,900 | 6,397 | 1/2 (2,316) | 2,635 | 0.3 |
| [gh-go-readme](https://github.com/golang/go) | `twin:github-repo` | 2 / 2 | 64,343 | 1,215 | 1/2 (305) | 364 | 0.6 |
| [so-sorted-array](https://stackoverflow.com/questions/11227809/why-is-processing-a-sorted-array-faster-than-processing-an-unsorted-array) | `twin:stackexchange-qa` | 2 / 2 | n/a | n/a | n/a | 8,035 | 0.5 |
| [hn-dropbox](https://news.ycombinator.com/item?id=8863) | `twin:hackernews` | 2 / 2 | 24,921 | 7,093 | 0/2 (5,790) | 6,505 | 1.2 |

---

**Methodology & limitations:**
- Single home connection, internal 22-page set, no retries. Individual timings vary with cold DNS/TLS/edge latency (for example, `go.dev/doc/effective_go` took ~5.5 s on a cold run and ~0.4 s on an immediate repeat).
- Sizes are approximate tokens (4 characters per token). `n/a` in **HTML / Visible text** means the site refused a plain HTTP GET (non-2xx) or returned a PDF/non-HTML document; `n/a` in **Readability** means no plain HTML body was available for `@mozilla/readability`.
- **Readability** column runs `@mozilla/readability` (via `linkedom`) on the same plain HTTP GET HTML response as a minimal `curl` + Readability baseline.
- **Key Phrases Matched** only checks whether 1–3 phrases chosen from the page source appear in the output. It does not prove that nothing was missed or that no extra boilerplate remained.
- Markdown can exceed visible text because it preserves link URLs, code formatting, or API fields.
