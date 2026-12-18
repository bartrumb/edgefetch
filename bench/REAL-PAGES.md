# Real pages

edgefetch 2.9.3, run on 2026-12-18 from one home connection with `node bench/real-pages.mjs`.

**21 of 22 pages were complete.** Median time 0.4 seconds, including the `robots.txt` check.
On the 17 complete pages that a plain HTTP client could also download, the Markdown was a median
4% of the size of the HTML and 63% of the size of its visible text.

| Page | Complete | HTML | Visible text | Markdown | Seconds |
|---|---|---:|---:|---:|---:|
| [go-effective](https://go.dev/doc/effective_go) | yes | 35,718 | 24,715 | 25,558 | 0.6 |
| [mdn-429](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Status/429) | yes | 52,649 | 2,909 | 895 | 0.7 |
| [python-asyncio](https://docs.python.org/3/library/asyncio.html) | yes | 6,364 | 993 | 1,377 | 0.4 |
| [k8s-overview](https://kubernetes.io/docs/concepts/overview/) | yes | 128,756 | 8,704 | 2,612 | 0.7 |
| [pg-select](https://www.postgresql.org/docs/current/sql-select.html) | yes | 29,533 | 15,636 | 17,502 | 0.5 |
| [rfc9110](https://www.rfc-editor.org/rfc/rfc9110.html) | yes | 296,225 | 112,921 | 115,355 | 0.4 |
| [wiki-robots](https://en.wikipedia.org/wiki/Robots.txt) | yes | 82,944 | 7,701 | 10,405 | 0.4 |
| [arxiv-attention-pdf](https://arxiv.org/pdf/1706.03762) | no: 1 of 2 phrases | n/a | n/a | 943 | 0.3 |
| [irs-w9-pdf](https://www.irs.gov/pub/irs-pdf/fw9.pdf) | yes | n/a | n/a | 9,723 | 0.3 |
| [npm-react](https://www.npmjs.com/package/react) | yes | n/a | n/a | 361 | 0.3 |
| [crates-serde](https://crates.io/crates/serde) | yes | n/a | n/a | 196 | 0.3 |
| [pypi-requests](https://pypi.org/project/requests/) | yes | 83,559 | 5,412 | 1,893 | 0.4 |
| [packagist-monolog](https://packagist.org/packages/monolog/monolog) | yes | 21,684 | 1,926 | 68 | 0.2 |
| [dockerhub-postgres](https://hub.docker.com/_/postgres) | yes | 142,233 | 5,036 | 6,285 | 0.3 |
| [hf-bert](https://huggingface.co/google-bert/bert-base-uncased) | yes | 65,556 | 6,154 | 2,635 | 0.3 |
| [gh-go-readme](https://github.com/golang/go) | yes | 64,478 | 1,215 | 495 | 2.9 |
| [recipe-budgetbytes](https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/) | yes | 185,525 | 6,018 | 680 | 1.3 |
| [shopify-allbirds](https://www.allbirds.com/products/mens-wool-runner-nz) | yes | 212,647 | 26,297 | 1,404 | 3.2 |
| [civicplus-gulfshores](https://www.gulfshoresal.gov/AgendaCenter) | yes | 81,755 | 3,797 | 6,665 | 0.6 |
| [courseleaf-unc](https://catalog.unc.edu/courses/comp/) | yes | 65,497 | 17,097 | 13,069 | 0.4 |
| [so-sorted-array](https://stackoverflow.com/questions/11227809/why-is-processing-a-sorted-array-faster-than-processing-an-unsorted-array) | yes | n/a | n/a | 8,035 | 0.3 |
| [hn-dropbox](https://news.ycombinator.com/item?id=8863) | yes | 24,921 | 7,093 | 4,456 | 0.6 |

Sizes are tokens, estimated at four characters each. "Complete" means that every phrase chosen for the page is in the
output. It does not mean that the output is free of leftovers, and two or three phrases cannot prove that nothing is
missing. Markdown can be larger than the visible text because it keeps link addresses, and larger or smaller than the page
when an adapter reads the site's API instead. "n/a" means the site refused a plain client or sent a PDF.
