# RFC 019: Linux binary portability — decoupling the glibc floor from the CI runner

Status: draft. Phase 1 (the floor guard) is implemented in v1.22.1 (commit 840a5ee on
lane `glibc-floor`, plus the same change in the two plugin repositories). Phases 2-4 need
maintainer agreement; the open questions are in section 7.

## 1. Problem & Motivation

A dynamically linked Linux binary records the newest glibc symbol versions it uses. It
runs only on hosts whose glibc is at least that new. The glibc a binary needs is decided
by the machine that LINKS it, so for us it is decided by whatever image
`runs-on: ubuntu-latest` points at that day.

Concrete failures:

- **v1.22.0.** The `gleann-full`, `eif` and `kuzu-memory-export` Linux assets were built
  on a `ubuntu-latest` that had moved to an image with glibc 2.43. The `gleann-full`
  bundle (libfaiss, libquadmath) and the sound plugin (whisper builds and `asr-helper`)
  required `GLIBC_2.43` or `GLIBC_2.38`. They did not start on Ubuntu 24.04 (glibc
  2.39) or 22.04 (2.35).
- **v1.20.0** hit the same problem on a different host.
- The pure-Go `lite` build is static (`CGO_ENABLED=0`) and was never affected. The damage
  is confined to every build that links C, C++ or Rust.

Which parts link native code (and so inherit the floor):

| Component | Native code | Linkage today |
|---|---|---|
| gleann `-tags faiss` (gleann-full) | FAISS (C++, OpenMP, BLAS), libquadmath, libstdc++, libgomp | dynamic, libs bundled in the archive |
| gleann `-tags eif` | `ext/bitllm.c` (plain C) | dynamic libc |
| gleann `-tags treesitter` | tree-sitter C parsers | dynamic libc |
| gleann `-tags native` | `ext/gleann-core-rs` (Rust) | dynamic libc |
| kuzu-memory-export | CGo (Kuzu) | dynamic libc, libstdc++ |
| sound plugin | whisper.cpp, `asr-helper`, ONNX Runtime (dlopen'ed) | dynamic |
| docs plugin | bitllm.c, anydoc | dynamic libc |

### 1.1 Phase 1 and its weakness

The short-term fix builds the Linux jobs on `ubuntu-22.04` and `ubuntu-22.04-arm` and adds
`scripts/check-glibc-floor.sh` with `GLIBC_FLOOR=2.35`. The script walks every ELF file in
a release asset, extracts the `GLIBC_x.y` versions it references, and fails the job if any
exceeds the floor. A version smoke test then runs `gleann version` from the extracted
asset.

This turns a silent regression into a failed release job, which is the main win. The
weakness is that the floor is still tied to a runner: GitHub retires runner images
(`ubuntu-22.04` is on that path), at which point we must either move the floor up or lose
the guard's headroom. The guard also says nothing about libstdc++/libgcc versions
(`GLIBCXX_*`, `CXXABI_*`) beyond what the glibc check indirectly shows.

## 2. Goals and non-goals

Goals: Linux assets whose requirements we choose, not GitHub; a clear support statement
(distro list); no silent regressions; a user on an older host gets a working download or
a clear explanation instead of `version GLIBC_2.43 not found`.

Non-goals: musl-libc as a supported host libc (Alpine users get a static asset where one
exists, see 4.3); changing the lite build; Windows and macOS (their runtimes are handled
by the OS ABI and `MACOSX_DEPLOYMENT_TARGET`, tracked separately).

## 3. Architecture — the phases

| Phase | What | Floor | Status |
|---|---|---|---|
| 1 | Floor guard + 22.04 runners | 2.35 | done, v1.22.1 |
| 2 | Release built in a pinned container we control | 2.28 | proposed |
| 3 | Fully static binaries where feasible | none | proposed |
| 4 | Installer and `gleann update` glibc detection | n/a | proposed |

### 3.1 Phase 2 — pinned build container

Build every dynamically linked Linux asset inside a container whose userland we pin by
digest, for both `linux/amd64` and `linux/arm64`. Candidates:

- `quay.io/pypa/manylinux_2_28` (AlmaLinux 8 based, glibc 2.28, gcc-toolset, maintained
  for exactly this purpose, multi-arch images including `aarch64`).
- Plain `almalinux:8` / `rockylinux:8` with the toolset installed by us (more control,
  more upkeep).

Recommendation: start from `manylinux_2_28` pinned by digest and layer our own tools on
top in `build/linux/Dockerfile`, published to the project registry so the release workflow
pulls a fixed image instead of rebuilding it.

Support target after phase 2 (glibc 2.28): Ubuntu 20.04+, Debian 11+, RHEL/Rocky/Alma 8+,
SLES 15 SP3+. Dropping the floor from 2.35 to 2.28 adds Ubuntu 20.04, Debian 11 and RHEL 8
(see question 7.2 for the cost of keeping RHEL 8).

Toolchain inside the container:

- **Compiler.** `gcc-toolset-13` (or newer available) via `scl`/`/opt/rh`. The toolset
  links libstdc++ statically-ish (it ships a `libstdc++_nonshared` helper) so newer C++
  runtime symbols do not raise the `GLIBCXX` floor. We still run the symbol check on
  `GLIBCXX_*` in addition to `GLIBC_*` (section 6).
- **cmake and ninja.** From pip or the manylinux image; the distro cmake on EL8 is too
  old for current FAISS/whisper.cpp.
- **Go.** Install the official tarball from go.dev at a pinned version and SHA256 in the
  Dockerfile (never from the distro repo). CGo uses the toolset gcc.
- **Rust** (for `-tags native`). `rustup` minimal profile pinned to a version; the target
  is the default gnu target, so the glibc floor is the container's.
- **FAISS.** Build from a pinned tag inside the container with
  `-DFAISS_ENABLE_GPU=OFF -DFAISS_ENABLE_PYTHON=OFF -DBUILD_SHARED_LIBS=OFF` where
  possible (static libfaiss.a linked into the Go binary), `-DFAISS_OPT_LEVEL=generic` or an
  AVX2 build with runtime dispatch (decision in 7.5).
- **OpenBLAS.** Build from a pinned tag in the container with `DYNAMIC_ARCH=1` so one
  binary selects kernels at run time (Haswell, SkylakeX, Zen on amd64; ARMV8/NEOVERSEN1 on
  arm64) and `USE_OPENMP=1` or `USE_THREAD=1` as decided by the benchmark (7.5). Do not
  depend on the host's libopenblas.
- **OpenMP.** `libgomp` from the toolset. Keep it bundled in the archive next to the
  binary (rpath `$ORIGIN`) as today; its own glibc requirement is then the container's.
- **Rebuilt-once cache.** FAISS and OpenBLAS are slow to compile. The Dockerfile builds
  them into a separate `deps` stage, tagged by the hash of the version pins, so the
  release job pulls a prebuilt layer and only compiles gleann itself.

Docker on arm runners: `ubuntu-22.04-arm` (and `ubuntu-24.04-arm`) runners have Docker
installed and run native arm64 containers, so no QEMU emulation is needed; the job is
`docker run --rm -v $PWD:/src <image> /src/build/linux/build.sh`. The risks are (a)
GitHub's arm runner images, like all images, change, but now only Docker matters and
the userland is ours; (b) availability and queue time of arm runners on the free tier.
The fallback is QEMU `buildx` emulation, which is 5-15x slower and unacceptable for FAISS.
Self-hosted arm64 runners are possible but are a maintenance burden we should avoid.

The guard from phase 1 stays and is retargeted: `GLIBC_FLOOR=2.28`, plus the
`GLIBCXX_FLOOR`/`CXXABI` check.

### 3.2 Phase 3 — static Linux binaries where feasible

A static binary needs no glibc at all, so the floor stops existing for it. This is only
reasonable for components that do not need `dlopen`, OpenMP or a system BLAS.

**eif (bitllm.c, plain C).** Two realistic routes:

| | musl (Alpine container, `CGO_ENABLED=1`, `-extldflags -static`) | `zig cc -target x86_64-linux-gnu.2.28` |
|---|---|---|
| Result | fully static, libc = musl | dynamic against a glibc 2.28 symbol set (or `-static` with musl target) |
| Floor | none | 2.28 (chosen per target) |
| Size | small, +~0.5 MB | similar to glibc build |
| SIMD / math | bitllm.c brings its own kernels; compile flags unchanged, fine | same as gcc; clang backend, validate AVX2/NEON paths |
| malloc | musl malloc is slow under multi-threaded allocation; bitllm.c allocates up front, so the effect should be small, but must be benchmarked | glibc malloc |
| DNS / net | Go uses its pure-Go resolver when cgo net is not forced; with cgo on musl, `getaddrinfo` has no NSS (no `nsswitch.conf`, `search` handling differs). Build with `-tags netgo` to make behaviour explicit and identical to lite | with glibc linking, cgo resolver or netgo as today |
| CI time | needs an Alpine image per arch; fast | one install of zig; cross-compiles arm64 from amd64, so one runner can build both |
| Risk | Go + cgo + musl is well trodden; user-visible differences are DNS, locale, `iconv`, thread stack size (musl default 128 KB for C threads; Go threads are unaffected) | zig bundles its own libc headers; occasional miscompile and linker quirks with large C++; less common in Go release pipelines |

Recommendation: musl/Alpine for the `eif` asset (fully static, verified by
`ldd`/`file` and by running on a scratch container), with `-tags netgo` and a recorded
benchmark against the glibc build (embedding throughput, p50 query latency). Keep
`zig cc` as the documented fallback for components where musl misbehaves, and as the
cross-compiler for arm64 if arm runners are a bottleneck.

**sound plugin.** whisper.cpp builds static with `-DBUILD_SHARED_LIBS=OFF`; the whisper
binary and `asr-helper` can then be linked with musl or with `-static-libstdc++
-static-libgcc` against the 2.28 container. ONNX Runtime is dlopen'ed and ships as a
prebuilt shared library from Microsoft; it needs its own glibc (2.17+ for the official
x64 builds, check per release) and cannot be made static. Under a fully static host
binary, `dlopen` does not work, so the ONNX variant stays dynamic and container-built
(phase 2). Only the whisper variant becomes static. Performance of whisper under musl
(threading, `memcpy` and math from libm) must be measured; if it is worse than 5% on the
reference clip, keep the whisper asset dynamic on the 2.28 container.

**docs plugin.** bitllm.c and anydoc are C; the same musl/static route as eif applies.
Anything that shells out or loads a plugin at run time must be checked, since static
musl binaries cannot `dlopen`.

**Why gleann-full likely stays dynamic and container-built.** FAISS needs OpenMP
(`libgomp`) and a BLAS (OpenBLAS, `DYNAMIC_ARCH` kernel dispatch). Static linking of
libgomp into a musl binary is poorly supported (libgomp expects glibc/NPTL facilities
and its own `dlopen` of affinity plugins on some builds), OpenBLAS's runtime CPU
dispatch and threading are tuned and tested on glibc, and musl's slower malloc and
`memcpy` hurt exactly the batched matrix workloads FAISS runs. libstdc++ also keeps
the C++ ABI concerns. So gleann-full remains a dynamic asset built in the phase 2
container; its floor is 2.28 and it ships its own libfaiss, libgomp and libquadmath with
an `$ORIGIN` rpath.

Phase 3 result matrix:

| Asset | After phase 3 |
|---|---|
| lite | static (unchanged) |
| eif | static (musl) |
| gleann-full | dynamic, glibc 2.28 container |
| kuzu-memory-export | dynamic, glibc 2.28 container |
| sound, whisper | static if benchmark passes, else dynamic 2.28 |
| sound, onnx | dynamic, 2.28 container |
| docs plugin | static (musl) |

### 3.3 Phase 4 — installer and update guard

`install.sh`, `gleann update` and the plugin installers detect the host glibc before
downloading and choose a variant that will run, saying why.

Detection order (first success wins):

1. `getconf GNU_LIBC_VERSION` (prints `glibc 2.35`) or Go's `confstr(_CS_GNU_LIBC_VERSION)`
   through a tiny cgo-free helper (parse `ldd --version` in the shell installer).
2. `ldd --version | head -1` (last field is the version). On musl systems `ldd` prints
   `musl libc`; in that case glibc is reported as "none" and static assets are required.
3. Resolve `/lib*/libc.so.6` (or `/lib/x86_64-linux-gnu/libc.so.6`) and run it; it prints
   its version banner when executed.

Go side: `internal/update` gets `HostGlibc() (version string, ok bool)` with the same
three probes, behind a `runtime.GOOS == "linux"` guard and returning `ok=false` elsewhere
so Windows and macOS builds are unaffected. No cgo is needed.

Asset metadata: each Linux asset records its requirement as `glibc_min` (`2.28`, or
`static`) in the release `manifest.json` and as an extra column in the `SHA256SUMS`
sidecar, produced by the release job from the guard script's output (the highest
`GLIBC_x.y` it saw). The installer reads that field, never guessing from the file name.

Fallback order when the host is older than the asset requires:

| Requested | Host too old | Falls back to |
|---|---|---|
| gleann-full | yes | eif (static, if available), then lite |
| eif (dynamic) | yes | eif static, then lite |
| sound whisper | yes | sound onnx, then none |
| sound onnx | yes | error with the minimum glibc and distro hint |

The message is explicit: `host glibc 2.31 < 2.38 required by gleann-full; installing
eif instead (use --force to override)`. `--force` installs the requested variant
anyway. A host that is too old for every variant fails with the host version, the
required version and the list of supported distributions.

Once the pipeline exists, this guard also protects against a future mistake in the
release workflow: a mis-tagged asset still carries its true `glibc_min`.

## 4. Build Tag & Platform Impact

- **Pure Go (default, no tags).** No change. Static, `CGO_ENABLED=0`, all platforms.
- **`eif`, `treesitter`, `native`, `faiss`.** Build flags and the build environment
  change; the Go code does not, except for the `internal/update` probe (pure Go, no
  tag). Per AGENTS.md rule 3, no new CGo code is introduced, so no new `*_stub.go`
  files are needed. Static eif/musl builds are an `-ldflags`/image change, not a tag.
- **Platforms.** Only `linux/amd64` and `linux/arm64` are affected. Windows, macOS
  (`MACOSX_DEPLOYMENT_TARGET` stays as it is) and `windows/arm64` are untouched.
- **Zero Mandatory Docker (AGENTS.md rule 1.2).** Docker is used only by the RELEASE
  pipeline as a build convenience. `go build` on a developer machine works exactly as it
  does today; contributors do not need Docker, and `docs/` describes the equivalent
  bare-metal toolchain.
- **Zero Python in core.** manylinux images ship Python for pip; we use it only to
  install cmake and never in the produced binaries.
- **musl.** Used only as a static-link toolchain in the build image; gleann does not
  become musl-only and nothing at run time depends on Alpine.

## 5. Incremental & Migration Strategy

- Each phase ships alone and is reversible by switching the workflow back.
- **Phase 2** keeps the same asset names. The floor goes down (2.35 to 2.28), so every
  host that ran the previous asset still runs the new one. One release carries both the
  22.04-built and the container-built assets in a dry run (the workflow runs the new
  job with `continue-on-error: true` and compares guard output) before it becomes the
  published one.
- **Phase 3** changes the linkage of existing asset names (`eif` becomes static). Static
  binaries run wherever dynamic ones ran, so there is no host regression; the risks are
  behavioural (DNS, locale, performance) and are covered by the benchmark gate. If a
  regression is found, the old dynamic eif is published under the same name from the
  phase 2 container.
- **Phase 4** adds fields to the manifest and sidecar. Old installers ignore unknown
  fields; new installers treat a missing `glibc_min` as "unknown" and proceed with a
  warning, so installing an older release keeps working.
- Plugin repositories (sound, docs) carry the same workflow change; the shared pieces
  (`build/linux/Dockerfile`, `scripts/check-glibc-floor.sh`) live in this repository and
  are consumed by tag, not copied, once phase 2 lands.
- Rollback: the floor guard is independent and stays enabled whatever the build method.

## 6. Test & Verification Matrix

### 6.1 Guard (every release job)

| Check | How | Pass |
|---|---|---|
| glibc floor | `scripts/check-glibc-floor.sh $GLIBC_FLOOR <asset dir>` | no `GLIBC_` newer than the floor |
| C++ runtime floor | same script, `GLIBCXX_`/`CXXABI_` against `GLIBCXX_FLOOR` | none newer |
| static claim | `file`/`ldd` on static assets | "statically linked" |
| manifest | recorded `glibc_min` equals the observed maximum | equal |

### 6.2 Smoke test across distributions (CI, per asset, per architecture)

Containers run on the matching-architecture runner; the asset is mounted read-only and
the commands below run inside each image.

| Image | glibc | Expected for phase 2 asset (2.28) |
|---|---|---|
| `ubuntu:20.04` | 2.31 | runs |
| `ubuntu:22.04` | 2.35 | runs |
| `ubuntu:24.04` | 2.39 | runs |
| `debian:11` | 2.31 | runs |
| `debian:12` | 2.36 | runs |
| `rockylinux:8` | 2.28 | runs |
| `rockylinux:9` | 2.34 | runs |
| `alpine:3` | musl | static assets run; dynamic assets are expected to fail with a clear message |

Per asset (lite, eif, gleann-full, kuzu-memory-export, sound whisper and onnx, docs):

1. `gleann version` (or the plugin's `--version`) exits 0.
2. A tiny index: build an index from a fixture directory of about 20 files with the
   eif/model-free path for lite and the bundled model for eif and full, then
   `gleann search <index> "<fixture query>"` returns the expected top hit.
3. Plugins: a 3-second audio clip transcribes (sound), a small PDF/docx converts (docs).
4. The installer test: run `install.sh` in each image with a mocked manifest advertising
   `glibc_min: 2.38`; on images below it the installer must pick the fallback and print
   the reason, on 24.04 it must pick the requested variant.

### 6.3 Benchmark gate (phase 3)

Embedding throughput (passages per second), index build time and p50/p95 search latency
for eif musl-static versus eif glibc on the same host, `taskset` pinned, 3 runs each;
whisper real-time factor for whisper static versus dynamic. A static variant is
accepted only within 5% of the glibc build, otherwise it stays dynamic (same rule as in
RFC 006's benchmarks: claims are backed by recorded numbers).

### 6.4 CI cost

Estimated added CI time per release: the Dockerfile `deps` stage (FAISS, OpenBLAS) about
25-40 minutes cold, near zero when the image is cached by pin hash; the smoke matrix runs
8 images x about 6 assets x 2 architectures with short jobs (under 10 minutes in
parallel). The smoke matrix also runs on `lane/**` pushes that touch the release
workflow or the Dockerfile, not on every push.

## 7. Open questions for the maintainer

1. **Floor version.** 2.28 (manylinux_2_28, covers Ubuntu 20.04+, Debian 11+, RHEL 8+)
   or a higher floor such as 2.31 or 2.35 for less toolchain pain? Lower is friendlier
   to users; each step down costs build complexity.
2. **Dropping RHEL 8.** RHEL 8 is in extended support until 2029 but its glibc 2.28 is
   the thing forcing the oldest toolchain. If we drop it, `manylinux_2_31`-class images
   or plain `ubuntu:20.04` (2.31) work and Ubuntu 20.04 is already end of standard
   support. Do we keep it?
3. **Default Linux download.** Should `eif` (static, small, no FAISS) become the default
   Linux download and `gleann-full` an explicit opt-in, since eif runs everywhere
   and full needs the larger bundle?
4. **arm64 runner choice.** `ubuntu-22.04-arm` (retirement risk), `ubuntu-24.04-arm`
   (fine, since the container supplies the userland), or self-hosted? Our recommendation
   is `ubuntu-24.04-arm` hosting the 2.28 container.
5. **FAISS/OpenBLAS tuning.** One portable `DYNAMIC_ARCH` build (slightly slower on the
   newest CPUs, one asset) or per-ISA assets (faster, more assets to document and test)?
6. **Registry.** Where do we publish the build image: GHCR under the project org, or
   build it in each release run (slower, no extra credentials)?

## 8. Effort (rough, one maintainer, calendar not elapsed time)

| Phase | Work | Estimate |
|---|---|---|
| 1 | floor guard, 22.04 runners, plugins | done |
| 2 | Dockerfile (toolset, Go, Rust, FAISS, OpenBLAS), workflow rewrite for amd64 and arm64, guard retarget, dry-run release | 4-6 days, plus 2-3 days iterating on arm64 and FAISS flags |
| 3 | eif/docs musl static, benchmark gate, whisper static trial, GLIBCXX check | 4-5 days (eif 1.5, docs 1, whisper 2, buffer) |
| 4 | detection (shell and Go), manifest and sidecar fields, fallback logic, plugin installers, installer tests | 3-4 days |
| Smoke matrix | 8 images x assets x arch, fixtures, workflow | 2-3 days, shared across phases |

Order of work: phase 2 first (largest risk reduction), the smoke matrix with it, phase 4
next (cheap, helps users at once), phase 3 last (needs benchmarks and is optional if
phase 2 is solid).
