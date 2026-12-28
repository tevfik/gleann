# Retrieval experiments (code search)

What was tried to improve gleann's code retrieval, what helped, and what was
left out. Use it before re-running an idea that was already measured.

## Setup

- **Corpus:** `git archive HEAD` of gleann without `bench/` (1040 files,
  22 891 passages, including vendored C headers). Indexed as `bench-nomic`
  with nomic-embed-text (768-d), HNSW, hybrid BM25 + RRF.
- **Task sets:**

  | Set | Tasks | Kind |
  |---|---|---|
  | `bench/tasks/gleann_nl.json` | 121 | natural-language questions |
  | `bench/tasks/gleann.json` | 19 | symbol lookups |
  | `gen_doc` | 150 | queries paraphrased from Go doc comments |
  | `gen_sym` | 100 | symbol-name queries |

  `gen_doc` and `gen_sym` were generated after the decisions on the first two
  sets were taken, so they are held out.
- **Metrics:** file-level R@1, R@10 and MRR. Results are compared task by task
  with a 95% bootstrap CI and a sign test.
- **Noise:** the default hybrid search varies by MRR 0.48–0.50 from run to run.
- **Harness:** `gleann bench` with `GLEANN_BENCH_PERTASK=<file>` writes
  per-task rows. `GLEANN_BENCH_RERANK=1` (with `_MODEL`, `_PROVIDER`, `_URL`,
  `_POOL`, `_CHARS`) adds reranker strategies, and
  `GLEANN_BENCH_EXPAND_MODEL=<ollama model>` adds HyDE strategies. The
  offline studies (Python baselines, candidate dumps) are not part of the
  repository.

## Shipped

| Feature | Result | Cost |
|---|---|---|
| Less vector weight for identifiers (0.45) and rare words (0.4), a place for the best lexical hit | a word that one passage holds: R@10 0.13 → **0.99**; with other words around it 0.31–0.46 → 1.00, MRR 0.25–0.39 → 0.75–0.85; symbols MRR 0.93 → 0.97; NL questions R@10 0.65 → 0.69, MRR 0.434 → 0.438 | none |
| More vector weight and score fusion when the index does not know the language of the query | Turkish → English documents MRR 0.479 → **0.624**, English → Turkish 0.558 → **0.766**; same language unchanged | none |
| `--expand` (HyDE, qwen3.5:9b) | NL questions MRR 0.485 → **0.629** (+0.144, p<0.001), R@1 0.34 → 0.49, R@10 0.71 → 0.81; symbol lookups +0.10 (n.s.); doc-comment paraphrases −0.05 (p=0.02) | one LLM call (~1.5–3 s on GPU) |
| `--expand` + `--rerank` | NL +0.123 (p<0.001); no set loses; overall MRR +0.048 | LLM call + ~0.4 s |
| Reranker pool 20, 500 chars, identifier gate (MiniLM-L6, in-process) | MRR +0.03–0.04, R@1 +0.06–0.07 over 391 tasks; NL questions +0.07–0.08; no significant loss on any set | ~0.4 s on CPU |
| `--explain` (occlusion, 8 segments) | sufficiency 1.10 vs 0.89 for "first lines"; preferred 73/37 over term overlap | ~70 ms per result |
| MCP `focus` | uses the explain segments, ~4× fewer tokens per result | ~70 ms per result |
| `ask --cite` (post-hoc attribution, τ=0.6) | coverage 0.73, gold-file precision 0.28 (all retrieved: 0.21), judged support 0.72; better than inline `[n]` citations | ~100 ms |

### Rare words

By rank fusion at the default weight (0.7) a passage that only the lexical search
finds could not reach the results: its first place counts 0.3/61, the fiftieth
place of the vector search 0.7/110. So a word that occurs once in the index was
not found, and the reranker never saw the passage. Measured on 17,952 passages of
this repository without its tests (multilingual-e5-small, DiskANN) with 100 words
that occur in one passage, alone, with one other word of the passage, and in a
question. The vector weight now depends on the query, and the best lexical hit
always gets one of the places that are returned or reranked. With the reranker
the two-word queries went from MRR 0.30 to 0.85 (35 tasks). Lowering the weight
for all queries to 0.5 does the same for rare words, but gave less than 0.7 on
questions with nomic-embed-text (docs/benchmarks.md).

### Questions in another language

A Turkish question has few words in common with English text, and those are names
("Panthers") or got there by chance. By rank fusion the passages of the latter
pushed down what the vector search had found, and as rare words they even got
more weight. When fewer than two thirds of the words of a query (three or more,
stop words not counted) occur in the index, the vector weight is now at least
0.85 and the fusion is by score (`convex`), so that names still help. An expanded
query (`--expand`) and identifiers are left alone.

Setup: multilingual-e5-small, no reranker, MRR by file. XQuAD has the same 1,190
questions in both languages; the English index holds the 2,067 paragraphs of the
SQuAD development set, the Turkish one the 240 of XQuAD and 278 articles of the
Turkish Wikipedia. The rule was chosen on a quarter of the questions, the table
shows the others. The code questions are 116 about this repository, translated
into Turkish by hand; all of them are shown, and they were seen while choosing.

| question → text | before | now | same question in the language of the text |
|---|---|---|---|
| Turkish → English documents | 0.479 | **0.624** [+0.123, +0.167] | 0.887 |
| English → Turkish documents | 0.558 | **0.766** [+0.181, +0.232] | 0.939 |
| Turkish → source code | 0.080 | **0.119** | 0.544 |

- **Same language:** no change on the held-out questions (XQuAD and 580 on the
  Wikipedia articles), and none on six small indexes of ten paragraphs, where the
  vocabulary is small.
- **With the mMARCO reranker:** Turkish → English 0.727 → 0.762 (298 questions),
  Turkish → code 0.123 → 0.158.
- **Notice:** the rule also makes the CLI, REST and MCP search say that the text
  is probably in another language. It appeared for 97% of the Turkish questions on
  English text and code, for 75% of the English ones on Turkish text, and wrongly
  for 8 of 3,269 questions in the language of the text.
- **Limits:** an index that holds both languages knows the words of both, so the
  rule does not apply there (see "Both languages in one index" below). On code the
  way to good results is an English query; an agent can translate it, and the
  description of `gleann_search` asks for that.

**Translation.** With `--expand`, and always in `ask`, the chats and the OpenAI
proxy, such a query is translated by the language model
(bonsai-2-9b here, about 0.5 s) and the translation is searched. Compared on the
116 code questions without a reranker:

| searched text | MRR |
|---|---|
| Turkish question | 0.119 |
| + code sketch from the Turkish question (`--expand` before) | 0.308 |
| question and translation (other prompt) | 0.365 |
| **translation** | **0.436** |
| translation + code sketch from the translation (other prompt) | 0.421 |
| English original | 0.544 |

End to end, MRR without and with the mMARCO reranker (a quarter of the XQuAD
questions, those the rule above was chosen on):

| question → text | not translated | translated |
|---|---|---|
| Turkish → source code | 0.119 / 0.158 | **0.433** [+0.232, +0.395] / **0.458** [+0.218, +0.381] |
| Turkish → English documents | 0.630 / 0.762 | **0.741** [+0.064, +0.157] / **0.833** [+0.041, +0.104] |
| English → Turkish documents | 0.751 / 0.849 | 0.779 [−0.005, +0.063] / 0.835 [−0.038, +0.012] |

**Both languages in one index.** Turkish documents next to source code are the
usual case, and there a question found only the text in its own language. Such an
index is now searched for the question and for its translation. The two lists are
merged like those of two indexes, by the raw vector distances and BM25 scores, and
one pool of the usual size is reranked, every passage with the query that found it.
Indexes: `documents` holds one half of the XQuAD paragraphs in Turkish and the
other half in English, among 2,900 passages of other articles; `code` holds the
code of this repository (92% of 18,341 passages) and the Turkish documents above.
End to end with translations by bonsai-2-9b, MRR without / with the mMARCO reranker:

| index | question → text | question only | question and translation |
|---|---|---|---|
| documents | Turkish → English (140) | 0.180 / 0.314 | **0.701** / **0.767** |
| documents | English → Turkish (158) | 0.141 / 0.439 | **0.708** / **0.787** |
| documents | Turkish → Turkish (158) | 0.936 / 0.919 | 0.899 / 0.937 |
| documents | English → English (140) | 0.895 / 0.920 | 0.871 / 0.912 |
| code | Turkish → code (116) | 0.062 / 0.092 | **0.437** / **0.454** |
| code | English → code (116) | 0.561 / 0.576 | 0.553 / 0.568 |
| code | Turkish → Turkish (298) | 0.936 / 0.937 | 0.931 / 0.952 |

- **Same language:** without a reranker some places at the top are lost (−0.005 to
  −0.037), the share of answers among the first five files stays within 0.025. With
  the reranker there is no loss to be seen.
- **Tried and dropped:** ranks instead of raw values, taking turns, choosing one of
  the two lists (all worse for one of the two directions), a lower weight for the
  translation (what same-language questions win, the others lose several times over),
  and reranking 20 passages of each list (twice the time, no better).
- **Which index:** nine common Turkish and eleven common English words tell. A Turkish
  index held the English ones in 0.2% of its passages, an English one the Turkish
  ones in 0.1%; with text in the language it is 77% to 99%, and 19% for source code.
  3% is the limit.
- **Turkish word rules** on such an index cost English questions nothing and help
  Turkish ones (word search alone, `code` index: 0.857 → 0.918).

### Turkish word forms

Turkish puts its grammar into endings ("okul", "okulda", "okullarımızdan"),
and scans or hurried typing lose its letters ("tarafindan"). For a Turkish
query, keyword search therefore also asks for each word without its Turkish
letters and for the words that share its first five letters. Words that are
identifiers are not widened. Only the query changes; indexes need no rebuild.

Measured with multilingual-e5-small, one passage per file, top 10
(**before** → **after**):

| Set | Keyword MRR | Hybrid MRR | Hybrid R@10 |
|---|---|---|---|
| XQuAD-tr, 1190 questions, 240 passages | 0.877 → 0.937 | 0.930 → 0.954 | 0.982 → 0.995 |
| the same, text with scan errors | 0.858 → 0.937 | 0.918 → 0.951 | 0.974 → 0.994 |
| TurHistQuad, 1024 questions, 1213 passages | 0.647 → 0.701 | 0.733 → 0.756 | 0.960 → 0.970 |

- **Letters to keep:** 4 and 5 are equal within noise, 6 and 7 are worse
  (XQuAD-tr keyword MRR 0.929 and 0.924).
- **One query with all forms** ranks worse than before (0.836 on clean text),
  because prose holds a word with and without its Turkish letters and counts
  twice. Code and prose forms are separate queries, and a passage keeps the
  better score.
- **The same for English and code** was measured and left out: on SciFact the
  hybrid MRR stays at 0.689, and on code two rare words fall from 0.747 to
  0.696.

### HyDE details

- **Prompt:** the prompt asks for a short code snippet (signatures,
  identifiers, comments, at most 15 lines) in the index's dominant language.
  The query and the snippet are concatenated for both embedding and BM25.
- **Variants measured offline** (141 tasks, MRR; base 0.486):

  | Variant | MRR |
  |---|---|
  | Snippet, Go hint, qwen3.5:9b, 200 tokens | **0.671** |
  | Snippet, 100 tokens | 0.661 |
  | Snippet, llama3.2:3b | 0.608 |
  | Snippet, no language hint | 0.577 |
  | Identifier list instead of a snippet | 0.532 |
  | RRF of query and expanded rankings instead of concatenation | 0.621 |
  | doc→code bridging (identifiers from the top doc chunks) | 0.339 (rejected) |

- **Two details carry most of the gain end to end:**
  - **Symbol-name boost.** The "query contains symbol name" boost must also
    see the snippet. Without it the gain disappeared (NL −0.01).
  - **Language detection.** The dominant language must ignore vendored paths.
    A prefix sample of this index returned "C" (vendored headers) instead of
    "Go".
- **Identifier queries** are never expanded.
- **The model matters.** End to end, llama3.2:3b gained only MRR +0.03 on
  questions and lost 0.06 on doc-comment paraphrases; with the reranker it
  was no better than the reranker alone. qwen3.5:9b gives the gain above.
  The offline file-level numbers (top-10 distinct files) overstate the
  end-to-end gain (top-10 chunks): +0.185 vs +0.144.

### Reranker strategy grid

Results are MiniLM-L6 in-process (bitllm.c), pool 20, 500 chars, over the
four sets.

| Strategy | ΔMRR | ΔR@1 |
|---|---|---|
| **replace + identifier gate** | **+0.039** | **+0.074** |
| replace, no gate | +0.033 (gen_sym −0.030) | |
| blend 0.7 · reranker + 0.3 · first stage | +0.029 | |
| blend 0.5 | +0.024 | |
| RRF of reranker and first-stage order | +0.009 | |

The identifier gate is now on by default (`SearchConfig.RerankSkipIdentifiers`). The
blend and RRF modes were not kept at the time, because neither beat plain
replacement with this model; see the next section for source code.

Model comparison (replace + gate, same settings):

| Model | NL ΔMRR | Overall ΔMRR | Latency p50 (CPU, incl. search) |
|---|---|---|---|
| ms-marco MiniLM-L6, pooler patched, catalog `ms-marco-minilm-l6` | +0.069 | +0.029 | ~0.41 s |
| ms-marco MiniLM-L6, pooler patched, another Q8_0 base | +0.082 | +0.039 | ~0.41–0.65 s |
| mMiniLMv2-L12 mMARCO (current default, multilingual) | +0.011 | +0.015 | ~0.77 s |

Without the gate, the catalog MiniLM-L6 loses on gen_sym (MRR −0.051,
p=0.02).

`gleann models download ms-marco-minilm-l6` adds the pooler at download.
gleann range-requests the two tensors from the original safetensors and
appends them (`internal/modelcatalog/pooler.go`). The result is byte-identical
to the offline Python patch that was checked for score parity with
PyTorch.

**Community GGUF caveat.** Community ms-marco MiniLM GGUFs lack the BERT
pooler (`cls.weight`/`cls.bias`), and their scores are nearly constant. The
default mmarco-mMiniLMv2 GGUF has the pooler.

**Ollama has no rerank API.** The former Ollama "reranker" compared
embeddings: MRR −0.017, and it crashed for bge-reranker-v2-m3. It now returns
an error that points to `eif` or llama-server `--reranking`.

### Reranker on source code without comments

The sets above ask about gleann's own code, which is full of comments. Here the
questions are first sentences of doc comments, and the comments were removed
from the code before indexing: 1,500 questions, 500 each on gleann, the Go
standard library and the Python standard library (2.6 MB of source each). A hit
is a passage of the right function. Hybrid search with multilingual-e5-small,
pool 20, 500 characters. The settings were chosen on the first 750 questions;
the other 750 confirm them.

| Order of the 20 candidates | ΔMRR, first 750 | ΔMRR, other 750 |
|---|---|---|
| MiniLM-L6 replaces the first stage (default for code up to v1.29.6) | −0.062 | −0.051 |
| MiniLM-L6 and first stage, equal weights | −0.005 | −0.006 |
| mMiniLMv2 mMARCO replaces the first stage | +0.020 | +0.030 |
| **mMiniLMv2 mMARCO and first stage, equal weights (shipped)** | **+0.037** | **+0.038** |

Equal weights means reciprocal rank fusion with k = 10. The 95% interval of the
last row is [+0.024, +0.052] on the other 750 questions. Measured through
`gleann serve`, MRR rises from 0.356 to 0.396 and R@1 from 0.23 to 0.28. On the
116 questions of `gleann_nl.json` whose files are still there, MRR is 0.530
without a reranker, 0.566 with the old default and 0.574 with the new one.

Three other things did not help: 2000 characters instead of 500, passages
without line numbers and path, and one result per function (+0.006).

### Reranker character cut (documents)

The 500-character cut above was chosen on source code with MiniLM-L6. On
natural-language passages it is too short. Setup:
- **Sets:** XQuAD-tr, XQuAD-en, TurHistQuad (MTEB retrieval), first 300
  questions of each; **first stage:** multilingual-e5-small, hybrid;
  **reranker:** mMiniLMv2 mMARCO Q8_0 in process, pool 20; `gleann serve`
  with the cut set per request (`reranker_config.max_doc_chars`).
- **Machine:** shared, load average 6 to 36 while timing, `OMP_NUM_THREADS=6`.
  Treat the latencies as relative (2000 characters took about 1.9 times as long
  as 500 on TurHistQuad); quality is exact.

| characters | XQuAD-tr nDCG@10 | XQuAD-en | TurHistQuad | p50, TurHistQuad |
|---|---|---|---|---|
| no reranker | 0.957 | 0.980 | 0.523 | 39 ms |
| 500 | 0.935 | 0.952 | 0.483 | 698 ms |
| 1000 | 0.973 | 0.979 | 0.550 | 967 ms |
| 1500 | 0.976 | 0.982 | 0.565 | 1198 ms |
| 2000 | 0.975 | 0.982 | 0.572 | 1322 ms |
| no cut | 0.975 | 0.982 | 0.571 | 1349 ms |

With 500 characters the reranker was worse than no reranker on all three
sets. 2000 characters is within 0.001 of no cut on every set (1500 loses 0.006
on TurHistQuad), and about the 512 tokens the model reads, so it is the
default; `rerank_max_chars: 500` keeps the old speed. Source code keeps 500,
the value measured above.

### CPU cost of reranking

Setup:
- **Tasks:** 121 natural-language questions.
- **Reranker settings:** pool 20, 500 characters.
- **Hardware:** i9-13900H, with the process pinned to the given number of
  physical cores (`taskset` + `OMP_NUM_THREADS`).
- **Latency:** end-to-end search per query, measured by `gleann bench`.

| Configuration | MRR | R@1 | p50 | p95 | Peak RSS |
|---|---|---|---|---|---|
| Hybrid, no reranker | 0.49 | 0.35 | 62 ms | 89 ms | 0.44–0.46 GB |
| MiniLM-L6, 1 core (1 thread) | 0.57 | 0.46 | 2.23 s | 2.59 s | 0.50 GB |
| MiniLM-L6, 1 core (2 hyperthreads) | 0.57 | 0.46 | 2.07 s | 2.39 s | 0.51 GB |
| MiniLM-L6, 2 cores (4 threads) | 0.57 | 0.46 | 1.10 s | 1.26 s | 0.58 GB |
| MiniLM-L6, all cores (20 threads) | 0.57 | 0.46 | ~0.4 s | | |
| mMiniLMv2 mMARCO, 1 core (2 hyperthreads) | 0.50 | 0.34 | 4.38 s | 5.07 s | 0.71 GB |
| mMiniLMv2 mMARCO, 2 cores (4 threads) | 0.50 | 0.34 | 2.28 s | 2.60 s | 0.98 GB |

How cost behaves:
- **Cores:** cost falls roughly linearly with physical cores and is about
  linear in the pool size.
- **Memory:** each worker thread loads its own copy of the model, so RSS
  grows with the thread count (MiniLM-L6: 25 MB per copy; mMARCO: 130 MB).

Reranking stays off by default, and is worth it for agents and `ask`. On
a 2-core machine it raises search time from ~60 ms to ~1.1 s per query.

## Measured and not shipped

| Idea | Result | Why not |
|---|---|---|
| Convex / BB25 score fusion | within noise of RRF at every pool size and α | no gain |
| Semantic-graph neighbour expansion | R@10 −5..−8 points | hurts |
| Topic clusters (kNN graph + multi-level Louvain) | NMI 0.68 vs 0.64 for k-means with the same k; 2–6× faster | useful for browsing, not for retrieval; deferred |
| os-v3 inference-free sparse (instead of BM25) | lexical leg MRR +0.116 vs BM25; hybrid only +0.013 | 65 min CPU indexing for a small hybrid gain |
| ColBERT MaxSim rerank (GTE-ModernColBERT) | MRR +0.06 | 49 min CPU indexing, 857 MB store; the cross-encoder gives the same gain without an index |
| MUVERA FDE | recall of exact top-10 ≤ 0.26 | approximation too weak at feasible sizes |
| LLM listwise rerank (qwen3.5:9b, 20 files) | MRR +0.10 | 2.6 s per query, no better than HyDE + cross-encoder |
| gte-modernbert cross-encoder ⊕ RRF | MRR +0.095 | 11.8 s per query on CPU |
| LLM entity/relation KG for retrieval | MRR +0.017 (n.s.) | 16–38 h to extract a full index |
