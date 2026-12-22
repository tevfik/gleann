# Recommended Models & Index Migration Guide

Gleann is built for high-precision code intelligence and agentic memory retrieval. This guide outlines recommended embedding and reranking models, compatibility rules, and index migration steps.

---

## 1. Recommended Embedding Models

Embedding models map code passages and documentation into vector representations. For code intelligence, models with strong multilingual and identifier tokenization are essential.

| Model | Dimensions | Provider | Strengths | Recommended For |
|---|---|---|---|---|
| **`bge-m3`** *(Default)* | 1024 | Ollama / LlamaCPP | Multi-lingual, dense + sparse synergy, 8192 context window | Production codebases, mixed Go/Rust/Python/TS |
| **`granite-embedding-30m-english`** | 384 | Built-in `bitllm` (`eif`) / LlamaCPP | Tiny (34 MB), fast on a CPU, strong code recall | Zero-daemon code search, dual-model code lane |
| **`multilingual-e5-small`** | 384 | Built-in `bitllm` (`eif`) / LlamaCPP | Fast multilingual + Turkish (126 MB), auto `passage:`/`query:` prefixes | CPU / ARM64 edge devices, fast multilingual search |
| **`bilge-embedding-1b-nanoquant`** | 2048 | Built-in `bitllm` (`eif`) | 1-bit NanoQuant (279 MB, 17.4× smaller than FP32), strong Turkish recall (`TurHistQuad R@100 0.823`), auto Turkish `Yönerge:` prefix | Turkish & bilingual document corpora, dual-model docs lane |
| **`embeddinggemma-2`** | 768 | Built-in `bitllm` (`eif`) | Multilingual and code, 8K context, slow on a CPU; automatic prompts (see [configuration](configuration.md#embeddinggemma-2-opt-in-eif-provider-only)) | Long or code-heavy text when quality matters more than speed |
| **`nomic-embed-text`** | 768 | Ollama | Fast inference, low RAM consumption, 8192 context | Local laptops, fast iteration |
| **`text-embedding-3-small`** | 1536 | OpenAI | High precision, cloud-managed, zero local GPU/RAM requirement | Cloud environments, CI/CD |
| **`all-minilm-l6-v2`** | 384 | Built-in `bitllm` (`eif`) / LlamaCPP; `all-minilm` in Ollama | Minimal RAM (<500MB), ultra-fast CPU inference | Resource-constrained devices |

The models for the built-in and LlamaCPP engines come from gleann's catalogue: `gleann models list` shows them, `gleann models download <id>` installs one. The Vulkan GPU encoder of the built-in engine is [experimental](env-vars.md#vulkan-encoder-bitllm_bert_gpu---experimental-unsupported) and not in the release builds.

---

## 2. Recommended Reranker Models (Cross-Encoders)

Cross-encoders evaluate the query and candidate passage simultaneously, computing deep semantic attention rather than separate cosine distances.

| Model | Provider | Strengths | MCP / CLI Flag |
|---|---|---|---|
| **`mmarco-mMiniLMv2-L12-H384-v1`** *(Default, built-in)* | Built-in bitllm.c (eif builds) | Multilingual (Turkish included), 118M, ~0.4 s per query for 20 candidates on CPU | `gleann models download mmarco-mminilmv2-l12` |
| **`ms-marco-minilm-l6`** *(default for mostly-code results when downloaded)* | Built-in bitllm.c | English code and docs, fastest | `gleann models download ms-marco-minilm-l6` |
| **`bge-reranker-v2-m3`** | Built-in bitllm.c / llama.cpp server | Multilingual, most accurate; ~3 s per query on CPU, use a GPU server for interactive use | `gleann models download bge-reranker-v2-m3` |
| **`jina-reranker-v2-base-multilingual`** | Jina AI / HTTP | 8K context, high code rank accuracy | `--rerank-provider jina --rerank-model jina-reranker-v2-base-multilingual` (key: `JINA_API_KEY`) |
| **`rerank-v3.5`** | Cohere API | Industry standard accuracy for complex reasoning | `--rerank-provider cohere --rerank-model rerank-v3.5` (key: `COHERE_API_KEY`) |

---

## 3. Embedding Model Consistency & Migration

Gleann enforces strict embedding consistency:
1. **Dimension Protection:** If an index was created with 1024 dimensions (`bge-m3`) and the server attempts to query it with a 768-dimension model (`nomic-embed-text`), Gleann refuses to load the index and names the rebuild command, instead of crashing or returning wrong results.
2. **MCP Auto-Adaptation:** The Gleann MCP server inspects the index's `meta.json`. If the index was built with a specific embedding model (e.g. `nomic-embed-text`), MCP automatically initializes an embedder matching that model for that index.

### Migrating an Index to a New Model

If you switch your default embedding model, rebuild the index:

```bash
# Rebuild existing index with new model
gleann index rebuild <index-name> --model <new-model> --docs <code-dir>

# Example: rebuild myrepo with bge-m3
gleann index rebuild myrepo --model bge-m3 --docs /path/to/myrepo
```

To incrementally refresh without changing models:
```bash
gleann index sync <index-name> --docs <code-dir>
```

---

## 4. Enabling Reranker in MCP & CLI

### CLI
```bash
# Search with default reranker
gleann search myrepo "authentication handler" --rerank

# Search with custom reranker model
gleann search myrepo "store initialization" --rerank --rerank-model bge-reranker-v2-m3
```

### MCP Tool Usage
Set `"rerank": true` in `gleann_search` or `gleann_search_ids`:
```json
{
  "index": "myrepo",
  "query": "OpenStore configuration",
  "top_k": 5,
  "rerank": true
}
```
Or start the MCP server with environment variables:
```bash
GLEANN_RERANK=1 GLEANN_RERANK_MODEL=bge-reranker-v2-m3 gleann mcp
```
