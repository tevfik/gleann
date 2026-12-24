#!/bin/sh
# gleann installer — Linux, macOS, Windows (Git Bash / WSL)
#
# Usage:
#   curl -sSfL https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | sh
#   wget -qO- https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | sh
#
# Options (via environment variables):
#   GLEANN_VERSION=v1.2.3   Install a specific version (default: latest)
#   GLEANN_INSTALL_DIR=...  Install directory (default: ~/.local/bin)
#   GLEANN_VARIANT=...      Which build to install:
#                             lite (default)  pure Go, no native code (works with instant BM25 + AST graph or external Ollama/OpenAI)
#                             bitllm          + bitllm.c local in-process embeddings & reranking (alias: eif)
#                           bitllm exists for linux-amd64, linux-arm64, darwin-arm64.
#                           Prebuilt `full` (FAISS) archives are no longer published; build from source with `make full`.
#   GLEANN_BITLLM=1         Same as GLEANN_VARIANT=bitllm
#   GLEANN_EIF=1            Backward-compatible alias for GLEANN_VARIANT=bitllm
#
#   e.g. curl -sSfL .../install.sh | GLEANN_VARIANT=bitllm sh
#
set -e

REPO="${GLEANN_REPO:-tevfik/gleann}"
GITHUB_API="${GLEANN_GITHUB_API:-https://api.github.com}"
GITHUB_RELEASES="${GLEANN_RELEASES_URL:-https://github.com/${REPO}/releases}"

# ── Helpers ──────────────────────────────────────────────────────────────────

log()   { printf "  \033[1;32m✓\033[0m %s\n" "$1"; }
warn()  { printf "  \033[1;33m⚠\033[0m %s\n" "$1"; }
# To stderr: fail is also called inside $(...), where stdout is not shown.
fail()  { printf "  \033[1;31m✗\033[0m %b\n" "$1" >&2; exit 1; }
info()  { printf "  \033[1;34mℹ\033[0m %s\n" "$1"; }

# ── Detect platform ─────────────────────────────────────────────────────────

detect_os() {
    case "$(uname -s)" in
        Linux*)   echo "linux"   ;;
        Darwin*)  echo "darwin"  ;;
        MINGW*|MSYS*|CYGWIN*) echo "windows" ;;
        *)        fail "Unsupported OS: $(uname -s). Supported: Linux, macOS, Windows (via WSL/Git Bash)" ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64)   echo "amd64"  ;;
        aarch64|arm64)  echo "arm64"  ;;
        armv7*)         fail "Unsupported architecture: armv7. Supported: amd64, arm64" ;;
        *)              fail "Unsupported architecture: $(uname -m). Supported: amd64, arm64" ;;
    esac
}

# ── Resolve version ─────────────────────────────────────────────────────────

resolve_version() {
    if [ -n "${GLEANN_VERSION}" ]; then
        echo "${GLEANN_VERSION}"
        return
    fi

    # Try GitHub API for latest release tag.
    if command -v curl > /dev/null 2>&1; then
        tag=$(curl -sSf "${GITHUB_API}/repos/${REPO}/releases/latest" 2>/dev/null | grep '"tag_name"' | head -1 | sed 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/')
    elif command -v wget > /dev/null 2>&1; then
        tag=$(wget -qO- "${GITHUB_API}/repos/${REPO}/releases/latest" 2>/dev/null | grep '"tag_name"' | head -1 | sed 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/')
    fi

    if [ -z "${tag}" ]; then
        fail "Cannot determine latest version. Set GLEANN_VERSION=vX.Y.Z and retry."
    fi

    echo "${tag}"
}

# ── Download helper ──────────────────────────────────────────────────────────

download() {
    url="$1"
    dest="$2"
    if command -v curl > /dev/null 2>&1; then
        curl -sSfL -o "${dest}" "${url}" || fail "Download failed: ${url}${DOWNLOAD_HINT:-}"
    elif command -v wget > /dev/null 2>&1; then
        wget -qO "${dest}" "${url}" || fail "Download failed: ${url}${DOWNLOAD_HINT:-}"
    else
        fail "Neither curl nor wget found. Install one and retry."
    fi
}

# ── Main ─────────────────────────────────────────────────────────────────────

main() {
    printf "\n\033[1mgleann installer\033[0m\n\n"

    OS=$(detect_os)
    ARCH=$(detect_arch)
    VERSION=$(resolve_version)

    log "Platform: ${OS}/${ARCH}"
    log "Version:  ${VERSION}"

    # Build variant: lite (pure Go) or bitllm (in-process bitllm.c; alias: eif).
    KIND="${GLEANN_VARIANT:-}"
    if [ -z "${KIND}" ]; then
        KIND="lite"
        [ "${GLEANN_EIF:-}" = "1" ] && KIND="bitllm"
        [ "${GLEANN_BITLLM:-}" = "1" ] && KIND="bitllm"
        [ "${GLEANN_FULL:-}" = "1" ] && KIND="full"
    fi
    case "${KIND}" in
        lite)        VARIANT="gleann" ;;
        bitllm|eif)  KIND="bitllm"; VARIANT="gleann-eif" ;;
        full)        fail "Prebuilt gleann-full (FAISS) archives are no longer published in GitHub Releases. Use GLEANN_VARIANT=bitllm for in-process bitllm.c embeddings with DiskANN/HNSW, or build FAISS from source with 'make full'." ;;
        *)           fail "Unknown GLEANN_VARIANT=${KIND}. Use lite or bitllm (alias: eif)." ;;
    esac
    if [ "${KIND}" != "lite" ]; then
        case "${OS}-${ARCH}" in
            linux-amd64|linux-arm64|darwin-arm64) ;;
            *) fail "The ${KIND} build is not published for ${OS}/${ARCH} (only linux-amd64, linux-arm64, darwin-arm64). Use GLEANN_VARIANT=lite or build from source." ;;
        esac
    fi
    case "${KIND}" in
        lite)   log "Build:    lite (pure Go; works immediately with instant BM25 + AST graph or external Ollama/OpenAI — GLEANN_VARIANT=bitllm adds local in-process embeddings)" ;;
        bitllm) log "Build:    bitllm (in-process bitllm.c local embeddings & reranking; release asset: gleann-eif)" ;;
    esac

    # Construct download URL.
    EXT=""
    if [ "${OS}" = "windows" ]; then
        EXT=".exe"
    fi
    ARCHIVE_EXT="tar.gz"
    if [ "${OS}" = "windows" ]; then
        ARCHIVE_EXT="zip"
    fi
    ASSET="${VARIANT}-${VERSION}-${OS}-${ARCH}.${ARCHIVE_EXT}"
    URL="${GITHUB_RELEASES}/download/${VERSION}/${ASSET}"

    # Install directory.
    INSTALL_DIR="${GLEANN_INSTALL_DIR:-${HOME}/.local/bin}"
    mkdir -p "${INSTALL_DIR}"

    DEST="${INSTALL_DIR}/gleann${EXT}"
    TMPDIR=$(mktemp -d)
    trap 'rm -rf "${TMPDIR}"' EXIT

    if [ "${OS}" = "darwin" ] && [ "${KIND}" = "bitllm" ]; then
        DOWNLOAD_HINT="\n    The macOS build of a new release can be added some hours after the others: retry later, or set GLEANN_VERSION to the release before."
    fi
    info "Downloading ${URL}..."
    download "${URL}" "${TMPDIR}/${ASSET}"

    # Verify checksum against SHA256SUMS published with the release.
    if [ "${GLEANN_SKIP_CHECKSUM:-}" = "1" ]; then
        warn "Skipping checksum verification (GLEANN_SKIP_CHECKSUM=1)"
    else
        CHECKSUMS_FILE="${TMPDIR}/SHA256SUMS"
        CHECKSUMS_URL="${GITHUB_RELEASES}/download/${VERSION}/SHA256SUMS"
        info "Downloading SHA256SUMS..."
        download "${CHECKSUMS_URL}" "${CHECKSUMS_FILE}"

        SHACMD=""
        if command -v sha256sum > /dev/null 2>&1; then
            SHACMD="sha256sum"
        elif command -v shasum > /dev/null 2>&1; then
            SHACMD="shasum -a 256"
        else
            fail "Neither sha256sum nor shasum found to verify checksum. Install one or set GLEANN_SKIP_CHECKSUM=1 to skip verification."
        fi

        EXPECTED_SUM=$(awk -v asset="${ASSET}" '
            $2 == asset || $2 == "*" asset || $2 == "./" asset { print $1; exit }
        ' "${CHECKSUMS_FILE}")

        if [ -z "${EXPECTED_SUM}" ]; then
            fail "Checksum for ${ASSET} not found in SHA256SUMS. Release may be incomplete or corrupt."
        fi

        ACTUAL_SUM=$(${SHACMD} "${TMPDIR}/${ASSET}" | awk '{print $1}')
        if [ -z "${ACTUAL_SUM}" ]; then
            fail "Failed to compute checksum for ${ASSET}."
        fi

        EXPECTED_LOWER=$(printf "%s" "${EXPECTED_SUM}" | tr '[:upper:]' '[:lower:]')
        ACTUAL_LOWER=$(printf "%s" "${ACTUAL_SUM}" | tr '[:upper:]' '[:lower:]')

        if [ "${EXPECTED_LOWER}" != "${ACTUAL_LOWER}" ]; then
            fail "Checksum verification failed for ${ASSET}!\n  Expected: ${EXPECTED_LOWER}\n  Got:      ${ACTUAL_LOWER}\nArchive may be corrupted or tampered with."
        fi

        log "Checksum verified (${ACTUAL_LOWER})"
    fi

    # Extract archive
    if [ "${ARCHIVE_EXT}" = "zip" ]; then
        if command -v unzip >/dev/null 2>&1; then
            unzip -q -d "${TMPDIR}/extracted" "${TMPDIR}/${ASSET}"
        else
            fail "unzip command not found. Install unzip and retry."
        fi
    else
        mkdir -p "${TMPDIR}/extracted"
        tar -xzf "${TMPDIR}/${ASSET}" -C "${TMPDIR}/extracted"
    fi

    # Find the binary (ignoring libraries)
    BINARY_FILE=""
    for f in "${TMPDIR}/extracted"/gleann*; do
        case "$f" in
            *.so|*.so.*|*.dylib|*.dll) ;;
            *)
                if [ -f "$f" ]; then
                    BINARY_FILE="$f"
                    break
                fi
                ;;
        esac
    done

    if [ -z "${BINARY_FILE}" ]; then
        fail "Could not find gleann binary in the downloaded archive."
    fi

    mv "${BINARY_FILE}" "${DEST}"
    chmod +x "${DEST}"
    log "Installed to ${DEST}"

    # Copy any bundled shared libraries alongside the binary
    for lib in "${TMPDIR}/extracted"/*.so* "${TMPDIR}/extracted"/*.dylib "${TMPDIR}/extracted"/*.dll; do
        if [ -f "$lib" ]; then
            mv "$lib" "${INSTALL_DIR}/"
            log "Installed library: $(basename "$lib")"
        fi
    done

    # Check PATH.
    case ":${PATH}:" in
        *":${INSTALL_DIR}:"*) ;;
        *)
            warn "${INSTALL_DIR} is not in your PATH"
            printf "\n  Add this to your shell profile (~/.bashrc, ~/.zshrc, etc.):\n"
            printf "    export PATH=\"%s:\$PATH\"\n\n" "${INSTALL_DIR}"
            ;;
    esac

    # Verify.
    if command -v gleann > /dev/null 2>&1; then
        log "Verified: $(gleann version 2>/dev/null || echo 'gleann installed')"
    else
        info "Restart your shell or run: export PATH=\"${INSTALL_DIR}:\$PATH\""
    fi

    printf "\n\033[1mNext steps:\033[0m\n"
    printf "  gleann install --platform opencode  # Configure OpenCode V2 + instant code/graph index\n"
    printf "  gleann setup --bootstrap            # Quick auto-configuration for semantic embeddings\n"
    printf "  gleann doctor                       # Check system health\n"
    printf "  gleann setup                        # Interactive wizard\n"
    printf "\n  Docs: https://github.com/${REPO}#readme\n\n"
}

main
