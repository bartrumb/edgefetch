# Published search bench verdicts

Every number EdgeFetch quotes for search accuracy comes from one of these folders, one row per question and arm, so
each figure can be checked question by question.

| Folder | What ran | Arms |
|---|---|---|
| [`2026-12-01-v2.8.40`](2026-12-01-v2.8.40/) | Production hub on v2.8.40 | no rerank, Cohere `rerank-5-fast`, Voyage `rerank-2.5` |
| [`2026-12-01-v2.8.41`](2026-12-01-v2.8.41/) | Production hub on v2.8.41 (search planning, fusion and diversity in Go) | the same three |
| [`2026-12-07-v2.8.49`](2026-12-07-v2.8.49/) | Production hub on v2.8.49 (50% of adapter routes on pure-data DSL v2) | the same three |

## How a run is made

- **Questions:** the 100-question public split of
  [OB-Company-News](https://huggingface.co/datasets/openbenchmarks/OB-Company-News), dataset commit
  `cc30689f26647d28a673bbaa7b2f18dd2630e70d`, run through the
  [OB-Company-News harness](https://github.com/openbenchmarks-labs/OB-Company-News) at commit
  `3795e8cc801e61b360e39e0721eaf51da8c98ed6` by [`../run-search.sh`](../run-search.sh) `--search-only`.
- **Grading:** blind and in two phases, with the harness's own rules ([`../claude-grade/PROMPTS.md`](../claude-grade/PROMPTS.md)).
  - Extraction agents see only the question and the snippets: no gold answer and no arm name.
  - Fresh judging agents see the gold answer but not the arm.
  - Items are shuffled across arms so one grader's leniency spreads evenly.
- **Export:** `python bench/compare/search/claude-grade/grade.py export --out <grading dir> --run <run dir> --dest <folder> --label "<label>"`.

These are one run per arm on the live web, graded by Claude rather than the harness's extractor and judge. Compare
arms within one folder. Numbers are indicative for the public split, not the openbenchmarks.com board, which uses a
private 300-question set.

## Run-to-run churn

Between the two runs, the no-rerank arm's top result changed whether it held the answer on 16 questions: 9 lost it and
7 gained it. The Cohere arm changed on 4: 2 lost and 2 gained. Reranking also makes the top result steadier on the
live web.

## Files

`summary.json` holds the per-arm totals. `verdicts.csv` has one row per question and arm:

| Column | Meaning |
|---|---|
| `question_id` | The dataset row (`public-001` ... `public-100`) |
| `endpoint` | The arm: `edgefetch` (no rerank), `edgefetch_rerank_cohere`, `edgefetch_rerank_voyage` |
| `correct` | The answer extracted from the snippets matches every gold cell |
| `answer_in_top1`, `answer_in_top5` | A snippet at rank 1, or in the top 5, holds the whole answer on its own (AR@1, AR@5) |
| `answer_bearing_ranks` | Which of ranks 1-5 hold the whole answer |
| `extracted_answer`, `cited_rank` | What the blind extraction agent answered, and from which rank |
| `latency_ms` | Time for the search call |
| `top5_urls` | The first five result URLs, in order |

The question text, gold answers and snippet text are not copied here. The dataset declares no licence, and snippets
are other sites' text. Join `question_id` against the dataset commit above to see them.
