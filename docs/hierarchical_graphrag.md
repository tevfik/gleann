# Hierarchical GraphRAG in Gleann

This document outlines Gleann's **Hierarchical GraphRAG** architecture. It explains how Gleann leverages its embedded graph (the SQLite tables of the index database) not just for analyzing code ASTs, but for perfectly understanding the physical and logical structure of your documents (Folders, Files, and Markdown Headings).

---

## The Problem: The "Lost Context" in RAG

In traditional Vector RAG systems, documents are split into chunks (e.g., 512 tokens). Splitting is necessary because embedding models lose precision on massive texts, and Rerankers strictly truncate anything beyond 512 tokens.

However, stripping a chunk out of a 50-page document removes its spatial context. 
If a chunk says:
> *"Run the manual override script to clear the cache."*

The LLM reading this chunk doesn't know:
1. Is this script for the **Database**, the **Frontend**, or the **CI/CD pipeline**?
2. Is this for **Production** or **Local Development**?

The traditional, flawed solution is to "make chunks bigger" (e.g., 8000 tokens), which destroys vector search accuracy and crashes local GPU memory.

---

## The Solution: The Hierarchical Spatial Graph

Gleann solves this by mapping the entire structural hierarchy of your workspace into graph nodes and edges during `gleann index build`.

### 1. The Graph Schema Structure

Instead of just storing chunks in a flat vector database, Gleann creates the following graph tree:

**Nodes** (rows of the `doc_nodes` table, told apart by `type`):
- `folder`
    - *Metadata:* `name` (e.g., "production"), `id` (its virtual path)
- `document`
    - *Metadata:* `name` (e.g., "maintenance.md"), `rpath` (the source path on disk), `hash` (content hash), `summary` (Extractive 3-sentence summary)
- `heading`
    - *Metadata:* `name` (e.g., "Database Operations"), `level` (1-6)
- `chunk`
    - *Metadata:* `id` (the passage ID in the index), `start_char`, `end_char`

**Relationships:** every node names its parent in the `parent` column:
- folder → document
- document → heading, heading (H1) → heading (H2)
- heading → chunk, or document → chunk for text without headings

A chunk that names a code symbol is also linked to it (`doc_explains`).

### 2. How the Search Pipeline Uses the Graph

The graph is used when it is asked for: `gleann search --graph`, `gleann ask --graph`, or `"graph_context": true` over REST and MCP.

When a user asks: *"How do I restart the cache?"*

1. **Precision Vector Match:** The BM25/Vector hybrid search perfectly targets `Chunk_42`: *"Run the manual override script to clear the cache."* With `--rerank`, the reranker scores the plain chunks at this point.
2. **Instant Graph Traversal:** Before passing the results on, Gleann follows the document hierarchy from `Chunk_42` *up* to the root. Every node is a row of the `doc_nodes` table in the index database (`id`, `type` = folder/document/heading/chunk, `parent`, `name`, `level`, `rpath`, `summary`, ...), so the walk follows the `parent` column (indexed) with small SQL queries, for example:
   ```sql
   SELECT id, type, parent, name, level, summary FROM doc_nodes WHERE id = ?  -- repeated with the parent id
   ```
3. **Context Stitching:** The engine instantly realizes this chunk lives at:
   `production > maintenance.md > Database Operations > Emergency Overrides`
4. **Enriched Injection:** The LLM receives the location and the summary with the chunk:
   > `Location: production > maintenance.md > Database Operations > Emergency Overrides`
   > `Summary: Procedures for maintaining critical prod systems.`
   > `Run the manual override script to clear the cache.`

### 3. Benefits of the Hierarchical Graph

- **Eliminates LLM Hallucination:** The LLM perfectly understands that the script is for *Production Database Overrides*, completely eliminating ambiguous answers.

### 4. End-to-End Execution Flow (Mermaid Diagram)

The following sequence diagram illustrates the complete RAG query pipeline, from vector matching to graph context traversal and, with `gleann ask --agent`, the tool loop.

```mermaid
sequenceDiagram
    participant U as User / MCP Client
    participant V as Vector Database
    participant G as Graph (SQLite)
    participant R as Reranker
    participant L as Chat LLM

    U->>V: Ask: "How do I restart the cache?"
    V-->>U: Return Top 20 Chunks
    
    opt --rerank
        U->>R: Send Chunks
        R-->>U: Return the best scored Chunks
    end

    rect rgb(85, 93, 102)
        note right of U: Graph Context Stitching (--graph)
        U->>G: Walk doc_nodes parents from the chunk to its document
        G-->>U: Return path + document summary
        U->>U: Add `Location: ...` and `Summary: ...` to Chunk
    end

    rect rgb(85, 93, 102)
        note right of U: LLM Generation
        U->>L: Prompt + Context Chunks
        L-->>U: Final Answer
        opt --agent (up to 6 steps)
            L-->>U: Action: read_full_document(vpath)
            U->>G: Query `rpath` for `vpath`
            G-->>U: Return real physical path
            U->>U: Read file from disk
            U->>L: Supply Full Document text
            L-->>U: Final Answer
        end
    end
```

### 5. How the LLM Fetches the Full File (Agent Mode & MCP)

A plain `gleann ask` sends the context blocks once and has no tools. `gleann ask --agent` runs a **ReAct loop**, a text protocol that needs no native function calling from the model:

1. **System Prompt:** The prompt lists the tools, among them `read_full_document(vpath)`, and the `Action:` / `Action Input:` format.
2. **The LLM Decides:** The LLM reads a search result and realizes it lacks, say, the script's arguments.
3. **Tool Execution:** The LLM answers with `Action: read_full_document` and the document's `vpath`.
4. **Gleann Backend Resolution:** Gleann queries the document graph with the `vpath` to retrieve the `rpath` on disk, reads the file only inside the source directory of the index, falls back to assembling the text from the graph's `chunk` nodes if it is unreachable, and feeds it back to the LLM as an observation.
5. **Limit:** The loop ends with the LLM's final answer, after 6 steps at the latest.

#### The MCP (Model Context Protocol) Angle
If Gleann is running as an **MCP Server** (e.g., connected to Cursor or Claude Desktop), the mechanics shift slightly:
- Gleann itself does not run the LLM. The AI Editor (Cursor/Claude) runs the LLM.
- Gleann exposes `gleann_search(index, query)` and, with `gleann mcp --tools full`, `gleann_read_full_document(index, vpath)` as **MCP Tools**. In the default `core` profile `gleann_read` reads a file by path.
- When the AI Editor LLM decides it needs a file, it sends an MCP JSON-RPC execution request to Gleann. Gleann translates the `vpath` to `rpath`, reads the file, and returns the raw string via MCP. The editor's LLM handles the rest!

### 6. How this Graph Hierarchy Benefits Source Code

While Markdown documents use Headings (`H1`, `H2`) for their hierarchy, **Source Code** (like `main.go` or Python files) uses AST (Abstract Syntax Trees).

Code files are not part of the document tree. They have a graph of their own (`files`, `symbols` and `graph_edges`), and the **graph still radically improves code search**:

Instead of `Folder -> Document -> Heading -> Chunk`, Gleann maps code as **file → symbol**, with `CALLS`, `IMPLEMENTS` and `REFERENCES` edges between the symbols.

**Example for Code Retrieval:**
1. A chunk is found containing `db.Connect()`. AST chunking gave it a header line that names its file and symbol: `// file: pkg/db/postgres.go — pkg/db/postgres.go:Connect`.
2. With `--graph`, Gleann looks up the symbols of the chunk and adds their callers and callees.
3. The LLM receives the chunk with its header and that neighbourhood.

This stops the LLM from confusing a backend database connector with a frontend API connector, purely because the index provided the file, the symbol and its place in the call graph.
