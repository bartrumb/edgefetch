#!/usr/bin/env python3
"""Grade a --search-only run with Claude instead of the harness's OpenAI extractor and Bedrock judge.

Blind, two-phase, following the harness's own prompts (PROMPTS.md):

  pack          Anonymize every (question, endpoint) result, shuffle, and split into batches. Extraction batches
                hold the question and snippets only (no gold, no endpoint name). Judging batches add the gold
                answer and the top-5 snippets. key.json maps item ids back to endpoints and stays with you.
  judge-inputs  After extraction, attach each item's extracted answer to its judging batch.
  score         After judging, un-blind with key.json and print accuracy, AR@1, AR@5, latency, snippet tokens and
                $ per 1,000 correct answers per endpoint.

Usage:
  python grade.py pack --run results/search-A [--run edgefetch=results/search-B] --out grading/ [--batches 20]
  python grade.py judge-inputs --out grading/
  python grade.py score --out grading/ --run results/search-A [--run edgefetch=results/search-B]

`--run DIR` uses DIR for every endpoint it contains; `--run ENDPOINT=DIR` overrides one endpoint (for example a
rerun after a key fix). Later flags win. Snippets are split into short lines so agents can read batch files
with line-oriented tools, and each batch is shuffled across endpoints so a grader's leniency spreads evenly.
"""
from __future__ import annotations

import argparse
import glob
import json
import math
import os
import random
import secrets
import statistics
import textwrap

# List price per query in USD (the harness's tools/*.yaml). EdgeFetch has none: it costs what its upstreams cost.
PRICE = {"tavily_basic": 0.008, "tavily_advanced": 0.016, "firecrawl": 0.005, "tinyfish": 0.0}


def endpoint_dirs(runs: list[str]) -> dict[str, str]:
    out: dict[str, str] = {}
    for spec in runs:
        if "=" in spec:
            ep, d = spec.split("=", 1)
            out[ep] = d
            continue
        for f in glob.glob(os.path.join(spec, "cells", "*", "*.json")):
            out[os.path.splitext(os.path.basename(f))[0]] = spec
    return out


def load_cells(dirs: dict[str, str]):
    for ep, d in sorted(dirs.items()):
        for f in sorted(glob.glob(os.path.join(d, "cells", "*", f"{ep}.json"))):
            yield ep, json.load(open(f, encoding="utf-8"))


def wrap(text: str) -> list[str]:
    return textwrap.wrap(text, 400, break_long_words=True, break_on_hyphens=False) or [""]


def snippets(hits, top):
    return [
        {"rank": i + 1, "url": h["url"], "title": h.get("title", ""), "snippet_lines": wrap(h.get("snippet", ""))}
        for i, h in enumerate((hits or [])[:top])
    ]


def write(path, data):
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(data, fh, ensure_ascii=False, indent=1)


def pack(args):
    dirs = endpoint_dirs(args.run)
    items, key = [], {}
    for ep, cell in load_cells(dirs):
        iid = secrets.token_hex(4)
        while iid in key:
            iid = secrets.token_hex(4)
        key[iid] = {"endpoint": ep, "case_id": cell["case_id"]}
        items.append({
            "item_id": iid,
            "question": cell["question"],
            "gold_answer": cell.get("expected_answer", ""),
            "gold_cells": [c["value"] for c in cell.get("cells") or []],
            "hits": cell.get("hits") or [],
        })
    random.Random(args.seed).shuffle(items)
    os.makedirs(args.out, exist_ok=True)
    size = math.ceil(len(items) / args.batches)
    for b in range(args.batches):
        batch = items[b * size:(b + 1) * size]
        write(os.path.join(args.out, f"extract-{b:02d}.json"),
              [{"item_id": x["item_id"], "question": x["question"], "snippets": snippets(x["hits"], 10)} for x in batch])
        write(os.path.join(args.out, f"judge-{b:02d}.json"),
              [{"item_id": x["item_id"], "question": x["question"], "gold_answer": x["gold_answer"],
                "gold_cells": x["gold_cells"], "snippets_top5": snippets(x["hits"], 5)} for x in batch])
    write(os.path.join(args.out, "key.json"), key)
    print(f"{len(items)} items from {sorted(dirs)} in {args.batches} batches of <= {size} -> {args.out}")


def judge_inputs(args):
    n = len(glob.glob(os.path.join(args.out, "judge-*.json")))
    for b in range(n):
        answers = {x["item_id"]: x.get("answer", "")
                   for x in json.load(open(os.path.join(args.out, f"answers-{b:02d}.json"), encoding="utf-8"))}
        batch = json.load(open(os.path.join(args.out, f"judge-{b:02d}.json"), encoding="utf-8"))
        missing = [x["item_id"] for x in batch if x["item_id"] not in answers]
        if missing:
            raise SystemExit(f"answers-{b:02d}.json is missing {len(missing)} items, e.g. {missing[:3]}")
        for x in batch:
            x["extracted_answer"] = answers[x["item_id"]]
        write(os.path.join(args.out, f"judgein-{b:02d}.json"), batch)
    print(f"built {n} judging inputs")


def score(args):
    key = json.load(open(os.path.join(args.out, "key.json"), encoding="utf-8"))
    verdicts = {}
    for f in sorted(glob.glob(os.path.join(args.out, "verdicts-*.json"))):
        for x in json.load(open(f, encoding="utf-8")):
            verdicts[x["item_id"]] = x
    missing = set(key) - set(verdicts)
    if missing:
        raise SystemExit(f"{len(missing)} items have no verdict, e.g. {sorted(missing)[:3]}")
    dirs = endpoint_dirs(args.run)
    print("| Endpoint | Accuracy | AR@1 | AR@5 | p50 latency | Snippet tokens | $ / 1K correct |")
    print("|---|---:|---:|---:|---:|---:|---:|")
    for ep in sorted({k["endpoint"] for k in key.values()}):
        ids = [i for i, k in key.items() if k["endpoint"] == ep]
        n = len(ids)
        correct = sum(1 for i in ids if verdicts[i]["correct"])
        ar1 = sum(1 for i in ids if 1 in (verdicts[i].get("bearing_ranks") or []))
        ar5 = sum(1 for i in ids if any(r <= 5 for r in (verdicts[i].get("bearing_ranks") or [])))
        lat, tok = [], []
        for i in ids:
            cell = json.load(open(os.path.join(dirs[ep], "cells", key[i]["case_id"], f"{ep}.json"), encoding="utf-8"))
            lat.append(cell.get("latency_ms") or 0)
            hits = (cell.get("hits") or [])[:10]
            tok.append(math.ceil(sum(len(h.get("title", "")) + len(h.get("snippet", "")) for h in hits) / 4))
        acc = correct / n
        price = PRICE.get(ep)
        cost = "n/a" if price is None else "free" if price == 0 else f"${price * 1000 / acc:.2f}" if acc else "-"
        print(f"| {ep} | {acc:.1%} | {ar1 / n:.1%} | {ar5 / n:.1%} | {statistics.median(lat) / 1000:.2f} s | "
              f"{round(statistics.mean(tok)):,} | {cost} |")


def export(args):
    """Write the per-question verdicts of a graded run where anyone can check them.

    Rows are keyed by the dataset's question id (`public-001` ...), pinned to the dataset commit run-search.sh uses.
    The question text, gold answer and snippet text are not copied: the dataset declares no licence and snippets are
    third-party text. What is published is ours (the extracted answer, the verdict) plus result URLs and ranks.
    """
    key = json.load(open(os.path.join(args.out, "key.json"), encoding="utf-8"))
    verdicts, answers = {}, {}
    for f in sorted(glob.glob(os.path.join(args.out, "verdicts-*.json"))):
        for x in json.load(open(f, encoding="utf-8")):
            verdicts[x["item_id"]] = x
    for f in sorted(glob.glob(os.path.join(args.out, "answers-*.json"))):
        for x in json.load(open(f, encoding="utf-8")):
            answers[x["item_id"]] = x
    missing = set(key) - set(verdicts)
    if missing:
        raise SystemExit(f"{len(missing)} items have no verdict, e.g. {sorted(missing)[:3]}")
    dirs = endpoint_dirs(args.run)
    rows = []
    for iid, k in key.items():
        ep, case = k["endpoint"], k["case_id"]
        cell = json.load(open(os.path.join(dirs[ep], "cells", case, f"{ep}.json"), encoding="utf-8"))
        v, a = verdicts[iid], answers.get(iid, {})
        ranks = sorted(r for r in (v.get("bearing_ranks") or []) if 1 <= r <= 5)
        hits = cell.get("hits") or []
        rows.append({
            "question_id": case,
            "endpoint": ep,
            "correct": bool(v["correct"]),
            "answer_in_top1": 1 in ranks,
            "answer_in_top5": bool(ranks),
            "answer_bearing_ranks": " ".join(map(str, ranks)),
            "extracted_answer": a.get("answer", ""),
            "cited_rank": a.get("cited_rank") or "",
            "latency_ms": cell.get("latency_ms") or 0,
            "top5_urls": " ".join(h["url"] for h in hits[:5]),
        })
    rows.sort(key=lambda r: (r["question_id"], r["endpoint"]))
    os.makedirs(args.dest, exist_ok=True)
    import csv
    with open(os.path.join(args.dest, "verdicts.csv"), "w", encoding="utf-8", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=list(rows[0]))
        w.writeheader()
        w.writerows(rows)
    summary = {"label": args.label, "grader": args.grader, "dataset": "openbenchmarks/OB-Company-News public split",
               "endpoints": {}}
    for ep in sorted({r["endpoint"] for r in rows}):
        rs = [r for r in rows if r["endpoint"] == ep]
        summary["endpoints"][ep] = {
            "questions": len(rs),
            "accuracy": round(sum(r["correct"] for r in rs) / len(rs), 4),
            "ar_at_1": round(sum(r["answer_in_top1"] for r in rs) / len(rs), 4),
            "ar_at_5": round(sum(r["answer_in_top5"] for r in rs) / len(rs), 4),
            "p50_latency_ms": statistics.median(r["latency_ms"] for r in rs),
        }
    with open(os.path.join(args.dest, "summary.json"), "w", encoding="utf-8") as fh:
        json.dump(summary, fh, indent=2)
        fh.write("\n")
    print(f"{len(rows)} verdicts -> {args.dest}")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("pack")
    p.add_argument("--run", action="append", required=True)
    p.add_argument("--out", required=True)
    p.add_argument("--batches", type=int, default=20)
    p.add_argument("--seed", type=int, default=7)
    j = sub.add_parser("judge-inputs")
    j.add_argument("--out", required=True)
    s = sub.add_parser("score")
    s.add_argument("--out", required=True)
    s.add_argument("--run", action="append", required=True)
    e = sub.add_parser("export")
    e.add_argument("--out", required=True)
    e.add_argument("--run", action="append", required=True)
    e.add_argument("--dest", required=True)
    e.add_argument("--label", required=True)
    e.add_argument("--grader", default="Claude Sonnet, blind, PROMPTS.md")
    args = ap.parse_args()
    {"pack": pack, "judge-inputs": judge_inputs, "score": score, "export": export}[args.cmd](args)


if __name__ == "__main__":
    main()
