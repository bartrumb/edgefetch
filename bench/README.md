# Benchmarks

| What | Command | Network |
|---|---|---|
| [Real pages](REAL-PAGES.md): 22 live pages read with the `edgefetch` command | `node bench/real-pages.mjs` | yes |
| [Comparison](compare/README.md) with other search and fetch services | see its README | yes, and API keys |

The real-page table is updated with each release. Results change a little between runs, because sites do: PyPI, for
example, sometimes answers with a bot check. Version 2.9.3 reads the arXiv paper in the table badly, with its words run
together, when `pdftotext` is not installed. That is fixed for the next release.

`bench/compare` has no published table. The terms of some of the services restrict publishing comparisons, so run it with your
own keys.
