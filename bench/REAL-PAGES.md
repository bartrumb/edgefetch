# Real pages

edgefetch 2.9.23, run on 2026-12-26 from one home connection with `node bench/real-pages.mjs`.

**22 of 22 pages matched all chosen key phrases.** Median time 0.4 seconds, including the `robots.txt` check.

Results are split so full-page HTML/PDF extraction is not mixed with structured official API-twin responses (which can be much smaller than the HTML page they replace, or larger when expanding comments/data).

## Table A: Full-Page HTML & PDF Extraction (14 pages)

Origin HTML pages (including HTML layout adapters) and PDF documents fetched directly. Across the 12 Table A pages a plain HTTP client could also download, Markdown was a median **13%** of raw HTML and **102%** of visible text.

| Page | Extractor | Key Phrases Matched | HTML | Visible text | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|
| [go-effective](https://go.dev/doc/effective_go) | generic | 3 / 3 | 35,718 | 24,715 | 25,536 | 0.6 |
| [mdn-429](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Status/429) | generic | 2 / 2 | 52,649 | 2,909 | 895 | 0.7 |
| [python-asyncio](https://docs.python.org/3/library/asyncio.html) | `readthedocs-sphinx` | 2 / 2 | 6,364 | 993 | 1,377 | 0.2 |
| [k8s-overview](https://kubernetes.io/docs/concepts/overview/) | generic | 2 / 2 | 128,756 | 8,704 | 2,612 | 0.8 |
| [pg-select](https://www.postgresql.org/docs/current/sql-select.html) | generic | 2 / 2 | 29,533 | 15,636 | 17,502 | 1.5 |
| [rfc9110](https://www.rfc-editor.org/rfc/rfc9110.html) | `ietf-rfc` | 2 / 2 | 296,225 | 112,921 | 115,341 | 0.4 |
| [wiki-robots](https://en.wikipedia.org/wiki/Robots.txt) | `mediawiki` | 2 / 2 | 83,641 | 7,786 | 10,540 | 0.4 |
| [arxiv-attention-pdf](https://arxiv.org/pdf/1706.03762) | generic | 2 / 2 | n/a | n/a | 9,960 | 0.3 |
| [irs-w9-pdf](https://www.irs.gov/pub/irs-pdf/fw9.pdf) | generic | 2 / 2 | n/a | n/a | 9,450 | 0.3 |
| [pypi-requests](https://pypi.org/project/requests/) | `pypi-project` | 2 / 2 | 83,559 | 5,412 | 1,952 | 0.4 |
| [recipe-budgetbytes](https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/) | `schema-recipe` | 2 / 2 | 185,161 | 6,018 | 680 | 0.8 |
| [shopify-allbirds](https://www.allbirds.com/products/mens-wool-runner-nz) | `shopify` | 1 / 1 | 211,534 | 26,316 | 1,404 | 1.1 |
| [civicplus-gulfshores](https://www.gulfshoresal.gov/AgendaCenter) | `civicplus` | 2 / 2 | 81,805 | 3,797 | 6,665 | 0.8 |
| [courseleaf-unc](https://catalog.unc.edu/courses/comp/) | `courseleaf` | 2 / 2 | 65,497 | 17,097 | 13,069 | 0.4 |

## Table B: Official API-Twin Resolution (8 pages)

Pages resolved to an official JSON, XML, RSS, or raw Markdown API endpoint (`contentSource: "twin:<id>"`). Across the 5 Table B pages a plain HTTP client could also download, Markdown was a median **4%** of raw HTML and **42%** of visible text.

| Page | Source / Adapter | Key Phrases Matched | HTML | Visible text | Markdown | Seconds |
|---|---|---|---:|---:|---:|---:|
| [npm-react](https://www.npmjs.com/package/react) | `twin:npm-registry` | 2 / 2 | n/a | n/a | 361 | 0.8 |
| [crates-serde](https://crates.io/crates/serde) | `twin:crates-io` | 2 / 2 | n/a | n/a | 196 | 0.3 |
| [packagist-monolog](https://packagist.org/packages/monolog/monolog) | `twin:packagist` | 2 / 2 | 21,684 | 1,927 | 68 | 0.2 |
| [dockerhub-postgres](https://hub.docker.com/_/postgres) | `twin:docker-hub` | 2 / 2 | 128,836 | 5,038 | 7,193 | 2.3 |
| [hf-bert](https://huggingface.co/google-bert/bert-base-uncased) | `twin:huggingface-card` | 2 / 2 | 65,898 | 6,342 | 2,635 | 0.3 |
| [gh-go-readme](https://github.com/golang/go) | `twin:github-repo` | 2 / 2 | 64,347 | 1,215 | 364 | 0.4 |
| [so-sorted-array](https://stackoverflow.com/questions/11227809/why-is-processing-a-sorted-array-faster-than-processing-an-unsorted-array) | `twin:stackexchange-qa` | 2 / 2 | n/a | n/a | 8,035 | 0.4 |
| [hn-dropbox](https://news.ycombinator.com/item?id=8863) | `twin:hackernews` | 1 / 1 | 24,921 | 7,093 | 6,505 | 0.6 |

---

**Methodology & limitations:**
- Single home connection, internal 22-page set, no retries. Individual timings vary with cold DNS/TLS/edge latency (for example, `go.dev/doc/effective_go` took ~5.5 s on a cold run and ~0.4 s on an immediate repeat).
- Sizes are approximate tokens (4 characters per token). `n/a` means the site refused a plain HTTP client or returned a PDF.
- **Key Phrases Matched** only checks whether 1–3 phrases chosen from the page source appear in the output. It does not prove that nothing was missed or that no extra boilerplate remained.
- Markdown can exceed visible text because it preserves link URLs, code formatting, or API fields.
