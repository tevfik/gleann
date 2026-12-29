# RFC 020: `flat` and `auto` vector backends

Status: released in v1.30.0.
`auto` is the default for new indexes since the maintainer decided so (2026-12-29).

## 1. Problem & Motivation

- A graph index has to be built. For 180,000 vectors of 384 dimensions that is 28 s on 20
  threads with HNSW, and a merge after file changes builds it again.
- In `recompute` storage a graph search computes the embedding of every node it visits:
  4,305 passages per query on that index. That is why the mode takes seconds.
- A graph search with a metadata filter needs a second path (RFC 010), because the walk
  finds the nearest vectors and not the nearest matching ones.

With the SIMD kernels of `modules/vecmath`, measuring *every* vector on short codes costs a
few nanoseconds each. Up to a few hundred thousand vectors the graph is not needed.

## 2. Design

`modules/flat` stores 4 bits per dimension. Each dimension has its own range, 2.5 standard
deviations to both sides of its mean, cut into 16 steps. A search

1. turns the query into 8-bit weights and measures all codes (`vecmath.Dot4`), in up to
   eight goroutines of at least 16,384 vectors,
2. keeps the best `2k+30`,
3. measures those with the stored vectors, or in `recompute` storage with vectors computed
   for them, and returns the best `k`.

There is nothing to tune, no random number and no order of insertion; the same vectors give
the same file on any number of processors.

`auto` is `flat` up to 200,000 vectors (20,000 on a processor without the kernels) and
`hnsw` beyond. It decides whenever the vector file is written, so an index changes over as it
grows, and it opens a file by its first bytes. In `recompute` storage it always takes `flat`.

Both take the metric, `vector_dtype` and the storage mode from the HNSW settings.

## 3. Measurements

i9-13900H, multilingual-e5-small, 384 dimensions, 1,000 queries, default settings, search on
one core:

| | 20,000 vectors | 180,358 vectors |
|---|---|---|
| Build, `hnsw` | 2.3 s | 28 s |
| Build, `flat` | 0.02 s | 0.07 s |
| Search, `hnsw` | 0.31 ms, recall@10 0.995 | 0.61 ms, recall@10 0.989 |
| Search, `flat` | 0.18 ms, recall@10 1.000 | 2.1 ms (0.8 ms on all cores), recall@10 1.000 |
| File, `hnsw` / `flat` | 40 / 35 MB | 359 / 312 MB |

`recompute` storage, 300 queries:

| | 20,000 vectors | 180,358 vectors |
|---|---|---|
| Passages embedded per query, `hnsw` / `flat` | 3,178 / 50 | 4,305 / 50 |
| recall@10, `hnsw` / `flat` | 0.994 / 1.000 | 0.989 / 1.000 |
| File, `hnsw` / `flat` | 9.2 / 3.9 MB | 80.9 / 35.4 MB |

The recall gate (`bench/vectordb/gate`, 10,000 x 384) gives 1.0000 without a filter and with
filters of 1 %, 10 % and 50 %.

DiskANN was slow to build for another reason than pruning, which took 9 % of the time: 64 %
went to the training of its product quantizer. With a sample for the training, all processors
for the encoding and the kernels, 180,358 vectors take 38 s instead of 385 s, with the same
recall.

With `granite-embedding-30m-english` (6,080 vectors of this repository, 500 queries) recall@10
and recall@50 are 1.0000. More than 180,000 vectors are open.

## 4. Build Tag & Platform Impact

None: pure Go and Go assembly (amd64, arm64). Other processors, and amd64 without AVX2, run
Go loops.

## 5. Compatibility

- Existing indexes keep their backend.
- An older gleann cannot open an index with `"backend": "flat"` or `"auto"`: it reports an
  unknown backend.
- Changing the backend of an existing index is a rebuild, as before.

## 6. Alternatives

- **1-bit codes (RaBitQ, Elastic's BBQ):** smaller, but need more vectors for the second step;
  with stored vectors the file hardly shrinks.
- **Clusters (IVF):** faster beyond the sizes `flat` is for, at the price of recall and of
  training. The natural next step if indexes of a million vectors become common.
- **PiPNN and other fast graph builds:** build the graph up to ten times faster by their
  authors' figures; `flat` does without it.
