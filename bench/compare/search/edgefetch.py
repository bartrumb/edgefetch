"""EdgeFetch search adapter for the OB-Company-News harness (https://github.com/openbenchmarks-labs/OB-Company-News).

run-search.sh copies this file to harness/adapters/edgefetch.py in a pinned checkout of that harness.

EdgeFetch has no index of its own: /v1/search fuses the upstream providers its deployment has keys for (Serper,
Brave, Tavily, SearXNG, Cloudflare, Ceramic) with reciprocal-rank fusion. Each hit keeps the upstreams that returned
it (`providers`), and the response's `via` names the upstreams used, so a run records what it actually measured.

Protocol: one request per question, the question as written, snippets only. `includeRawContent` stays off because
it fetches result pages, which the benchmark protocol forbids ("no secondary page fetch").
"""

from __future__ import annotations

import os
from typing import Any

from harness.models import Case, Hit
from harness.tool_base import WebAdapter, hit


def _parse(payload: Any) -> list[Hit]:
    body = payload or {}
    # The MCP tool reports `via`; REST /v1/search does not, so fall back to the union of the hits' upstreams.
    via = str(body.get("via") or "")
    if not via:
        upstreams = sorted({p for row in body.get("results") or [] for p in (row.get("providers") or [])})
        via = "+".join(upstreams)
    hits: list[Hit] = []
    for row in body.get("results") or []:
        item = hit(
            row.get("url"),
            row.get("title"),
            row.get("content"),
            providers=row.get("providers") or [],
            via=via,
        )
        if item:
            hits.append(item)
    return hits


def setup(
    name: str, *, mode: str = "rrf", providers: list[str] | None = None, rerank: bool | str = False
) -> WebAdapter:
    """`providers` restricts EdgeFetch to those upstreams (for example ["serper"]) for an upstream A/B.

    `rerank` is sent as-is: False pins the fused order even when the deployment sets SEARCH_RERANK_MODEL, and a model
    ID (for example "cohere/rerank-5-fast") reranks the fused head through OpenRouter, so arms compare on one run.
    """

    def build(case: Case):
        base = os.environ["EDGEFETCH_URL"].rstrip("/")
        headers = {
            "Authorization": f"Bearer {os.environ['EDGEFETCH_API_KEY']}",
            "Content-Type": "application/json",
        }
        body = {"query": case.question, "maxResults": 10, "mode": mode, "noCache": True, "rerank": rerank}
        if providers:
            body["providers"] = list(providers)
        return "POST", f"{base}/v1/search", headers, body, None, 45

    return WebAdapter(
        name,
        "https://github.com/bartrumb/edgefetch",
        ("EDGEFETCH_URL", "EDGEFETCH_API_KEY"),
        build,
        _parse,
    )
