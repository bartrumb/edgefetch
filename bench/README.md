# Benchmarks

| What | Command | Network |
|---|---|---|
| [Real pages](REAL-PAGES.md): 22 live pages read with the `edgefetch` command | `node bench/real-pages.mjs` | yes |
| [MCP contract & multi-model eval](mcp-eval.mjs): direct Go CLI/stdio + full 20-tool `/mcp` contract checks + 4-model OpenRouter tool-use harness (Claude, GPT, Gemini, Grok) across `--target cloud\|go\|both` | `node bench/mcp-eval.mjs --target both --url <hub-url>` | yes, and keys |
| [Comparison](compare/README.md) with other search and fetch services | see its README | yes, and API keys |

The real-page table is updated with each release. Results change a little between runs, because sites do: PyPI, for
example, sometimes answers with a bot check.

`bench/compare` keeps raw per-query outputs untracked locally (the terms of some services restrict republishing raw responses); summary methodology and caveats are on `edgefetch.dev/concepts/search/`.
