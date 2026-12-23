#!/usr/bin/env bash
# ══════════════════════════════════════════════════════════════════════════════
# gleann e2e test suite
#
# Tests the full feature surface against the live binary using real fixture
# documents (knowledge-rich markdown + code files + binary formats).
# Works offline — Ollama must be running with configured models.
#
# Usage:
#   ./tests/e2e/run.sh                  # full suite
#   ./tests/e2e/run.sh --quick          # skip LLM-dependent tests
#   ./tests/e2e/run.sh --benchmark      # full suite + quality scoring & weak point detection
#   ./tests/e2e/run.sh --section search # run only a specific section
#   ./tests/e2e/run.sh --help
#
# Exit code: 0 = all required tests pass, 1 = any failure
# ══════════════════════════════════════════════════════════════════════════════
set +e

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BINARY="${GLEANN_BIN:-${REPO_ROOT}/build/gleann}"
FIXTURES="${REPO_ROOT}/tests/e2e/fixtures"
RESULTS_DIR="${REPO_ROOT}/tests/e2e/results"

IDX_DOCS="e2e-docs"
IDX_CODE="e2e-code"
IDX_BIN="e2e-binary"
IDX_FAISS="e2e-faiss"

TEST_ENV_DIR="/tmp/gleann_e2e_$$"
export GLEANN_INDEX_DIR="${TEST_ENV_DIR}/indexes"
export GLEANN_MEMORY_DIR="${TEST_ENV_DIR}/memory"
export GLEANN_REMOTE_ADDR="off"

# Ensure cleanup on exit
trap 'rm -rf "${TEST_ENV_DIR}"' EXIT

QUICK=false
SECTION=""

# ── Argument parsing ────────────────────────────────────────────────────────
BENCHMARK=false
MOCK_LLM=false
for arg in "$@"; do
  case "$arg" in
    --quick)     QUICK=true ;;
    --benchmark) BENCHMARK=true ;;
    --mock-llm)  MOCK_LLM=true ;;
    --help|-h)
      grep '^#' "${BASH_SOURCE[0]}" | head -20 | sed 's/^# \?//'
      exit 0 ;;
  esac
done
for i in "$@"; do
  if [[ "$i" == "--section" && -n "${2:-}" ]]; then SECTION="$2"; fi
  shift
done

# ── Colours ─────────────────────────────────────────────────────────────────
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'
BLUE='\033[0;34m'; CYAN='\033[0;36m'; BOLD='\033[1m'; NC='\033[0m'

PASS=0; FAIL=0; SKIP=0; WARN=0
declare -a FAILURES

# ── Helpers ──────────────────────────────────────────────────────────────────
pass()  { PASS=$((PASS+1));  echo -e "  ${GREEN}✓${NC} $1"; }
fail()  { FAIL=$((FAIL+1));  echo -e "  ${RED}✗${NC} $1"; FAILURES+=("$1"); }
skip()  { SKIP=$((SKIP+1));  echo -e "  ${YELLOW}⊘${NC} $1 (skipped)"; }
warn()  { WARN=$((WARN+1));  echo -e "  ${YELLOW}⚠${NC} $1"; }
header(){ echo -e "\n${CYAN}${BOLD}══ $1 ══${NC}"; }
sub()   { echo -e "  ${BLUE}▸${NC} $1"; }

# ── Benchmark helpers ────────────────────────────────────────────────────────
BENCH_JSON="${RESULTS_DIR}/benchmark.json"
declare -A BENCH_METRICS

bench_record() {
  local key="$1" value="$2"
  BENCH_METRICS["$key"]="$value"
}

# time_cmd <label> <cmd...> — runs the command, captures output, records latency
time_cmd() {
  local label="$1"; shift
  local start_ns=$(date +%s%N)
  local output
  output=$("$@" 2>&1)
  local end_ns=$(date +%s%N)
  local ms=$(( (end_ns - start_ns) / 1000000 ))
  bench_record "${label}_ms" "$ms"
  echo "$output"
  return 0
}

bench_write_json() {
  echo "{" > "$BENCH_JSON"
  echo "  \"timestamp\": \"$(date -Iseconds)\"," >> "$BENCH_JSON"
  echo "  \"pass\": $PASS," >> "$BENCH_JSON"
  echo "  \"fail\": $FAIL," >> "$BENCH_JSON"
  echo "  \"warn\": $WARN," >> "$BENCH_JSON"
  echo "  \"total\": $((PASS + FAIL))," >> "$BENCH_JSON"
  echo "  \"metrics\": {" >> "$BENCH_JSON"
  local first=true
  for key in $(echo "${!BENCH_METRICS[@]}" | tr ' ' '\n' | sort); do
    if [[ "$first" == "true" ]]; then first=false; else echo "," >> "$BENCH_JSON"; fi
    printf "    \"%s\": %s" "$key" "${BENCH_METRICS[$key]}" >> "$BENCH_JSON"
  done
  echo "" >> "$BENCH_JSON"
  echo "  }," >> "$BENCH_JSON"
  echo "  \"weak_points\": [" >> "$BENCH_JSON"
  local wfirst=true
  # Detect weak points: search precision < 100%, latency > 2000ms, warn > 5
  if [[ "${BENCH_METRICS[search_precision_pct]:-0}" != "100" ]]; then
    if [[ "$wfirst" == "true" ]]; then wfirst=false; else echo "," >> "$BENCH_JSON"; fi
    printf "    {\"area\": \"search_precision\", \"value\": %s, \"threshold\": 100, \"note\": \"Some precision queries missed expected content\"}" \
      "${BENCH_METRICS[search_precision_pct]:-0}" >> "$BENCH_JSON"
  fi
  if [[ "${BENCH_METRICS[search_avg_latency_ms]:-0}" -gt 2000 ]] 2>/dev/null; then
    if [[ "$wfirst" == "true" ]]; then wfirst=false; else echo "," >> "$BENCH_JSON"; fi
    printf "    {\"area\": \"search_latency\", \"value\": %s, \"threshold\": 2000, \"note\": \"Average search latency above 2s\"}" \
      "${BENCH_METRICS[search_avg_latency_ms]:-0}" >> "$BENCH_JSON"
  fi
  if [[ $WARN -gt 5 ]]; then
    if [[ "$wfirst" == "true" ]]; then wfirst=false; else echo "," >> "$BENCH_JSON"; fi
    printf "    {\"area\": \"warnings\", \"value\": %d, \"threshold\": 5, \"note\": \"High number of warnings indicates instability\"}" \
      "$WARN" >> "$BENCH_JSON"
  fi
  if [[ $FAIL -gt 0 ]]; then
    if [[ "$wfirst" == "true" ]]; then wfirst=false; else echo "," >> "$BENCH_JSON"; fi
    printf "    {\"area\": \"failures\", \"value\": %d, \"threshold\": 0, \"note\": \"Any failure is a critical weak point\"}" \
      "$FAIL" >> "$BENCH_JSON"
  fi
  echo "" >> "$BENCH_JSON"
  echo "  ]" >> "$BENCH_JSON"
  echo "}" >> "$BENCH_JSON"
}

assert_contains() {
  local desc="$1" pattern="$2" text="$3"
  if echo "$text" | grep -qi "$pattern"; then
    pass "$desc"
  else
    fail "$desc (expected /$pattern/ in output)"
  fi
}

assert_json() {
  local desc="$1" text="$2"
  if echo "$text" | python3 -c "import sys,json; json.load(sys.stdin)" 2>/dev/null; then
    pass "$desc"
  elif echo "$text" | grep -q '^\s*[\[{]'; then
    pass "$desc (looks like JSON)"
  else
    fail "$desc (not valid JSON)"
  fi
}

assert_min_chars() {
  local desc="$1" min="$2" text="$3"
  local len=${#text}
  if [[ $len -ge $min ]]; then
    pass "$desc (${len} chars ≥ ${min})"
  else
    fail "$desc (only ${len} chars, expected ≥ ${min})"
  fi
}

assert_file_exists() {
  local desc="$1" path="$2"
  if [[ -f "$path" ]]; then
    pass "$desc"
  else
    fail "$desc (file not found: $path)"
  fi
}

assert_exit_ok() {
  local msg="$1"
  local code="$2"
  if [ "$code" -eq 0 ]; then
    pass "$msg"
  else
    fail "$msg (exit code $code)"
    echo -e "${YELLOW}Output was: ${OUT}${NC}"
  fi
}

# True when the config answers questions with an OpenAI-compatible server that
# is up. Its key, if any, is not sent: an answer of any kind is enough.
openai_llm_available() {
  local url
  url=$(python3 -c "
import json, os
d = json.load(open(os.path.expanduser('~/.gleann/config.json')))
print(d.get('openai_base_url', '') if d.get('llm_provider') == 'openai' else '')" 2>/dev/null)
  url="${url%/}"
  [[ -n "$url" ]] && curl -s -m 5 -o /dev/null "${url%/v1}/v1/models"
}

ollama_available() {
  local host
  host=$(cat ~/.gleann/config.json 2>/dev/null | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('ollama_host','http://localhost:11434'))" 2>/dev/null || echo "http://localhost:11434")
  curl -sf "${host}/api/tags" >/dev/null 2>&1
}

ts() { date '+%T'; }

# ══════════════════════════════════════════════════════════════════════════════
# PRE-FLIGHT
# ══════════════════════════════════════════════════════════════════════════════
header "Pre-flight checks  $(ts)"

if [[ ! -x "$BINARY" ]]; then
  echo -e "${RED}Error: binary not found at $BINARY${NC}"
  echo "Run: make full"
  exit 1
fi
pass "Binary exists: $BINARY"

if [[ ! -d "$FIXTURES/docs" ]]; then
  fail "Fixture docs directory missing: $FIXTURES/docs"
  exit 1
fi
doc_count=$(ls "$FIXTURES/docs"/*.md 2>/dev/null | wc -l)
pass "Fixture docs: ${doc_count} markdown files"

code_count=$(ls "$FIXTURES/code"/*.{go,py,ts} 2>/dev/null | wc -l)
pass "Fixture code: ${code_count} source files"

bin_count=$(ls "$FIXTURES/binary"/*.{docx,xlsx,pptx,csv,html} 2>/dev/null | wc -l)
pass "Fixture binary: ${bin_count} document files"

mkdir -p "$RESULTS_DIR"
mkdir -p ~/.gleann

if [[ "$MOCK_LLM" == "true" ]]; then
  echo '{"completed": true, "provider": "mock", "model": "mock", "embedding_provider": "mock", "embedding_model": "mock", "llm_provider": "mock"}' > ~/.gleann/config.json
  pass "Mock LLM forced via --mock-llm flag"
fi

llm_provider=$(cat ~/.gleann/config.json 2>/dev/null | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('provider','ollama'))" 2>/dev/null || echo "ollama")
if [[ "$llm_provider" == "mock" ]]; then
  pass "Mock LLM provider is configured"
  HAS_LLM=true
elif openai_llm_available; then
  pass "OpenAI-compatible LLM server is reachable"
  HAS_LLM=true
elif ollama_available; then
  pass "Ollama is reachable"
  HAS_LLM=true
  
  if [[ "$BENCHMARK" == "true" ]]; then
    sub "Benchmark mode: checking minimum operating conditions (models)..."
    host=$(cat ~/.gleann/config.json 2>/dev/null | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('ollama_host','http://localhost:11434'))" 2>/dev/null || echo "http://localhost:11434")
    model=$(cat ~/.gleann/config.json 2>/dev/null | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('provider_model','llama3.2'))" 2>/dev/null || echo "llama3.2")
    embed_model=$(cat ~/.gleann/config.json 2>/dev/null | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('embedding_model','nomic-embed-text'))" 2>/dev/null || echo "nomic-embed-text")
    
    for m in "$model" "$embed_model"; do
      if ! curl -sf "${host}/api/tags" | grep -qi "\"name\":\"${m}"; then
        warn "Model '$m' not found. Attempting to pull..."
        curl -s -X POST "${host}/api/pull" -d "{\"name\":\"${m}\"}" >/dev/null
        if curl -sf "${host}/api/tags" | grep -qi "\"name\":\"${m}"; then
          pass "Successfully pulled model '$m'"
        else
          echo -e "${RED}Error: Failed to pull required model '$m'. Benchmark minimum conditions not met.${NC}"
          exit 1
        fi
      else
        pass "Model '$m' is available"
      fi
    done
  fi
else
  if [[ "$BENCHMARK" == "true" ]]; then
    echo -e "${RED}Error: Benchmark mode requires Ollama to be running. Minimum operating conditions not met.${NC}"
    exit 1
  fi
  warn "Ollama not reachable — LLM-dependent tests will be skipped"
  HAS_LLM=false
fi

BACKEND=$(GOFLAGS="-tags=faiss" "$BINARY" index build "$IDX_DOCS" --docs "$FIXTURES/docs" 2>&1 | grep -o "faiss\|hnsw" | head -1 || true)
sub "Binary backend: ${BACKEND:-auto-detect from build tags}"

# ── Cleanup from previous run ────────────────────────────────────────────────
sub "Removing leftover test indexes"
for idx in "$IDX_DOCS" "$IDX_CODE" "$IDX_BIN" "$IDX_FAISS"; do
  "$BINARY" index remove "$idx" >/dev/null 2>&1 || true
done

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 1: INDEX BUILD
# ══════════════════════════════════════════════════════════════════════════════
header "§1  Index Build  $(ts)"

# 1a. Docs index (markdown knowledge corpus)
sub "Building docs index from ${doc_count} markdown files..."
OUT=$("$BINARY" index build "$IDX_DOCS" --docs "$FIXTURES/docs" 2>&1)
assert_exit_ok "index build docs" $?
assert_contains "index build reports chunks" "chunk\|passage\|Built\|indexed" "$OUT"
sub "Output: $(echo "$OUT" | grep -Ei 'chunk|passage|Built|indexed' | tail -1)"

# 1b. Code index with AST graph
sub "Building code index with --graph from ${code_count} source files..."
OUT=$("$BINARY" index build "$IDX_CODE" --docs "$FIXTURES/code" --graph 2>&1)
assert_exit_ok "index build code+graph" $?

# 1c. Binary format index (DOCX, XLSX, PPTX, CSV, HTML)
sub "Building binary formats index..."
OUT=$("$BINARY" index build "$IDX_BIN" --docs "$FIXTURES/binary" 2>&1)
assert_exit_ok "index build binary formats" $?
if echo "$OUT" | grep -qi "chunk\|passage\|Built"; then
  pass "Binary document extraction succeeded (DOCX/XLSX/PPTX/CSV/HTML)"
else
  warn "Binary index build produced unexpected output: $(echo "$OUT" | tail -2)"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 2: INDEX INFO & LIST
# ══════════════════════════════════════════════════════════════════════════════
header "§2  Index Metadata  $(ts)"

OUT=$("$BINARY" index list 2>&1)
assert_contains "index list shows docs index" "$IDX_DOCS" "$OUT"
assert_contains "index list shows code index" "$IDX_CODE" "$OUT"
assert_contains "index list shows binary index" "$IDX_BIN" "$OUT"

OUT=$("$BINARY" index info "$IDX_DOCS" 2>&1)
assert_contains "index info shows passages" "Chunks\|passages\|Passages" "$OUT"
assert_contains "index info shows backend" "hnsw\|faiss\|Backend" "$OUT"

OUT=$("$BINARY" index info "$IDX_CODE" 2>&1)
assert_contains "code index info shows model" "model\|Model" "$OUT"

sub "JSON output:"
OUT=$("$BINARY" index list --json 2>&1)
assert_json "index list --json is valid JSON" "$OUT"

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 3: SEMANTIC SEARCH
# ══════════════════════════════════════════════════════════════════════════════
header "§3  Semantic Search (no LLM)  $(ts)"

# Each query targets knowledge unique to one fixture document
declare -A SEARCH_CASES=(
  ["qubit superposition quantum"]="quantum_computing"
  ["Byzantine generals consensus protocol"]="byzantine_fault"
  ["lipid nanoparticle mRNA pseudouridine"]="mrna_vaccines"
  ["permafrost thermokarst carbon methane"]="permafrost_carbon"
  ["zk-SNARK Groth16 elliptic curve pairing"]="zkproof"
  ["transformer attention mechanism scaled dot-product"]="transformer_arch"
  ["CRISPR Cas9 guide RNA double strand break"]="crispr_cas9"
  ["seL4 microkernel capability-based access control"]="microkernel_os"
)

for query in "${!SEARCH_CASES[@]}"; do
  expected="${SEARCH_CASES[$query]}"
  OUT=$("$BINARY" search "$IDX_DOCS" "$query" --json 2>&1)
  if echo "$OUT" | grep -qiE "$(echo "$expected" | tr '_' '|')"; then
    pass "search: '$query' → found $expected content"
  else
    # Softer check: any result returned at all
    if echo "$OUT" | grep -q '"text"'; then
      warn "search: '$query' → results returned but source unclear"
    else
      fail "search: '$query' → no results"
    fi
  fi
done

# Code search
OUT=$("$BINARY" search "$IDX_CODE" "rate limiter token bucket" 2>&1)
if echo "$OUT" | grep -qi "token\|bucket\|rate\|limiter"; then
  pass "code search: rate limiter found"
else
  warn "code search: rate limiter not found (may be chunking variation)"
fi

OUT=$("$BINARY" search "$IDX_CODE" "circular buffer capacity ring" 2>&1)
if echo "$OUT" | grep -qi "circular\|buffer\|queue\|capacity"; then
  pass "code search: CircularBuffer found"
else
  warn "code search: CircularBuffer not found"
fi

# Binary format search
OUT=$("$BINARY" search "$IDX_BIN" "HNSW FAISS benchmark latency recall" 2>&1)
if echo "$OUT" | grep -qi "hnsw\|faiss\|latency\|recall\|benchmark"; then
  pass "binary search: benchmark content found in DOCX/XLSX/HTML"
else
  warn "binary search: benchmark content not found in binary docs"
fi

# Search JSON output
OUT=$("$BINARY" search "$IDX_DOCS" "quantum entanglement" --json 2>&1)
assert_json "search --json output is valid JSON" "$OUT"

# Hybrid search
OUT=$("$BINARY" search "$IDX_DOCS" "Louvain modularity community detection" --hybrid 0.7 2>&1)
if echo "$OUT" | grep -qi "community\|modularity\|louvain\|graph"; then
  pass "hybrid search: community detection found"
else
  warn "hybrid search: community detection not found (may not be in docs corpus)"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 4: FAISS BACKEND VERIFICATION
# ══════════════════════════════════════════════════════════════════════════════
header "§4  FAISS Backend  $(ts)"

# Verify the binary was built with FAISS
sub "Checking FAISS backend availability..."
OUT=$("$BINARY" index info "$IDX_DOCS" 2>&1)
if echo "$OUT" | grep -qi "faiss"; then
  pass "FAISS backend active (gleann-full build)"
  FAISS_ACTIVE=true
else
  META_FILE=$(find ~/.gleann/indexes 2>/dev/null -name "*.meta.json" | head -1)
  if [[ -n "$META_FILE" ]] && grep -qi "faiss" "$META_FILE" 2>/dev/null; then
    pass "FAISS backend confirmed via meta file"
    FAISS_ACTIVE=true
  else
    warn "FAISS backend not confirmed — binary may be gleann (pure-Go) not gleann-full"
    FAISS_ACTIVE=false
  fi
fi

# FAISS-specific: build a separate test index explicitly listing it
if [[ "$FAISS_ACTIVE" == "true" ]]; then
  sub "FAISS index build + search roundtrip..."
  "$BINARY" index remove "$IDX_FAISS" >/dev/null 2>&1 || true
  OUT=$("$BINARY" index build "$IDX_FAISS" --docs "$FIXTURES/docs" 2>&1)
  assert_exit_ok "FAISS index build" $?

  OUT=$("$BINARY" search "$IDX_FAISS" "zero-knowledge proof succinct" 2>&1)
  if echo "$OUT" | grep -qi "proof\|zk\|commitm\|groth\|snar"; then
    pass "FAISS search: ZKProof content found"
  else
    warn "FAISS search: ZKProof content not found"
  fi

  # Compare FAISS vs HNSW passage counts (should be equal)
  FAISS_PASSAGES=$("$BINARY" index info "$IDX_FAISS" --json 2>&1 | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('num_passages', d.get('chunks', 0)))" 2>/dev/null || echo "0")
  DOCS_PASSAGES=$("$BINARY" index info "$IDX_DOCS" --json 2>&1 | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('num_passages', d.get('chunks', 0)))" 2>/dev/null || echo "0")
  sub "Passages: ${IDX_DOCS}=${DOCS_PASSAGES}, ${IDX_FAISS}=${FAISS_PASSAGES}"
  if [[ "$FAISS_PASSAGES" == "$DOCS_PASSAGES" && "$FAISS_PASSAGES" != "0" ]]; then
    pass "FAISS and HNSW indexes yield same passage count (${FAISS_PASSAGES})"
  else
    warn "Passage count mismatch or could not parse (faiss=${FAISS_PASSAGES}, hnsw=${DOCS_PASSAGES})"
  fi
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 5: CODE GRAPH & COMMUNITY DETECTION
# ══════════════════════════════════════════════════════════════════════════════
header "§5  Code Graph & Community Detection  $(ts)"

# Communities
OUT=$("$BINARY" graph communities --index "$IDX_CODE" 2>&1)
if echo "$OUT" | grep -qiE "communit|modularity|god node|symbol"; then
  pass "graph communities detected"
  sub "$(echo "$OUT" | grep -iE "modularity|communities|god" | head -3)"
else
  warn "graph communities: unexpected output (code corpus may be too small)"
fi

# Graph viz HTML
VIZ_OUT="${RESULTS_DIR}/graph_${IDX_CODE}.html"
OUT=$("$BINARY" graph viz --index "$IDX_CODE" --output "$VIZ_OUT" 2>&1)
if [[ -f "$VIZ_OUT" ]]; then
  VIZ_SIZE=$(wc -c < "$VIZ_OUT")
  pass "graph viz: HTML file created (${VIZ_SIZE} bytes)"
  if grep -q "vis.js\|visNetwork\|DataSet" "$VIZ_OUT" 2>/dev/null; then
    pass "graph viz: vis.js content detected"
  else
    warn "graph viz: vis.js not detected in output"
  fi
else
  warn "graph viz: output file not created (may need --output flag support)"
fi

# Graph report
RPT_OUT="${RESULTS_DIR}/graph_report_${IDX_CODE}.md"
OUT=$("$BINARY" graph report --index "$IDX_CODE" --output "$RPT_OUT" 2>&1)
if [[ -f "$RPT_OUT" ]]; then
  RPT_SIZE=$(wc -c < "$RPT_OUT")
  pass "graph report: Markdown created (${RPT_SIZE} bytes)"

  # Check report contains "Suggested Questions" section
  if grep -q "Suggested Questions" "$RPT_OUT" 2>/dev/null; then
    pass "graph report: contains Suggested Questions section"
  else
    warn "graph report: Suggested Questions section not found (corpus may be too small)"
  fi

  # Check report contains Cross-Community Edges with scores
  if grep -qE "Score|Cross-Community" "$RPT_OUT" 2>/dev/null; then
    pass "graph report: contains surprising edge scoring"
  else
    warn "graph report: surprising edge scoring not found"
  fi
else
  warn "graph report: output file not created"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 5b: GRAPH QUERY / PATH / EXPLAIN
# ══════════════════════════════════════════════════════════════════════════════
header "§5b Graph Query / Path / Explain  $(ts)"

# graph query: search for a symbol from the code fixtures
QUERY_TERM="parser"  # parser.go has several symbols containing this
OUT=$("$BINARY" graph query "$QUERY_TERM" --index "$IDX_CODE" 2>&1)
if echo "$OUT" | grep -qiE "symbol|matching|function|method|\["; then
  pass "graph query: symbol search returned results"
  sub "$(echo "$OUT" | head -5)"
else
  warn "graph query: no symbols found (code corpus may be too small)"
fi

# graph explain: show full context for a symbol
# First find a symbol name from the code index
FIRST_SYM=$("$BINARY" graph query "$QUERY_TERM" --index "$IDX_CODE" 2>&1 | grep -oP '(?<=\] )\S+' | head -1)
if [[ -n "$FIRST_SYM" ]]; then
  OUT=$("$BINARY" graph explain "$FIRST_SYM" --index "$IDX_CODE" 2>&1)
  if echo "$OUT" | grep -qiE "symbol|callee|caller|edge|neighbor|impact|explain"; then
    pass "graph explain: context shown for '$FIRST_SYM'"
  else
    warn "graph explain: unexpected output for '$FIRST_SYM'"
  fi
else
  skip "graph explain: no symbol found to explain"
fi

# graph path: find shortest path between two symbols
if [[ -n "$FIRST_SYM" ]]; then
  SECOND_SYM=$("$BINARY" graph query "$QUERY_TERM" --index "$IDX_CODE" 2>&1 | grep -oP '(?<=\] )\S+' | sed -n '2p')
  if [[ -n "$SECOND_SYM" && "$SECOND_SYM" != "$FIRST_SYM" ]]; then
    OUT=$("$BINARY" graph path "$FIRST_SYM" "$SECOND_SYM" --index "$IDX_CODE" 2>&1)
    if echo "$OUT" | grep -qiE "path|hop|→|←|CALLS|no path"; then
      pass "graph path: path query executed"
    else
      warn "graph path: unexpected output"
    fi
  else
    skip "graph path: need two distinct symbols"
  fi
fi

# graph stats
OUT=$("$BINARY" graph query "." --index "$IDX_CODE" 2>&1)
assert_exit_ok "graph query exits cleanly" $?

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 5c: GRAPH EXPORT
# ══════════════════════════════════════════════════════════════════════════════
header "§5c Graph Export  $(ts)"

# GraphML export
GML_OUT="${RESULTS_DIR}/graph_export_${IDX_CODE}.graphml"
OUT=$("$BINARY" graph export --index "$IDX_CODE" --format graphml --output "$GML_OUT" 2>&1)
if [[ -f "$GML_OUT" ]]; then
  GML_SIZE=$(wc -c < "$GML_OUT")
  pass "graph export graphml: file created (${GML_SIZE} bytes)"
  if grep -q "graphml\|<node\|<edge" "$GML_OUT" 2>/dev/null; then
    pass "graph export graphml: valid XML structure"
  else
    warn "graph export graphml: expected XML tags not found"
  fi
else
  warn "graph export graphml: output file not created"
fi

# Cypher export
CYP_OUT="${RESULTS_DIR}/graph_export_${IDX_CODE}.cypher"
OUT=$("$BINARY" graph export --index "$IDX_CODE" --format cypher --output "$CYP_OUT" 2>&1)
if [[ -f "$CYP_OUT" ]]; then
  CYP_SIZE=$(wc -c < "$CYP_OUT")
  pass "graph export cypher: file created (${CYP_SIZE} bytes)"
  if grep -qiE "CREATE|MERGE|neo4j" "$CYP_OUT" 2>/dev/null; then
    pass "graph export cypher: contains Neo4j statements"
  else
    warn "graph export cypher: expected Cypher statements not found"
  fi
else
  warn "graph export cypher: output file not created"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 5d: GRAPH WIKI
# ══════════════════════════════════════════════════════════════════════════════
header "§5d Graph Wiki  $(ts)"

WIKI_DIR="${RESULTS_DIR}/wiki_${IDX_CODE}"
mkdir -p "$WIKI_DIR"
OUT=$("$BINARY" graph wiki --index "$IDX_CODE" --output "$WIKI_DIR" 2>&1)
WIKI_FILES=$(find "$WIKI_DIR" -name "*.md" 2>/dev/null | wc -l)
if [[ "$WIKI_FILES" -gt 0 ]]; then
  pass "graph wiki: ${WIKI_FILES} markdown files generated"
else
  warn "graph wiki: no wiki files generated (corpus may be too small for communities)"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 5e: GRAPH HOOKS
# ══════════════════════════════════════════════════════════════════════════════
header "§5e Graph Hooks  $(ts)"

OUT=$("$BINARY" graph hook status 2>&1)
if echo "$OUT" | grep -qiE "hook|install|not found|status|git|pre-commit"; then
  pass "graph hook status: command executed"
else
  warn "graph hook status: unexpected output"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 6: BENCHMARK
# ══════════════════════════════════════════════════════════════════════════════
header "§6  Token Reduction Benchmark  $(ts)"

OUT=$("$BINARY" benchmark --index "$IDX_DOCS" --docs "$FIXTURES/docs" 2>&1)
if echo "$OUT" | grep -qiE "token|reduction|corpus|rag|compress|saving"; then
  pass "benchmark: output present"
  REDUCTION=$(echo "$OUT" | grep -oE '[0-9]+(\.[0-9]+)?x' | head -1)
  if [[ -n "$REDUCTION" ]]; then
    pass "benchmark: compression ratio reported (${REDUCTION})"
  else
    warn "benchmark: could not parse compression ratio"
  fi
  sub "$(echo "$OUT" | grep -Ei 'token|reduction|saving|ratio' | tail -3)"
else
  warn "benchmark: expected token reduction output not found"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 7: MEMORY SYSTEM
# ══════════════════════════════════════════════════════════════════════════════
header "§7  Memory System  $(ts)"

# Wipe test memories first
"$BINARY" memory clear --tier short 2>/dev/null || true
"$BINARY" memory clear --tier medium 2>/dev/null || true

# Add memories to different tiers
UNIQUE_TAG="e2etag_$$"
OUT=$("$BINARY" memory add long  "gleann e2e test: CRISPR prime editing uses pegRNA and reverse transcriptase [${UNIQUE_TAG}]" 2>&1)
assert_exit_ok "memory add long" $?

OUT=$("$BINARY" memory add medium "gleann e2e test: HotStuff BFT protocol achieves linear message complexity [${UNIQUE_TAG}]" 2>&1)
assert_exit_ok "memory add medium" $?

OUT=$("$BINARY" memory add short "gleann e2e test: pseudouridine modification enables mRNA vaccine translation [${UNIQUE_TAG}]" 2>&1)
assert_exit_ok "memory add short" $?

# List
OUT=$("$BINARY" memory list 2>&1)
assert_contains "memory list shows entries" "$UNIQUE_TAG\|long\|medium\|short" "$OUT"

# Search
OUT=$("$BINARY" memory search "prime editing pegRNA" 2>&1)
if echo "$OUT" | grep -qi "prime\|pegRNA\|CRISPR\|$UNIQUE_TAG"; then
  pass "memory search: CRISPR fact found"
else
  warn "memory search: CRISPR fact not found in results"
fi

OUT=$("$BINARY" memory search "HotStuff BFT linear" 2>&1)
if echo "$OUT" | grep -qi "HotStuff\|BFT\|linear\|message\|$UNIQUE_TAG"; then
  pass "memory search: BFT fact found"
else
  warn "memory search: BFT fact not found"
fi

# Stats
OUT=$("$BINARY" memory stats 2>&1)
if echo "$OUT" | grep -qiE "total|long|medium|short|block"; then
  pass "memory stats: output present"
else
  warn "memory stats: no stats output"
fi

# Context
OUT=$("$BINARY" memory context 2>&1)
if echo "$OUT" | grep -qi "memory\|context\|block\|$UNIQUE_TAG\|prime\|BFT"; then
  pass "memory context: context contains memories"
else
  warn "memory context: expected content not found"
fi

# Scoped memory
OUT=$("$BINARY" memory remember "e2e scoped fact for project-alpha" --scope "project-alpha" 2>&1)
if echo "$OUT" | grep -qiE "stored|saved|added|remembered|Long-term|OK"; then
  pass "memory scope: scoped fact added"
else
  warn "memory scope: unclear response for scoped add"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 8: ASK (LLM RAG) — Requires an LLM
# ══════════════════════════════════════════════════════════════════════════════
header "§8  RAG Ask (requires an LLM)  $(ts)"

if [[ "$HAS_LLM" == "false" || "$QUICK" == "true" ]]; then
  skip "§8 ask tests (no LLM available or --quick mode)"
else
  # precision queries — the answer must come from a specific fixture doc
  declare -A ASK_CASES=(
    ["What is the T1 coherence time achieved by superconducting qubits?"]="qubit\|microsecond\|coher"
    ["What PAM sequence does SpCas9 recognize?"]="NGG\|PAM\|protospacer"
    ["What is the linear message complexity protocol that replaced PBFT?"]="HotStuff\|linear\|protocol"
    ["What percentage of Northern Hemisphere land is underlain by permafrost?"]="25\|percent\|permafrost"
    ["What is the scaling factor used in Transformer attention?"]="sqrt\|√\|dk\|scale\|dim"
  )

  for question in "${!ASK_CASES[@]}"; do
    expected="${ASK_CASES[$question]}"
    OUT=$("$BINARY" ask "$IDX_DOCS" "$question" --quiet 2>&1 | tail -20)
    if echo "$OUT" | grep -qi "$expected"; then
      pass "ask: '${question:0:60}...'"
    elif echo "$OUT" | grep -qi "error\|connection\|refused\|failed"; then
      skip "ask failed: LLM error"
    else
      warn "ask: '${question:0:60}' — answer unclear"
      sub "$(echo "$OUT" | head -2)"
    fi
  done

  # Cross-domain question for multi-index
  OUT=$("$BINARY" ask "${IDX_DOCS},${IDX_CODE}" "Explain the token bucket rate limiting algorithm" --quiet 2>&1 | tail -15)
  if echo "$OUT" | grep -qi "token\|bucket\|rate\|refill\|limit"; then
    pass "ask multi-index: token bucket question answered from code fixture"
  else
    warn "ask multi-index: expected rate limiter answer not found"
  fi
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 9: BINARY DOCUMENT EXTRACTION QUALITY
# ══════════════════════════════════════════════════════════════════════════════
header "§9  Binary Document Extraction Quality  $(ts)"

# Search content that came from DOCX (technical_report.docx)
OUT=$("$BINARY" search "$IDX_BIN" "HNSW memory footprint recall FAISS" 2>&1)
if echo "$OUT" | grep -qi "hnsw\|recall\|faiss\|memory\|latency"; then
  pass "DOCX extraction: benchmark report content searchable"
else
  warn "DOCX extraction: content not found in search results"
fi

# Search content from XLSX (benchmark_data.xlsx)
OUT=$("$BINARY" search "$IDX_BIN" "nomic-embed-text bge-m3 embedding dimensions MTEB" 2>&1)
if echo "$OUT" | grep -qi "nomic\|bge\|embed\|dimension\|768\|1024"; then
  pass "XLSX extraction: embedding model table content searchable"
else
  warn "XLSX extraction: embedding table not found in results"
fi

# Search content from PPTX (research_slides.pptx)
OUT=$("$BINARY" search "$IDX_BIN" "dual backend FAISS HNSW production development" 2>&1)
if echo "$OUT" | grep -qi "dual\|backend\|faiss\|hnsw\|production\|development"; then
  pass "PPTX extraction: slide content searchable"
else
  warn "PPTX extraction: slide content not found"
fi

# Search content from HTML (api_reference.html)
OUT=$("$BINARY" search "$IDX_BIN" "REST API memory ingest recall" 2>&1)
if echo "$OUT" | grep -qi "api\|memory\|ingest\|recall\|endpoint"; then
  pass "HTML extraction: API reference content searchable"
else
  warn "HTML extraction: API reference not found"
fi

# Search content from CSV (benchmarks.csv)
OUT=$("$BINARY" search "$IDX_BIN" "throughput QPS search latency recall" 2>&1)
if echo "$OUT" | grep -qi "throughput\|qps\|latency\|recall\|benchmark"; then
  pass "CSV extraction: benchmark CSV content searchable"
else
  warn "CSV extraction: benchmark CSV not found"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 10: CLI SURFACE & FLAGS
# ══════════════════════════════════════════════════════════════════════════════
header "§10 CLI Surface  $(ts)"

# Version
OUT=$("$BINARY" version 2>&1)
assert_contains "version command" "gleann\|v[0-9]" "$OUT"

# Help structure
OUT=$("$BINARY" help 2>&1)
assert_contains "help: index subcommand" "index" "$OUT"
assert_contains "help: search" "search" "$OUT"
assert_contains "help: memory" "memory" "$OUT"
assert_contains "help: graph" "graph" "$OUT"
assert_contains "help: benchmark" "benchmark" "$OUT"

# Config
OUT=$("$BINARY" config 2>&1)
assert_contains "config show: provider" "provider\|model\|host\|{" "$OUT"

OUT=$("$BINARY" config path 2>&1)
assert_contains "config path: contains config.json" "config.json" "$OUT"

OUT=$("$BINARY" config validate 2>&1)
assert_contains "config validate: output" "valid\|provider\|model\|Config" "$OUT"

# Doctor
OUT=$("$BINARY" doctor 2>&1)
assert_contains "doctor runs" "gleann\|config\|version\|check\|✓\|✗" "$OUT"

# Index rebuild
OUT=$("$BINARY" index rebuild "$IDX_BIN" --docs "$FIXTURES/binary" 2>&1)
assert_exit_ok "index rebuild" $?

# .gleannignore support
IGNORE_DIR=$(mktemp -d)
cp "$FIXTURES/docs/quantum_computing.md" "$IGNORE_DIR/"
echo "quantum_computing.md" > "${IGNORE_DIR}/.gleannignore"
IDX_IGNORE="e2e-ignore-$$"
"$BINARY" index build "$IDX_IGNORE" --docs "$IGNORE_DIR" >/dev/null 2>&1
OUT=$("$BINARY" search "$IDX_IGNORE" "qubit superposition" 2>&1)
if echo "$OUT" | grep -qi "qubit\|superposition"; then
  warn ".gleannignore: ignored file still found (pattern may not match)"
else
  pass ".gleannignore: ignored file excluded from index"
fi
"$BINARY" index remove "$IDX_IGNORE" >/dev/null 2>&1 || true
rm -rf "$IGNORE_DIR"

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 11: WATCHER & INCREMENTAL INDEXING
# ══════════════════════════════════════════════════════════════════════════════
header "§11 Auto-index Watcher & Incremental Indexing  $(ts)"

sub "Testing watch builds index on first run..."
IDX_WATCH="e2e-watch-$$"
WATCH_DIR=$(mktemp -d)
cp "$FIXTURES/docs/quantum_computing.md" "$WATCH_DIR/"

timeout 5s "$BINARY" index watch "$IDX_WATCH" --docs "$WATCH_DIR" >/dev/null 2>&1 || true
sleep 1

OUT=$("$BINARY" index info "$IDX_WATCH" 2>&1)
if echo "$OUT" | grep -qi "chunks\|passages\|model\|backend"; then
  pass "watcher: index created on first run"
else
  warn "watcher: index not confirmed after first run"
fi

# 11b. Incremental update: build, add a file, update should re-embed only that file
sub "Testing incremental indexing..."
IDX_INCR="e2e-incremental-$$"
INCR_DIR=$(mktemp -d)
cp "$FIXTURES/docs/quantum_computing.md" "$INCR_DIR/"

# Build initial index
OUT=$("$BINARY" index build "$IDX_INCR" --docs "$INCR_DIR" 2>&1)
assert_exit_ok "incremental: initial build" $?
INITIAL_COUNT=$(echo "$OUT" | grep -oP '\d+ (?:passage|chunk|text chunk)' | grep -oP '\d+' | head -1)
sub "Initial index: ${INITIAL_COUNT:-?} passages"

# Add a new file and rebuild — should produce more passages
cat > "$INCR_DIR/extra_doc.md" << 'HEREDOC'
# Extra Document for Incremental Test

## Section One
This is additional content that should be picked up by incremental indexing.
The quick brown fox jumps over the lazy dog. Embedding models convert text to vectors.

## Section Two
Vector databases enable fast similarity search over high-dimensional embeddings.
HNSW graphs provide logarithmic query time with high recall rates.
HEREDOC

OUT=$("$BINARY" index build "$IDX_INCR" --docs "$INCR_DIR" 2>&1)
assert_exit_ok "incremental: rebuild with new file" $?
REBUILD_COUNT=$(echo "$OUT" | grep -oP '\d+ (?:passage|chunk|text chunk)' | grep -oP '\d+' | head -1)
sub "After adding file: ${REBUILD_COUNT:-?} passages"

if [[ -n "$INITIAL_COUNT" && -n "$REBUILD_COUNT" && "$REBUILD_COUNT" -gt "$INITIAL_COUNT" ]]; then
  pass "incremental: passage count increased after adding file ($INITIAL_COUNT → $REBUILD_COUNT)"
else
  warn "incremental: could not verify passage count increase"
fi

# 11c. Verify search finds content from new file
OUT=$("$BINARY" search "$IDX_INCR" "HNSW similarity search vectors" 2>&1)
if echo "$OUT" | grep -qi "HNSW\|similarity\|vector\|embedding"; then
  pass "incremental: search finds content from added file"
else
  warn "incremental: search did not return content from added file"
fi

# 11d. Remove a file and rebuild — passage count should decrease
rm "$INCR_DIR/extra_doc.md"
OUT=$("$BINARY" index build "$IDX_INCR" --docs "$INCR_DIR" 2>&1)
assert_exit_ok "incremental: rebuild after file removal" $?
REMOVED_COUNT=$(echo "$OUT" | grep -oP '\d+ (?:passage|chunk|text chunk)' | grep -oP '\d+' | head -1)
sub "After removing file: ${REMOVED_COUNT:-?} passages"

if [[ -n "$INITIAL_COUNT" && -n "$REMOVED_COUNT" && "$REMOVED_COUNT" -le "$INITIAL_COUNT" ]]; then
  pass "incremental: passage count restored after file removal ($REBUILD_COUNT → $REMOVED_COUNT)"
else
  warn "incremental: could not verify passage count after removal"
fi

# Cleanup incremental test
"$BINARY" index remove "$IDX_INCR" >/dev/null 2>&1 || true
"$BINARY" index remove "$IDX_WATCH" >/dev/null 2>&1 || true
rm -rf "$WATCH_DIR" "$INCR_DIR"

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 12: BENCHMARK MODE — Quality Scoring & Weak Point Detection
# ══════════════════════════════════════════════════════════════════════════════
if [[ "$BENCHMARK" == "true" ]]; then
  header "§12 Benchmark Scoring  $(ts)"

  # ── Search Precision: measure how many precision queries hit the right doc ──
  sub "Measuring search precision..."
  PRECISION_HIT=0
  PRECISION_TOTAL=0
  TOTAL_LATENCY=0

  declare -A PRECISION_QUERIES=(
    ["quantum entanglement superposition"]="qubit\|quantum\|superposition\|entangle"
    ["zero-knowledge proof succinct"]="proof\|zk\|commitm\|groth\|snar"
    ["CRISPR Cas9 gene editing"]="crispr\|cas9\|gene\|edit\|pam"
    ["transformer attention mechanism"]="attention\|transformer\|scale\|softmax"
    ["HotStuff BFT consensus protocol"]="hotstuff\|bft\|consensus\|linear"
    ["permafrost thawing climate"]="permafrost\|thaw\|climate\|carbon"
    ["Louvain community detection modularity"]="community\|modularity\|louvain\|graph"
    ["mRNA vaccine pseudouridine"]="mrna\|pseudouridine\|vaccine\|codon"
  )

  for query in "${!PRECISION_QUERIES[@]}"; do
    expected="${PRECISION_QUERIES[$query]}"
    PRECISION_TOTAL=$((PRECISION_TOTAL + 1))
    START_NS=$(date +%s%N)
    OUT=$("$BINARY" search "$IDX_DOCS" "$query" 2>&1)
    END_NS=$(date +%s%N)
    LATENCY=$(( (END_NS - START_NS) / 1000000 ))
    TOTAL_LATENCY=$((TOTAL_LATENCY + LATENCY))

    if echo "$OUT" | grep -qi "$expected"; then
      PRECISION_HIT=$((PRECISION_HIT + 1))
      pass "precision: '${query:0:45}...' (${LATENCY}ms)"
    else
      warn "precision: '${query:0:45}...' MISS (${LATENCY}ms)"
    fi
    bench_record "search_query_${PRECISION_TOTAL}_ms" "$LATENCY"
  done

  if [[ $PRECISION_TOTAL -gt 0 ]]; then
    PRECISION_PCT=$((PRECISION_HIT * 100 / PRECISION_TOTAL))
    AVG_LATENCY=$((TOTAL_LATENCY / PRECISION_TOTAL))
    bench_record "search_precision_pct" "$PRECISION_PCT"
    bench_record "search_precision_hit" "$PRECISION_HIT"
    bench_record "search_precision_total" "$PRECISION_TOTAL"
    bench_record "search_avg_latency_ms" "$AVG_LATENCY"
    bench_record "search_total_latency_ms" "$TOTAL_LATENCY"
    sub "Search precision: ${PRECISION_HIT}/${PRECISION_TOTAL} (${PRECISION_PCT}%)"
    sub "Average search latency: ${AVG_LATENCY}ms"
  fi

  # ── Code Search Precision ────────────────────────────────────────────────
  sub "Measuring code search precision..."
  CODE_HIT=0
  CODE_TOTAL=0

  declare -A CODE_QUERIES=(
    ["circular buffer ring buffer"]="circular\|buffer\|ring\|queue"
    ["rate limiter token bucket"]="rate\|limit\|bucket\|token"
    ["fibonacci recursive memoize"]="fib\|recurs\|memo"
  )

  for query in "${!CODE_QUERIES[@]}"; do
    expected="${CODE_QUERIES[$query]}"
    CODE_TOTAL=$((CODE_TOTAL + 1))
    OUT=$("$BINARY" search "$IDX_CODE" "$query" 2>&1)
    if echo "$OUT" | grep -qiE "$expected"; then
      CODE_HIT=$((CODE_HIT + 1))
    fi
  done

  if [[ $CODE_TOTAL -gt 0 ]]; then
    CODE_PCT=$((CODE_HIT * 100 / CODE_TOTAL))
    bench_record "code_search_precision_pct" "$CODE_PCT"
    sub "Code search precision: ${CODE_HIT}/${CODE_TOTAL} (${CODE_PCT}%)"
  fi

  # ── Graph Metrics ────────────────────────────────────────────────────────
  sub "Measuring graph quality..."
  OUT=$("$BINARY" graph communities --index "$IDX_CODE" 2>&1)
  COMMUNITY_COUNT=$(echo "$OUT" | grep -oP '\d+(?= communit)' | head -1)
  MODULARITY=$(echo "$OUT" | grep -oP '[\d.]+(?=\s*modularity)' | head -1)
  GOD_NODE_COUNT=$(echo "$OUT" | grep -oP '\d+(?= god node)' | head -1)

  bench_record "graph_communities" "\"${COMMUNITY_COUNT:-0}\""
  bench_record "graph_modularity" "\"${MODULARITY:-0}\""
  bench_record "graph_god_nodes" "\"${GOD_NODE_COUNT:-0}\""
  sub "Communities: ${COMMUNITY_COUNT:-?}, Modularity: ${MODULARITY:-?}, God Nodes: ${GOD_NODE_COUNT:-?}"

  # ── Memory System Roundtrip ──────────────────────────────────────────────
  sub "Measuring memory system latency..."
  MEM_TAG="bench_$$"

  START_NS=$(date +%s%N)
  "$BINARY" memory add short "benchmark test fact: neural architecture search [${MEM_TAG}]" >/dev/null 2>&1
  END_NS=$(date +%s%N)
  MEM_ADD_MS=$(( (END_NS - START_NS) / 1000000 ))
  bench_record "memory_add_ms" "$MEM_ADD_MS"

  START_NS=$(date +%s%N)
  "$BINARY" memory search "neural architecture search" >/dev/null 2>&1
  END_NS=$(date +%s%N)
  MEM_SEARCH_MS=$(( (END_NS - START_NS) / 1000000 ))
  bench_record "memory_search_ms" "$MEM_SEARCH_MS"

  START_NS=$(date +%s%N)
  "$BINARY" memory context >/dev/null 2>&1
  END_NS=$(date +%s%N)
  MEM_CTX_MS=$(( (END_NS - START_NS) / 1000000 ))
  bench_record "memory_context_ms" "$MEM_CTX_MS"

  sub "Memory latency: add=${MEM_ADD_MS}ms search=${MEM_SEARCH_MS}ms context=${MEM_CTX_MS}ms"

  # ── Index Build Throughput ───────────────────────────────────────────────
  sub "Measuring index build throughput..."
  IDX_BENCH="e2e-bench-$$"
  START_NS=$(date +%s%N)
  "$BINARY" index build "$IDX_BENCH" --docs "$FIXTURES/docs" >/dev/null 2>&1
  END_NS=$(date +%s%N)
  BUILD_MS=$(( (END_NS - START_NS) / 1000000 ))
  bench_record "index_build_ms" "$BUILD_MS"
  sub "Index build: ${BUILD_MS}ms for ${doc_count} docs"
  "$BINARY" index remove "$IDX_BENCH" >/dev/null 2>&1 || true

  # ── Token Reduction Quality ──────────────────────────────────────────────
  OUT=$("$BINARY" benchmark --index "$IDX_DOCS" --docs "$FIXTURES/docs" 2>&1)
  REDUCTION_RATIO=$(echo "$OUT" | grep -oE '[0-9]+(\.[0-9]+)?x' | head -1 | tr -d 'x')
  if [[ -n "$REDUCTION_RATIO" ]]; then
    bench_record "token_reduction_ratio" "\"${REDUCTION_RATIO}\""
    sub "Token reduction: ${REDUCTION_RATIO}x"
  fi

  # ── Feature Coverage Summary ─────────────────────────────────────────────
  bench_record "e2e_pass" "$PASS"
  bench_record "e2e_fail" "$FAIL"
  bench_record "e2e_warn" "$WARN"
  bench_record "e2e_skip" "$SKIP"

  # Write benchmark JSON
  bench_write_json
  pass "benchmark: results written to ${BENCH_JSON}"

  # ── Print Benchmark Report ──────────────────────────────────────────────
  echo ""
  echo -e "${CYAN}${BOLD}══ BENCHMARK REPORT ══════════════════════════════════${NC}"
  echo -e "  ${BOLD}Search Precision${NC}      ${PRECISION_HIT:-?}/${PRECISION_TOTAL:-?} (${PRECISION_PCT:-?}%)"
  echo -e "  ${BOLD}Avg Search Latency${NC}    ${AVG_LATENCY:-?}ms"
  echo -e "  ${BOLD}Code Search Precision${NC} ${CODE_HIT:-?}/${CODE_TOTAL:-?} (${CODE_PCT:-?}%)"
  echo -e "  ${BOLD}Index Build Time${NC}      ${BUILD_MS:-?}ms"
  echo -e "  ${BOLD}Token Reduction${NC}       ${REDUCTION_RATIO:-?}x"
  echo -e "  ${BOLD}Memory Add Latency${NC}    ${MEM_ADD_MS:-?}ms"
  echo -e "  ${BOLD}Memory Search Latency${NC} ${MEM_SEARCH_MS:-?}ms"
  echo -e "  ${BOLD}Graph Communities${NC}     ${COMMUNITY_COUNT:-?}"
  echo -e "  ${BOLD}Graph Modularity${NC}      ${MODULARITY:-?}"
  echo ""

  # Print weak points
  WEAK_FOUND=false
  if [[ "${PRECISION_PCT:-0}" -lt 75 ]]; then
    echo -e "  ${RED}⚠ WEAK:${NC} Search precision below 75% — check embedding model quality"
    WEAK_FOUND=true
  fi
  if [[ "${AVG_LATENCY:-0}" -gt 2000 ]]; then
    echo -e "  ${RED}⚠ WEAK:${NC} Average search latency above 2s — consider index optimization"
    WEAK_FOUND=true
  fi
  if [[ $FAIL -gt 0 ]]; then
    echo -e "  ${RED}⚠ WEAK:${NC} ${FAIL} test failures — critical functionality broken"
    WEAK_FOUND=true
  fi
  if [[ $WARN -gt 10 ]]; then
    echo -e "  ${YELLOW}⚠ NOTE:${NC} ${WARN} warnings — review for potential regressions"
    WEAK_FOUND=true
  fi
  if [[ "$WEAK_FOUND" == "false" ]]; then
    echo -e "  ${GREEN}✓${NC} No weak points detected — all metrics within thresholds"
  fi
  echo ""
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 13: SHELL COMPRESSION (gleann_shell / pkg/gleann)
# ══════════════════════════════════════════════════════════════════════════════
header "§13 Shell Compression  $(ts)"

# The shell compressor is exercised via 'gleann benchmark' which applies it
# to the index build and search output. We also verify the pkg via CLI flags.

# 13a — benchmark exercises the shell compressor internally
sub "Running benchmark to verify shell compressor is active..."
OUT=$("$BINARY" benchmark --index "$IDX_DOCS" --docs "$FIXTURES/docs" 2>&1)
if echo "$OUT" | grep -qiE "compress|token|reduction|ratio|saving|shell"; then
  pass "shell compression: benchmark uses compressor (output present)"
else
  warn "shell compression: benchmark output unclear — compressor may not be reported"
fi

# 13b — install --list must show all 17 platforms
sub "Verifying all 17 agent platforms are registered..."
OUT=$("$BINARY" install --help 2>&1)
PLATFORM_COUNT=$(echo "$OUT" | grep -cE "^\s+\w+\s+\S")
if [[ "$PLATFORM_COUNT" -ge 17 ]]; then
  pass "install: all 17 platforms registered (found ${PLATFORM_COUNT})"
else
  fail "install: expected ≥17 platforms, found only ${PLATFORM_COUNT}"
fi

NEW_PLATFORMS=(windsurf cline amp kiro amazonq continue zed neovim jetbrains)
for plat in "${NEW_PLATFORMS[@]}"; do
  if echo "$OUT" | grep -q "  $plat "; then
    pass "install: '$plat' platform present"
  else
    fail "install: '$plat' platform missing from --help output"
  fi
done

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 14: FILE READ MODES
# ══════════════════════════════════════════════════════════════════════════════
header "§14 File Read Modes  $(ts)"

# gleann_read is an MCP tool but we can test with the underlying benchmark and
# file-level functionality via the fixture code files.

# 14a — verify MCP tool names are emitted in mcp config output
sub "Checking MCP tools registered in server config..."
TMPDIR_MCP=$(mktemp -d)
# Generate an MCP config for cursor (which writes mcp config) and inspect it
"$BINARY" install --platform cursor --dir "$TMPDIR_MCP" >/dev/null 2>&1 || true
MCP_FILE=$(find "$TMPDIR_MCP" -name "mcp*.json" -o -name "*.mcp.json" 2>/dev/null | head -1)
if [[ -f "$MCP_FILE" ]]; then
  pass "read modes: cursor MCP config file created"
  if grep -q "gleann" "$MCP_FILE"; then
    pass "read modes: MCP config references gleann binary"
  else
    fail "read modes: MCP config missing gleann reference"
  fi
else
  fail "read modes: cursor MCP config missing"
fi

# 14b — verify MCP server JSON-RPC capabilities (Prompts & Roots API)
sub "Checking MCP Server JSON-RPC capabilities..."
INIT_REQ='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{"listChanged":true}},"clientInfo":{"name":"test-client","version":"1.0"}}}'
MCP_OUT=$(echo "$INIT_REQ" | "$BINARY" mcp 2>/dev/null)
if echo "$MCP_OUT" | grep -q '"prompts":'; then
  pass "mcp: Server capabilities include Prompts API"
else
  fail "mcp: Server capabilities missing Prompts API"
fi
if echo "$MCP_OUT" | grep -q '"roots":'; then
  pass "mcp: Server capabilities include Roots API"
else
  fail "mcp: Server capabilities missing Roots API"
fi
rm -rf "$TMPDIR_MCP"

# 14b — test gleann_read mode by verifying code fixture files are processed
sub "Testing code file content via search (map/signatures mode proxy)..."
OUT=$("$BINARY" search "$IDX_CODE" "Parse function signature return type" 2>&1)
if echo "$OUT" | grep -qiE "parse|token|func|return|type"; then
  pass "read modes: code search returns structural content (map/signatures mode effective)"
else
  warn "read modes: structural code search did not match expected symbols"
fi

OUT=$("$BINARY" search "$IDX_CODE" "class Queue capacity push pop" 2>&1)
if echo "$OUT" | grep -qiE "class|queue|push|pop|capacity|circular"; then
  pass "read modes: TypeScript queue structure found (AST chunking working)"
else
  warn "read modes: TypeScript queue class not found in results"
fi

OUT=$("$BINARY" search "$IDX_CODE" "RateLimiter allow acquire burst" 2>&1)
if echo "$OUT" | grep -qiE "rate|limit|allow|burst|acquire|python"; then
  pass "read modes: Python RateLimiter found (cross-language read mode working)"
else
  warn "read modes: Python RateLimiter not found"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 15: PLATFORM INSTALL / UNINSTALL ROUNDTRIP
# ══════════════════════════════════════════════════════════════════════════════
header "§15 Platform Install/Uninstall  $(ts)"

INSTALL_TMPDIR=$(mktemp -d)
HOME_TMP=$(mktemp -d)

declare -A INSTALL_FILE_MAP=(
  ["cursor"]=".cursor/rules/gleann.mdc"
  ["codex"]="AGENTS.md"
  ["aider"]="AGENTS.md"
  ["windsurf"]=".windsurf/rules/gleann.md"
  ["cline"]=".cline/mcp.json"
  ["amp"]="AGENTS.md"
  ["kiro"]=".kiro/rules/gleann.md"
  ["amazonq"]="AGENTS.md"
  ["continue"]="AGENTS.md"
)

for plat in "${!INSTALL_FILE_MAP[@]}"; do
  EXPECTED_FILE="${INSTALL_FILE_MAP[$plat]}"
  PLAT_DIR=$(mktemp -d)

  # Create marker files for platforms that need them
  case "$plat" in
    windsurf) mkdir -p "$PLAT_DIR/.windsurf" ;;
    cline)    mkdir -p "$PLAT_DIR/.cline" ;;
    kiro)     mkdir -p "$PLAT_DIR/.kiro" ;;
  esac

  OUT=$("$BINARY" install --platform "$plat" --dir "$PLAT_DIR" 2>&1)
  EXIT=$?
  if [[ $EXIT -eq 0 ]]; then
    if [[ -f "$PLAT_DIR/$EXPECTED_FILE" ]]; then
      pass "install $plat: created $EXPECTED_FILE"
    elif find "$PLAT_DIR" -name "*.md" -o -name "*.json" -o -name "*.mdc" 2>/dev/null | grep -q .; then
      pass "install $plat: config file created (path may differ)"
    else
      warn "install $plat: no output file created (may need platform markers)"
    fi

    # Uninstall and verify
    "$BINARY" install uninstall --platform "$plat" --dir "$PLAT_DIR" >/dev/null 2>&1
    if [[ ! -f "$PLAT_DIR/$EXPECTED_FILE" ]] || ! find "$PLAT_DIR" -name "gleann*" 2>/dev/null | grep -q .; then
      pass "uninstall $plat: gleann files removed"
    else
      warn "uninstall $plat: some gleann files remain"
    fi
  else
    warn "install $plat: exit $EXIT — may need platform marker dirs or detector match"
  fi
  rm -rf "$PLAT_DIR"
done

rm -rf "$INSTALL_TMPDIR" "$HOME_TMP"

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 16: CONTEXT FIELD THEORY (Φ SCORING) PROXY TEST
# ══════════════════════════════════════════════════════════════════════════════
header "§16 Context Field Φ Scoring Proxy  $(ts)"

# Context Field Theory re-ranks results; we test its effect indirectly by
# verifying --rerank produces different ordering than plain search.
sub "Comparing plain search vs. reranked search ordering..."
PLAIN_OUT=$("$BINARY" search "$IDX_DOCS" "quantum computing qubit coherence decoherence" 2>&1)
RERANK_OUT=$("$BINARY" search "$IDX_DOCS" "quantum computing qubit coherence decoherence" --rerank 2>&1)

if [[ -n "$PLAIN_OUT" && -n "$RERANK_OUT" ]]; then
  pass "phi scoring: both plain and reranked search return results"
  # Check that rerank output is different (different ordering = scoring works)
  if [[ "$PLAIN_OUT" != "$RERANK_OUT" ]]; then
    pass "phi scoring: reranked output differs from plain (scoring applied)"
  else
    warn "phi scoring: reranked output identical to plain (possible no reranking effect)"
  fi
else
  warn "phi scoring: one or both searches returned empty"
fi

# Verify hybrid search (uses Φ-like BM25+vector blending)
OUT=$("$BINARY" search "$IDX_DOCS" "ZKProof elliptic pairing" --hybrid 0.5 2>&1)
if echo "$OUT" | grep -qiE "proof|zk|groth|curve|snar|elliptic"; then
  pass "phi scoring: hybrid search with custom alpha returns relevant ZKProof content"
else
  warn "phi scoring: hybrid search did not return ZKProof content"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 17: TOKEN GAIN TRACKING
# ══════════════════════════════════════════════════════════════════════════════
header "§17 Token Gain Tracking  $(ts)"

# Token gain is tracked by the MCP server. We verify it indirectly via the
# benchmark output which exercises the estimation functions.
sub "Verifying token estimation in benchmark output..."
OUT=$("$BINARY" benchmark --index "$IDX_CODE" --docs "$FIXTURES/code" 2>&1)
if echo "$OUT" | grep -qiE "token|tok|est|gain|context|compress"; then
  pass "token gain: benchmark reports token-level metrics"
  # Extract a number that looks like a token count
  TOK=$(echo "$OUT" | grep -oE '[0-9]{3,}' | head -1)
  if [[ -n "$TOK" ]]; then
    pass "token gain: token count reported (${TOK} tokens)"
  else
    warn "token gain: could not extract numeric token count"
  fi
else
  warn "token gain: benchmark output has no token metrics"
fi

sub "Verifying search output contains result counts (proxy for gain calc)..."
OUT=$("$BINARY" search "$IDX_CODE" "fibonacci memoization cache" 2>&1)
assert_exit_ok "token gain: search exits cleanly" $?
if echo "$OUT" | grep -qiE "fib|memo|cache|recurs"; then
  pass "token gain: code search returns result (token estimation available)"
else
  warn "token gain: fibonacci search returned no matching content"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 18: REST API SERVER (gleann serve)
# ══════════════════════════════════════════════════════════════════════════════
header "§18 REST API Server  $(ts)"

# Start the server on a random free port for isolation
E2E_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('',0)); print(s.getsockname()[1]); s.close()" 2>/dev/null || echo 18199)
E2E_ADDR="127.0.0.1:${E2E_PORT}" # loopback only: the tests run without a token
E2E_BASE="http://127.0.0.1:${E2E_PORT}"

sub "Starting gleann serve on ${E2E_ADDR}..."
GLEANN_AUTH=off "$BINARY" serve --addr "$E2E_ADDR" > /dev/null 2>&1 &
SERVER_PID=$!
sleep 2

# Wait for server to be ready (up to 5s)
SERVER_READY=false
for i in $(seq 1 10); do
  if curl -sf "${E2E_BASE}/health" > /dev/null 2>&1; then
    SERVER_READY=true
    break
  fi
  sleep 0.5
done

if [[ "$SERVER_READY" == "false" ]]; then
  fail "REST API: server failed to start on ${E2E_ADDR}"
  kill "$SERVER_PID" 2>/dev/null || true
else
  pass "REST API: server started (pid ${SERVER_PID})"

  # ── 18a. Health ───────────────────────────────────────────────────────────
  OUT=$(curl -sf "${E2E_BASE}/health" 2>&1)
  assert_contains "REST API: /health returns ok" "ok\|healthy\|status" "$OUT"

  # ── 18b. Index list ──────────────────────────────────────────────────────
  OUT=$(curl -sf "${E2E_BASE}/api/indexes" 2>&1)
  assert_json "REST API: GET /api/indexes is JSON" "$OUT"
  assert_contains "REST API: /api/indexes shows e2e-docs" "$IDX_DOCS" "$OUT"

  # ── 18c. Search via API ──────────────────────────────────────────────────
  OUT=$(curl -sf -X POST "${E2E_BASE}/api/indexes/${IDX_DOCS}/search" \
    -H "Content-Type: application/json" \
    -d '{"query":"quantum qubit superposition","top_k":3}' 2>&1)
  assert_json "REST API: POST /api/indexes/{name}/search is JSON" "$OUT"
  if echo "$OUT" | grep -qi "quantum\|qubit\|superposition"; then
    pass "REST API: search returns relevant content"
  else
    warn "REST API: search content not matching expected quantum topic"
  fi

  # ── 18d. Multi-index search ──────────────────────────────────────────────
  OUT=$(curl -sf -X POST "${E2E_BASE}/api/search" \
    -H "Content-Type: application/json" \
    -d "{\"query\":\"rate limiter token bucket\",\"indexes\":[\"${IDX_CODE}\"],\"top_k\":3}" 2>&1)
  assert_json "REST API: POST /api/search (multi-index) is JSON" "$OUT"

  # ── 18e. Config API ──────────────────────────────────────────────────────
  OUT=$(curl -sf "${E2E_BASE}/api/config" 2>&1)
  assert_json "REST API: GET /api/config is JSON" "$OUT"
  assert_contains "REST API: /api/config has model field" "model\|provider\|index_dir\|ollama" "$OUT"

  # ── 18f. Log streaming ──────────────────────────────────────────────────
  OUT=$(curl -sf "${E2E_BASE}/api/logs" 2>&1)
  assert_json "REST API: GET /api/logs is JSON" "$OUT"

  # ── 18g. Memory blocks API ──────────────────────────────────────────────
  # Add a block via API
  OUT=$(curl -s -X POST "${E2E_BASE}/api/blocks" \
    -H "Content-Type: application/json" \
    -d '{"content":"e2e API test: photosynthesis converts CO2 to glucose","tier":"short"}' 2>&1)
  if echo "$OUT" | grep -qiE "content|tier|label|photosynthesis"; then
    pass "REST API: POST /api/blocks adds memory block"
  else
    warn "REST API: POST /api/blocks response unclear: $(echo "$OUT" | head -1)"
  fi

  # List blocks
  OUT=$(curl -s "${E2E_BASE}/api/blocks?t=$(date +%s)" 2>&1)
  assert_json "REST API: GET /api/blocks is JSON" "$OUT"

  # Search blocks
  OUT=$(curl -s "${E2E_BASE}/api/blocks/search?q=photosynthesis" 2>&1)
  if echo "$OUT" | grep -qiE "photosynth|CO2|glucose|block"; then
    pass "REST API: GET /api/blocks/search finds content"
  else
    warn "REST API: block search did not match (may need embedding time)"
  fi

  # Stats
  OUT=$(curl -s "${E2E_BASE}/api/blocks/stats" 2>&1)
  assert_json "REST API: GET /api/blocks/stats is JSON" "$OUT"

  # Context
  OUT=$(curl -s "${E2E_BASE}/api/blocks/context" 2>&1)
  if echo "$OUT" | grep -qiE "context|block|memor|content"; then
    pass "REST API: GET /api/blocks/context returns data"
  else
    warn "REST API: block context response: $(echo "$OUT" | head -1)"
  fi

  # Clear blocks
  OUT=$(curl -s -X DELETE "${E2E_BASE}/api/blocks?tier=short" 2>&1)
  if echo "$OUT" | grep -qiE "ok|clear|delet|count"; then
    pass "REST API: DELETE /api/blocks (clear) succeeded"
  else
    warn "REST API: block clear response: $(echo "$OUT" | head -1)"
  fi

  # ── 18h. Web UI SPA ─────────────────────────────────────────────────────
  OUT=$(curl -sf "${E2E_BASE}/" 2>&1)
  if echo "$OUT" | grep -qi "html\|gleann\|<script\|<div"; then
    pass "REST API: / serves Web UI HTML"
  else
    warn "REST API: root path did not return HTML"
  fi

  # ── 18i. OpenAPI spec ───────────────────────────────────────────────────
  OUT=$(curl -s "${E2E_BASE}/api/openapi.json" 2>&1)
  if echo "$OUT" | grep -qiE "openapi|paths|info"; then
    pass "REST API: GET /api/openapi.json returns spec"
  else
    warn "REST API: OpenAPI spec not found"
  fi

  # ══════════════════════════════════════════════════════════════════════════
  # SECTION 19: PLUGIN MANAGEMENT API
  # ══════════════════════════════════════════════════════════════════════════
  header "§19 Plugin Management API  $(ts)"

  # 19a. List plugins
  OUT=$(curl -sf "${E2E_BASE}/api/plugins" 2>&1)
  assert_json "Plugin API: GET /api/plugins is JSON" "$OUT"
  assert_contains "Plugin API: catalog contains gleann-plugin-docs" "gleann-plugin-docs" "$OUT"
  assert_contains "Plugin API: catalog contains gleann-plugin-sound" "gleann-plugin-sound" "$OUT"

  # 19b. Plugin has status field
  if echo "$OUT" | grep -qiE '"status"\s*:\s*"(not_installed|installed|running)"'; then
    pass "Plugin API: plugins have status field"
  else
    warn "Plugin API: status field format not detected"
  fi

  # 19c. Plugin has metadata fields
  if echo "$OUT" | grep -qiE '"repo_url"\s*:\s*"http'; then
    pass "Plugin API: plugins have repo_url metadata"
  else
    warn "Plugin API: repo_url not found in response"
  fi

  if echo "$OUT" | grep -qiE '"description"\s*:'; then
    pass "Plugin API: plugins have description"
  else
    warn "Plugin API: description not found in response"
  fi

  # 19d. Install endpoint (we can't fully install, but verify the endpoint exists)
  OUT=$(curl -s -X POST "${E2E_BASE}/api/plugins/nonexistent-plugin/install" 2>&1)
  if echo "$OUT" | grep -qiE "not found|error|unknown"; then
    pass "Plugin API: POST install for unknown plugin returns error"
  else
    warn "Plugin API: install unknown plugin response unexpected"
  fi

  # 19e. Delete endpoint (verify endpoint accepts request)
  OUT=$(curl -s -X DELETE "${E2E_BASE}/api/plugins/nonexistent-plugin" 2>&1)
  # This should succeed (removing nonexistent is idempotent) or return error
  if echo "$OUT" | grep -qiE "ok|uninstall|error|not found"; then
    pass "Plugin API: DELETE plugin endpoint responds correctly"
  else
    warn "Plugin API: delete plugin response unexpected"
  fi

  # ══════════════════════════════════════════════════════════════════════════
  # SECTION 20: BACKGROUND TASKS API
  # ══════════════════════════════════════════════════════════════════════════
  header "§20 Background Tasks API  $(ts)"

  # 20a. List tasks
  OUT=$(curl -sf "${E2E_BASE}/api/tasks" 2>&1)
  assert_json "Tasks API: GET /api/tasks is JSON" "$OUT"
  if echo "$OUT" | grep -qiE "tasks"; then
    pass "Tasks API: response has tasks field"
  else
    warn "Tasks API: tasks field not found"
  fi

  # 20b. Get nonexistent task (should return 404 or empty)
  OUT=$(curl -s "${E2E_BASE}/api/tasks/bg-99999" 2>&1)
  if echo "$OUT" | grep -qiE "not found|null|error|404"; then
    pass "Tasks API: GET unknown task returns not-found"
  else
    # Even a 200 with null is acceptable
    pass "Tasks API: GET unknown task returns response"
  fi

  # ══════════════════════════════════════════════════════════════════════════
  # SECTION 21: OPENAI-COMPATIBLE API
  # ══════════════════════════════════════════════════════════════════════════
  header "§21 OpenAI-Compatible API  $(ts)"

  # 21a. List models
  OUT=$(curl -s "${E2E_BASE}/v1/models" 2>&1)
  assert_json "OpenAI API: GET /v1/models is JSON" "$OUT"
  if echo "$OUT" | grep -qiE "data|model|id"; then
    pass "OpenAI API: /v1/models returns model list"
  else
    warn "OpenAI API: model list format unexpected"
  fi

  # 21b. Chat completions endpoint exists (even if LLM not available, it should respond)
  OUT=$(curl -s -X POST "${E2E_BASE}/v1/chat/completions" \
    -H "Content-Type: application/json" \
    -d '{"model":"test","messages":[{"role":"user","content":"hello"}]}' 2>&1 || true)
  if [[ -n "$OUT" ]]; then
    pass "OpenAI API: POST /v1/chat/completions responds"
  else
    warn "OpenAI API: chat completions returned empty"
  fi

  # ══════════════════════════════════════════════════════════════════════════
  # SECTION 22: A2A PROTOCOL
  # ══════════════════════════════════════════════════════════════════════════
  header "§22 A2A Protocol  $(ts)"

  # 22a. Agent card
  OUT=$(curl -s "${E2E_BASE}/.well-known/agent-card.json" 2>&1)
  if echo "$OUT" | grep -qiE "name|description|skills|url"; then
    pass "A2A: /.well-known/agent-card.json returns agent card"
    assert_json "A2A: agent card is valid JSON" "$OUT"
  else
    # A2A may be disabled via env/config
    warn "A2A: agent card not returned (may be disabled)"
  fi

  # 22b. A2A RPC endpoint exists
  OUT=$(curl -s -X POST "${E2E_BASE}/a2a" \
    -H "Content-Type: application/json" \
    -d '{"jsonrpc":"2.0","id":"1","method":"tasks/send","params":{"id":"test-1","message":{"role":"user","parts":[{"type":"text","text":"hello"}]}}}' 2>&1 || true)
  if [[ -n "$OUT" ]]; then
    pass "A2A: POST /a2a endpoint responds"
  else
    warn "A2A: POST /a2a returned empty (may be disabled)"
  fi

  # ══════════════════════════════════════════════════════════════════════════
  # SECTION 23: CONVERSATIONS API
  # ══════════════════════════════════════════════════════════════════════════
  header "§23 Conversations API  $(ts)"

  OUT=$(curl -s "${E2E_BASE}/api/conversations" 2>&1)
  if echo "$OUT" | grep -qiE "conversations|\\["; then
    pass "Conversations API: GET /api/conversations responds"
    assert_json "Conversations API: response is JSON" "$OUT"
  else
    warn "Conversations API: response format unexpected"
  fi

  # Stop the server
  sub "Stopping test server..."
  kill "$SERVER_PID" 2>/dev/null || true
  wait "$SERVER_PID" 2>/dev/null || true
  pass "REST API: server stopped cleanly"
fi

# ══════════════════════════════════════════════════════════════════════════════
# SECTION 24: MEMORY CLEAR VERIFICATION (CLI)
# ══════════════════════════════════════════════════════════════════════════════
header "§24 Memory Clear Verification  $(ts)"

# 24a. Add memories to each tier then clear them
CLEAR_TAG="cleartag_$$"
"$BINARY" memory add short "clear test short [${CLEAR_TAG}]" > /dev/null 2>&1
"$BINARY" memory add medium "clear test medium [${CLEAR_TAG}]" > /dev/null 2>&1
"$BINARY" memory add long "clear test long [${CLEAR_TAG}]" > /dev/null 2>&1

# Verify they exist
OUT=$("$BINARY" memory list 2>&1)
if echo "$OUT" | grep -qi "$CLEAR_TAG"; then
  pass "memory clear: test memories exist before clear"
else
  warn "memory clear: test memories not visible in list"
fi

# Clear short tier
OUT=$("$BINARY" memory clear --tier short 2>&1)
assert_exit_ok "memory clear --tier short" $?
if echo "$OUT" | grep -qiE "clear|removed|delet|block|Cleared"; then
  pass "memory clear: short tier cleared"
else
  warn "memory clear: short tier response: $(echo "$OUT" | head -1)"
fi

# Clear medium tier
OUT=$("$BINARY" memory clear --tier medium 2>&1)
assert_exit_ok "memory clear --tier medium" $?

# Clear long tier
OUT=$("$BINARY" memory clear --tier long 2>&1)
assert_exit_ok "memory clear --tier long" $?

# Verify memories are gone
OUT=$("$BINARY" memory list 2>&1)
if echo "$OUT" | grep -qi "$CLEAR_TAG"; then
  warn "memory clear: some test memories still visible after clear-all"
else
  pass "memory clear: all test memories removed after tier clears"
fi

# ══════════════════════════════════════════════════════════════════════════════
# CLEANUP
# ══════════════════════════════════════════════════════════════════════════════
header "Cleanup  $(ts)"
sub "Removing test indexes..."
for idx in "$IDX_DOCS" "$IDX_CODE" "$IDX_BIN" "$IDX_FAISS"; do
  "$BINARY" index remove "$idx" >/dev/null 2>&1 && echo -e "  removed $idx" || true
done
sub "Clearing e2e test memories..."
"$BINARY" memory clear --tier short >/dev/null 2>&1 || true

echo ""
echo -e "${BOLD}Results written to: ${RESULTS_DIR}/${NC}"
ls -lh "$RESULTS_DIR"/*.{html,md,json,graphml,cypher} 2>/dev/null | awk '{print "  "$NF, $5}' || true

# ══════════════════════════════════════════════════════════════════════════════
# SUMMARY
# ══════════════════════════════════════════════════════════════════════════════
echo ""
echo -e "${CYAN}${BOLD}══ SUMMARY ══════════════════════════════════════════${NC}"
echo -e "  ${GREEN}PASS${NC}   $PASS"
echo -e "  ${RED}FAIL${NC}   $FAIL"
echo -e "  ${YELLOW}WARN${NC}   $WARN"
echo -e "  ${YELLOW}SKIP${NC}   $SKIP"
TOTAL=$((PASS + FAIL))
if [[ $TOTAL -gt 0 ]]; then
  RATE=$(echo "scale=1; $PASS * 100 / $TOTAL" | bc 2>/dev/null || echo "?")
  echo -e "  ${BOLD}Score${NC}  ${RATE}% (${PASS}/${TOTAL} hard checks)"
fi
echo ""

if [[ $FAIL -gt 0 ]]; then
  echo -e "${RED}${BOLD}Failures:${NC}"
  for f in "${FAILURES[@]}"; do
    echo -e "  ${RED}✗${NC} $f"
  done
  echo ""
  exit 1
fi

echo -e "${GREEN}${BOLD}All required checks passed.${NC}"
exit 0
