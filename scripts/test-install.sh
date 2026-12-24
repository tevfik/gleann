#!/bin/sh
# test-install.sh — Tests for scripts/install.sh checksum verification and error handling.
# Can be run locally and in CI: bash scripts/test-install.sh
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
INSTALL_SH="${SCRIPT_DIR}/install.sh"

TMPDIR_ROOT=$(mktemp -d)
trap 'rm -rf "${TMPDIR_ROOT}"' EXIT

PASS_COUNT=0
FAIL_COUNT=0

pass() {
    printf "  \033[1;32mPASS\033[0m: %s\n" "$1"
    PASS_COUNT=$((PASS_COUNT + 1))
}

fail() {
    printf "  \033[1;31mFAIL\033[0m: %s\n" "$1"
    if [ -n "${2:-}" ]; then
        printf "        %s\n" "$2"
    fi
    FAIL_COUNT=$((FAIL_COUNT + 1))
}

# Helper to detect platform the same way install.sh does
detect_os() {
    case "$(uname -s)" in
        Linux*)   echo "linux"   ;;
        Darwin*)  echo "darwin"  ;;
        MINGW*|MSYS*|CYGWIN*) echo "windows" ;;
        *)        echo "linux"   ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64)   echo "amd64"  ;;
        aarch64|arm64)  echo "arm64"  ;;
        *)              echo "amd64"  ;;
    esac
}

OS=$(detect_os)
ARCH=$(detect_arch)
VERSION="v9.9.9"
ASSET="gleann-${VERSION}-${OS}-${ARCH}.tar.gz"

# Compute sha256 helper
compute_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        echo "NO_SHA_TOOL"
    fi
}

setup_fixtures() {
    FIXTURE_DIR="${TMPDIR_ROOT}/fixtures"
    DOWNLOAD_DIR="${FIXTURE_DIR}/download/${VERSION}"
    rm -rf "${FIXTURE_DIR}"
    mkdir -p "${DOWNLOAD_DIR}"

    # Create dummy binary and archive
    BUILD_DIR="${TMPDIR_ROOT}/build"
    rm -rf "${BUILD_DIR}"
    mkdir -p "${BUILD_DIR}"
    cat <<'EOF' > "${BUILD_DIR}/gleann"
#!/bin/sh
echo "gleann test binary v9.9.9"
exit 0
EOF
    chmod +x "${BUILD_DIR}/gleann"

    tar -czf "${DOWNLOAD_DIR}/${ASSET}" -C "${BUILD_DIR}" gleann

    # Compute valid checksum
    VALID_SUM=$(compute_sha256 "${DOWNLOAD_DIR}/${ASSET}")
    printf "%s  %s\n" "${VALID_SUM}" "${ASSET}" > "${DOWNLOAD_DIR}/SHA256SUMS"
}

printf "\n\033[1mRunning install.sh checksum and validation tests...\033[0m\n\n"

# ── Test 1: Valid download and checksum verification ─────────────────────────
setup_fixtures
INSTALL_DIR="${TMPDIR_ROOT}/install_valid"
OUTPUT="${TMPDIR_ROOT}/out_valid.txt"

if GLEANN_VERSION="${VERSION}" \
   GLEANN_INSTALL_DIR="${INSTALL_DIR}" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    if [ -x "${INSTALL_DIR}/gleann" ] && grep -q "Checksum verified" "${OUTPUT}"; then
        pass "Valid archive verified against SHA256SUMS and installed successfully"
    else
        fail "Valid archive succeeded but verification output or binary was missing" "$(cat "${OUTPUT}")"
    fi
else
    fail "Valid archive installation failed unexpectedly" "$(cat "${OUTPUT}")"
fi

# ── Test 2: Tampered archive fails verification ──────────────────────────────
setup_fixtures
INSTALL_DIR="${TMPDIR_ROOT}/install_tampered"
OUTPUT="${TMPDIR_ROOT}/out_tampered.txt"

# Tamper with the archive (corrupt bytes)
printf "CORRUPTED_BYTES" >> "${DOWNLOAD_DIR}/${ASSET}"

if GLEANN_VERSION="${VERSION}" \
   GLEANN_INSTALL_DIR="${INSTALL_DIR}" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    fail "Tampered archive should have failed verification but install.sh exited 0" "$(cat "${OUTPUT}")"
else
    if grep -q -i "checksum" "${OUTPUT}" && [ ! -f "${INSTALL_DIR}/gleann" ]; then
        pass "Tampered archive rejected with checksum failure; binary not installed"
    else
        fail "Tampered archive failed but did not mention checksum or left binary installed" "$(cat "${OUTPUT}")"
    fi
fi

# ── Test 3: Missing SHA256SUMS fails closed ──────────────────────────────────
setup_fixtures
INSTALL_DIR="${TMPDIR_ROOT}/install_missing_sums"
OUTPUT="${TMPDIR_ROOT}/out_missing_sums.txt"
rm -f "${DOWNLOAD_DIR}/SHA256SUMS"

if GLEANN_VERSION="${VERSION}" \
   GLEANN_INSTALL_DIR="${INSTALL_DIR}" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    fail "Missing SHA256SUMS should have failed closed but install.sh exited 0" "$(cat "${OUTPUT}")"
else
    if [ ! -f "${INSTALL_DIR}/gleann" ]; then
        pass "Missing SHA256SUMS failed closed; binary not installed"
    else
        fail "Missing SHA256SUMS failed but binary was installed" "$(cat "${OUTPUT}")"
    fi
fi

# ── Test 4: Missing asset entry in SHA256SUMS fails closed ────────────────────
setup_fixtures
INSTALL_DIR="${TMPDIR_ROOT}/install_missing_entry"
OUTPUT="${TMPDIR_ROOT}/out_missing_entry.txt"
printf "1111111111111111111111111111111111111111111111111111111111111111  other-asset.tar.gz\n" > "${DOWNLOAD_DIR}/SHA256SUMS"

if GLEANN_VERSION="${VERSION}" \
   GLEANN_INSTALL_DIR="${INSTALL_DIR}" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    fail "Missing entry in SHA256SUMS should have failed closed but install.sh exited 0" "$(cat "${OUTPUT}")"
else
    if grep -q -i "not found in SHA256SUMS" "${OUTPUT}" && [ ! -f "${INSTALL_DIR}/gleann" ]; then
        pass "Missing entry in SHA256SUMS failed closed; binary not installed"
    else
        fail "Missing entry in SHA256SUMS failed without clear message or installed binary" "$(cat "${OUTPUT}")"
    fi
fi

# ── Test 5: GLEANN_SKIP_CHECKSUM=1 allows installing tampered archive ─────────
setup_fixtures
INSTALL_DIR="${TMPDIR_ROOT}/install_skip"
OUTPUT="${TMPDIR_ROOT}/out_skip.txt"
printf "EXTRA_DATA" >> "${DOWNLOAD_DIR}/${ASSET}"
# Recreate tar with valid header plus extra data so tar still extracts
tar -czf "${DOWNLOAD_DIR}/${ASSET}" -C "${BUILD_DIR}" gleann
# Modify checksum in SHA256SUMS to differ
printf "0000000000000000000000000000000000000000000000000000000000000000  %s\n" "${ASSET}" > "${DOWNLOAD_DIR}/SHA256SUMS"

if GLEANN_VERSION="${VERSION}" \
   GLEANN_INSTALL_DIR="${INSTALL_DIR}" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   GLEANN_SKIP_CHECKSUM=1 \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    if [ -x "${INSTALL_DIR}/gleann" ] && grep -q -i "Skipping checksum" "${OUTPUT}"; then
        pass "GLEANN_SKIP_CHECKSUM=1 successfully opted out and logged warning"
    else
        fail "GLEANN_SKIP_CHECKSUM=1 succeeded but binary or warning was missing" "$(cat "${OUTPUT}")"
    fi
else
    fail "GLEANN_SKIP_CHECKSUM=1 failed unexpectedly" "$(cat "${OUTPUT}")"
fi

# ── Test 6: errors found before the download are shown ───────────────────────
# The platform and the version are read inside $(...): a message printed to
# stdout there is lost and the installer ends without a word. uname is replaced
# in PATH, and stdout is checked apart from stderr.
FAKE_BIN="${TMPDIR_ROOT}/fakebin"
mkdir -p "${FAKE_BIN}"
cat <<'EOF' > "${FAKE_BIN}/uname"
#!/bin/sh
if [ "$1" = "-m" ]; then echo "${FAKE_ARCH}"; else echo "${FAKE_OS}"; fi
EOF
chmod +x "${FAKE_BIN}/uname"

expect_error() {
    # expect_error <name> <pattern in stderr> <VAR=value>...
    ename="$1"
    pattern="$2"
    shift 2
    OUTPUT="${TMPDIR_ROOT}/out_early.txt"
    if env PATH="${FAKE_BIN}:${PATH}" HOME="${TMPDIR_ROOT}/home" \
        GLEANN_INSTALL_DIR="${TMPDIR_ROOT}/install_early" \
        GLEANN_GITHUB_API="file://${TMPDIR_ROOT}/no-such-api" \
        GLEANN_RELEASES_URL="file://${TMPDIR_ROOT}/no-such-release" \
        "$@" sh "${INSTALL_SH}" > /dev/null 2> "${OUTPUT}"; then
        fail "${ename}: the installer succeeded; want an error"
    elif grep -q "${pattern}" "${OUTPUT}"; then
        pass "${ename}: reported"
    else
        fail "${ename}: no message on stderr with '${pattern}'" "$(cat "${OUTPUT}")"
    fi
}

expect_error "armv7" "Unsupported architecture: armv7" FAKE_OS=Linux FAKE_ARCH=armv7l GLEANN_VERSION="${VERSION}"
expect_error "riscv64" "Unsupported architecture: riscv64" FAKE_OS=Linux FAKE_ARCH=riscv64 GLEANN_VERSION="${VERSION}"
expect_error "FreeBSD" "Unsupported OS: FreeBSD" FAKE_OS=FreeBSD FAKE_ARCH=amd64 GLEANN_VERSION="${VERSION}"
expect_error "no release found" "Cannot determine latest version" FAKE_OS=Linux FAKE_ARCH=x86_64 GLEANN_VERSION=
expect_error "macOS build not there yet" "can be added some hours after" FAKE_OS=Darwin FAKE_ARCH=arm64 GLEANN_VERSION="${VERSION}" GLEANN_VARIANT=bitllm

# ── Test 7: bitllm variant (and eif alias) resolve to gleann-eif asset ───────
setup_eif_fixture() {
    FIXTURE_DIR="${TMPDIR_ROOT}/fixtures_eif"
    DOWNLOAD_DIR="${FIXTURE_DIR}/download/${VERSION}"
    EIF_ASSET="gleann-eif-${VERSION}-${OS}-${ARCH}.tar.gz"
    rm -rf "${FIXTURE_DIR}"
    mkdir -p "${DOWNLOAD_DIR}"
    BUILD_DIR="${TMPDIR_ROOT}/build_eif"
    rm -rf "${BUILD_DIR}"
    mkdir -p "${BUILD_DIR}"
    cat <<'EOF' > "${BUILD_DIR}/gleann-eif"
#!/bin/sh
echo "gleann eif test binary v9.9.9"
exit 0
EOF
    chmod +x "${BUILD_DIR}/gleann-eif"
    tar -czf "${DOWNLOAD_DIR}/${EIF_ASSET}" -C "${BUILD_DIR}" gleann-eif
    VALID_SUM=$(compute_sha256 "${DOWNLOAD_DIR}/${EIF_ASSET}")
    printf "%s  %s\n" "${VALID_SUM}" "${EIF_ASSET}" > "${DOWNLOAD_DIR}/SHA256SUMS"
}

if [ "${OS}-${ARCH}" = "linux-amd64" ] || [ "${OS}-${ARCH}" = "linux-arm64" ] || [ "${OS}-${ARCH}" = "darwin-arm64" ]; then
    setup_eif_fixture
    for vcase in "variant_bitllm:GLEANN_VARIANT=bitllm" "env_bitllm:GLEANN_BITLLM=1" "variant_eif:GLEANN_VARIANT=eif"; do
        cname="${vcase%%:*}"
        cenv="${vcase#*:}"
        INSTALL_DIR="${TMPDIR_ROOT}/install_${cname}"
        OUTPUT="${TMPDIR_ROOT}/out_${cname}.txt"
        if env GLEANN_VERSION="${VERSION}" GLEANN_INSTALL_DIR="${INSTALL_DIR}" GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" HOME="${TMPDIR_ROOT}/home" "${cenv}" sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
            if [ -x "${INSTALL_DIR}/gleann" ] && grep -q "Build:.*bitllm" "${OUTPUT}"; then
                pass "${cname} resolved to gleann-eif asset and installed"
            else
                fail "${cname} succeeded but binary or bitllm log missing" "$(cat "${OUTPUT}")"
            fi
        else
            fail "${cname} failed unexpectedly" "$(cat "${OUTPUT}")"
        fi
    done
fi

# ── Test 8: full variant rejected with source-build hint ─────────────────────
OUTPUT="${TMPDIR_ROOT}/out_full.txt"
if GLEANN_VERSION="${VERSION}" \
   GLEANN_VARIANT=full \
   GLEANN_INSTALL_DIR="${TMPDIR_ROOT}/install_full" \
   GLEANN_RELEASES_URL="file://${FIXTURE_DIR}" \
   HOME="${TMPDIR_ROOT}/home" \
   sh "${INSTALL_SH}" > "${OUTPUT}" 2>&1; then
    fail "GLEANN_VARIANT=full should have been rejected" "$(cat "${OUTPUT}")"
else
    if grep -q "make full" "${OUTPUT}" && grep -q "no longer published" "${OUTPUT}"; then
        pass "GLEANN_VARIANT=full cleanly rejected with make full hint"
    else
        fail "GLEANN_VARIANT=full failed without expected hint" "$(cat "${OUTPUT}")"
    fi
fi

printf "\n\033[1mResults:\033[0m %d passed, %d failed\n\n" "${PASS_COUNT}" "${FAIL_COUNT}"

if [ "${FAIL_COUNT}" -gt 0 ]; then
    exit 1
fi
exit 0
