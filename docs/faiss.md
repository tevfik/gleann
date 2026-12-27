# FAISS Backend (Optional)

gleann includes an optional FAISS backend via CGo. The FAISS backend uses the same `BackendFactory` interface — select it with `--backend faiss` or `"backend": "faiss"` in `config.json`. `faiss-hybrid` builds the index with FAISS and searches it with the pure-Go HNSW code.

The pure-Go backends use SIMD themselves and are about as fast (see [the comparison](#faiss-vs-pure-go-performance)), so most installations do not need FAISS. It is worth it for its other index types (`ivf_flat`, `ivf_pq`, `ivf_sq8`, `hnsw_pq`, `hnsw_sq8`).

## Quick local build

`make full` looks for FAISS in `deps/faiss_install` (not tracked in git). One script builds it there, static, with the C API:

```bash
sudo apt-get install cmake g++ libopenblas-dev   # Debian/Ubuntu; GCC brings its own OpenMP
scripts/build-faiss.sh        # FAISS v1.13.2 -> deps/faiss_install
make full
```

Without root, take OpenBLAS from its packages without installing them:

```bash
mkdir -p deps/deb && (cd deps/deb && apt-get download libopenblas0-pthread libopenblas-pthread-dev libgfortran5 \
  && for f in *.deb; do dpkg-deb -x "$f" root; done)
export OPENBLAS=$PWD/deps/deb/root/usr/lib/x86_64-linux-gnu
export CMAKE_LIBRARY_PATH=$OPENBLAS/openblas-pthread LIBRARY_PATH=$OPENBLAS/openblas-pthread
export LD_LIBRARY_PATH=$OPENBLAS/openblas-pthread:$OPENBLAS
scripts/build-faiss.sh
```

Then build and test with that FAISS:

```bash
export CGO_CFLAGS="-w -I$PWD/deps/faiss_install/include" CGO_CXXFLAGS="-w -I$PWD/deps/faiss_install/include"
export CGO_LDFLAGS="-L$PWD/deps/faiss_install/lib"
go test -tags faiss ./pkg/backends/faiss/
```

To use another location, pass it to the script and set `FAISS_LIB_DIR` and `FAISS_INC_DIR` for `make`.

## Prerequisites (system-wide install)

```bash
# Ubuntu/Debian
sudo apt-get install cmake g++ libopenblas-dev

# Build FAISS from source with C API
git clone --branch v1.13.2 --depth 1 https://github.com/facebookresearch/faiss.git /tmp/faiss-src
cd /tmp/faiss-src && mkdir build && cd build
cmake .. -DFAISS_ENABLE_C_API=ON -DFAISS_ENABLE_GPU=OFF \
         -DBUILD_TESTING=OFF -DFAISS_ENABLE_PYTHON=OFF \
         -DCMAKE_BUILD_TYPE=Release
make -j$(nproc) faiss faiss_c

# Install
sudo cp -r c_api/libfaiss_c.a faiss/libfaiss.a /usr/local/lib/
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

Intel i9-13900H (20 threads), Linux, median of three runs of `TestFAISSvsPureGo` on 2026-12-27. Both backends use M=32, efSearch=128. The ratio is the time of pure Go divided by that of FAISS: above 1, FAISS is faster. It varies with CPU load and hardware; re-run the test for your machine.

| Config | Metric | FAISS (CGo) | Pure Go | Ratio |
|--------|--------|-------------|---------|---------|
| **5K×128d** | Build | 126ms | 132ms | 1.0 |
| | Search/query | 147µs | 189µs | 1.3 |
| | QPS | 6,782 | 5,299 | |
| | Recall@10 | 98.4% | 98.8% | |
| **5K×384d** | Build | 388ms | 208ms | 0.5 |
| | Search/query | 273µs | 316µs | 1.2 |
| | QPS | 3,661 | 3,167 | |
| | Recall@10 | 96.8% | 96.8% | |

## When to Use Each Backend

| | Pure Go (`hnsw`) | FAISS (`faiss`) |
|---|---|---|
| **Best for** | Nearly everything | IVF and compressed index types |
| **Dependencies** | None | libfaiss, OpenBLAS, OpenMP |
| **Cross-compile** | Yes | No (needs C toolchain) |
| **Binary size** | ~70 MB (with embedded UI, linux/amd64) | Larger (bundled FAISS, OpenBLAS and OpenMP libraries) |
| **Build speed** | Instant | Requires FAISS from source |
| **SIMD** | AVX2 (amd64), NEON (arm64), detected at run time | AVX2/SSE (auto-detected) |
| **Recall@10** | 98.8% (ef=128, 5K×128d benchmark) | Tunable via efSearch |
| **Vector removal** | On `index sync`: marked dead, removed by a later rebuild of the vector file | Same |
