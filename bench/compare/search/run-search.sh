#!/usr/bin/env bash
# Search track: runs EdgeFetch, Tavily, Firecrawl and TinyFish through the OB-Company-News harness on its public
# 100-question split, so scores are comparable with https://openbenchmarks.com/company-news (methodology, extractor
# and judge unchanged). The published board uses a private 300-question set; public-split numbers are indicative.
#
# Usage: bench/compare/search/run-search.sh [--limit N] [--search-only] [--endpoints a,b,c]
# Keys come from bench/compare/.env (see bench/compare/.env.example). Nothing is printed or saved unredacted.
set -euo pipefail
# The harness writes snippets with open() defaults; on Windows that is cp1252, which cannot encode characters such
# as "→" in result text. UTF-8 mode makes every file read and write UTF-8 on every platform.
export PYTHONUTF8=1

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPARE="$(cd "$HERE/.." && pwd)"
CACHE="$COMPARE/.cache"
OB_REPO="https://github.com/openbenchmarks-labs/OB-Company-News.git"
OB_SHA="3795e8cc801e61b360e39e0721eaf51da8c98ed6"
DATASET_SHA="cc30689f26647d28a673bbaa7b2f18dd2630e70d"
DATASET_URL="https://huggingface.co/datasets/openbenchmarks/OB-Company-News/resolve/$DATASET_SHA/data/eval.jsonl"
ENDPOINTS="edgefetch,edgefetch_serper,tavily_basic,tavily_advanced,firecrawl,tinyfish"
LIMIT=0
SEARCH_ONLY=""

while [ $# -gt 0 ]; do
  case "$1" in
    --limit) LIMIT="$2"; shift 2 ;;
    --endpoints) ENDPOINTS="$2"; shift 2 ;;
    --search-only) SEARCH_ONLY="--search-only"; shift ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[ -f "$COMPARE/.env" ] || { echo "missing $COMPARE/.env (copy .env.example and fill in the keys you have)" >&2; exit 1; }

OB="$CACHE/ob-company-news"
if [ ! -d "$OB/.git" ]; then
  mkdir -p "$CACHE"
  git init -q "$OB"
  git -C "$OB" remote add origin "$OB_REPO"
fi
git -C "$OB" fetch -q --depth 1 origin "$OB_SHA"
git -C "$OB" checkout -q --force "$OB_SHA"
git -C "$OB" clean -qfd harness tools

# Install the EdgeFetch adapter and register it after TinyFish in the run order.
cp "$HERE/edgefetch.py" "$OB/harness/adapters/edgefetch.py"
cp "$HERE/edgefetch.yaml" "$OB/tools/edgefetch.yaml"
python3 - "$OB/harness/registry.py" <<'PY'
import sys
path = sys.argv[1]
src = open(path, encoding="utf-8").read()
if '"edgefetch",' not in src:
    anchor = '    "tinyfish",\n'
    assert src.count(anchor) == 1, "registry layout changed; update run-search.sh"
    src = src.replace(anchor, anchor + '    "edgefetch",\n')
    open(path, "w", encoding="utf-8", newline="").write(src)
PY

# Public split: {question, answer} rows -> the harness's case schema.
DATASET="$CACHE/ob-company-news-public.json"
if [ ! -f "$DATASET" ]; then
  curl -fsSL "$DATASET_URL" -o "$CACHE/eval.jsonl"
  python3 - "$CACHE/eval.jsonl" "$DATASET" <<'PY'
import json, sys
rows = [json.loads(line) for line in open(sys.argv[1], encoding="utf-8") if line.strip()]
cases = [
    {"id": f"public-{i:03d}", "question": r["question"], "expected_answer": r["answer"],
     "cells": [{"label": "answer", "value": r["answer"]}]}
    for i, r in enumerate(rows, 1)
]
json.dump(cases, open(sys.argv[2], "w", encoding="utf-8"), indent=2, ensure_ascii=False)
print(f"dataset: {len(cases)} cases")
PY
fi

if [ ! -x "$OB/.venv/bin/python" ] && [ ! -x "$OB/.venv/Scripts/python.exe" ]; then
  python3 -m venv "$OB/.venv"
fi
PY_BIN="$OB/.venv/bin/python"; [ -x "$PY_BIN" ] || PY_BIN="$OB/.venv/Scripts/python.exe"
"$PY_BIN" -m pip install -q -e "$OB"

cp "$COMPARE/.env" "$OB/.env"
RUN_DIR="$COMPARE/results/search-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$RUN_DIR"
cd "$OB"
"$PY_BIN" -m harness run --dataset "$DATASET" --output "$RUN_DIR" --endpoints "$ENDPOINTS" --limit "$LIMIT" $SEARCH_ONLY
if [ -z "$SEARCH_ONLY" ]; then
  "$PY_BIN" -m harness evaluate --run-dir "$RUN_DIR"
  "$PY_BIN" -m harness build-snapshot --run-dir "$RUN_DIR"
  "$PY_BIN" -m harness verify --run-dir "$RUN_DIR"
fi
echo "results: $RUN_DIR"
