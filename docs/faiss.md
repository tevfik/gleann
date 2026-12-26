# FAISS Backend (Optional)

gleann includes an optional FAISS backend via CGo for significantly faster HNSW operations. The FAISS backend uses the same `BackendFactory` interface — select it with `--backend faiss` or `"backend": "faiss"` in `config.json`. `faiss-hybrid` builds the index with FAISS and searches it with the pure-Go HNSW code.

## Quick local build

`make full` looks for FAISS in `deps/faiss_install` (not tracked in git). One script builds it there, static, with the C API:

```bash
sudo apt-get install cmake g++ libopenblas-dev libomp-dev   # Debian/Ubuntu
scripts/build-faiss.sh        # FAISS v1.13.2 -> deps/faiss_install
make full
```

To use another location, pass it to the script and set `FAISS_LIB_DIR` and `FAISS_INC_DIR` for `make`.

## Prerequisites (system-wide install)

```bash
# Ubuntu/Debian
sudo apt-get install cmake g++ libopenblas-dev libomp-dev swig

# Build FAISS from source with C API
git clone --branch v1.13.2 --depth 1 https://github.com/facebookresearch/faiss.git /tmp/faiss-src
cd /tmp/faiss-src && mkdir build && cd build
cmake .. -DFAISS_ENABLE_C_API=ON -DFAISS_ENABLE_GPU=OFF \
         -DBUILD_TESTING=OFF -DFAISS_ENABLE_PYTHON=OFF \
         -DCMAKE_BUILD_TYPE=Release
make -j$(nproc) faiss faiss_c

# Install
sudo cp -r c_api/libfaiss_c.a faiss/libfaiss.a /usr/local/lib/
sudo cp -r c_api/libfaiss_c.so faiss/libfaiss.so /usr/local/lib/
sudo mkdir -p /usr/local/include/faiss/c_api/impl
sudo cp ../c_api/*.h /usr/local/include/faiss/c_api/
sudo cp ../c_api/impl/*.h /usr/local/include/faiss/c_api/impl/
```

> [!NOTE]
> **Optional Source Build Only**
> FAISS (`-tags faiss` / `make full`) is kept as an optional source-build backend and is no longer shipped as a pre-compiled GitHub Release binary. Use the standard `gleann` (pure Go) or `gleann-eif` release binaries for pre-built downloads, or build with `scripts/build-faiss.sh && make full` when you need FAISS from source.

## Building with FAISS

```bash
# Build with FAISS support
go build -tags faiss -o gleann ./cmd/gleann/

# Run tests including FAISS
go test -tags faiss ./pkg/backends/faiss/ -v

# Run FAISS vs Pure Go comparison
go test -tags faiss -run TestFAISSvsPureGo -timeout 300s ./pkg/backends/faiss/ -v

# Standard benchmarks
go test -tags faiss -bench=BenchmarkFAISS -benchmem ./pkg/backends/faiss/
```

Without `-tags faiss`, the FAISS backend is excluded and gleann builds as pure Go with zero C dependencies.

## FAISS vs Pure Go Performance

All benchmarks on Intel i9-13900H (20 threads), Linux, single run on 2026-12-18 at `main` (v1.28.0+). Both backends use M=32, efSearch=128. Speedups vary with CPU load and hardware; re-run the test for your machine.

| Config | Metric | FAISS (CGo) | Pure Go | Speedup |
|--------|--------|-------------|---------|---------|
| **1K×64d** | Build | 25ms | 120ms | **4.8x** |
| | Search/query | 110µs | 220µs | **2.0x** |
| | QPS | 9,126 | 4,555 | |
| | Recall@10 | 100% | 100% | |
| **1K×128d** | Build | 18ms | 109ms | **6.0x** |
| | Search/query | 124µs | 206µs | **1.7x** |
| | QPS | 8,091 | 4,854 | |
| | Recall@10 | 100% | 100% | |
| **5K×128d** | Build | 153ms | 1.317s | **8.6x** |
| | Search/query | 184µs | 323µs | **1.8x** |
| | QPS | 5,441 | 3,099 | |
| | Recall@10 | 98.6% | 98.8% | |
| **5K×384d** | Build | 507ms | 2.213s | **4.4x** |
| | Search/query | 293µs | 637µs | **2.2x** |
| | QPS | 3,416 | 1,570 | |
| | Recall@10 | 96.2% | 96.8% | |

## When to Use Each Backend

| | Pure Go (`hnsw`) | FAISS (`faiss`) |
|---|---|---|
| **Best for** | Simplicity, portability | Maximum throughput |
| **Dependencies** | None | libfaiss, OpenBLAS, libomp |
| **Cross-compile** | Yes | No (needs C toolchain) |
| **Binary size** | ~70 MB (with embedded UI, linux/amd64) | Larger (bundled FAISS, OpenBLAS and OpenMP libraries) |
| **Build speed** | Instant | Requires FAISS from source |
| **SIMD** | AVX2 (amd64), NEON (arm64), detected at run time | AVX2/SSE (auto-detected) |
| **Recall@10** | 98.8% (ef=128, 5K×128d benchmark) | Tunable via efSearch |
| **Vector removal** | On `index sync`: marked dead, removed by a later rebuild of the vector file | Same |
