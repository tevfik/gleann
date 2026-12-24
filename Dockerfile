# ── Stage 1: Build ────────────────────────────────────────────────────────────
FROM golang:1.27.5-bookworm AS builder

WORKDIR /src

# Cache module downloads.
COPY go.mod go.sum ./

RUN go mod download

# Copy full source.
COPY . .

# Build pure-Go binary (no CGo, no tree-sitter/FAISS).
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/gleann ./cmd/gleann

# The runtime image has no shell: create the data directory here.
RUN mkdir -p /out/data/indexes

# ── Stage 2: Runtime ─────────────────────────────────────────────────────────
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/gleann /usr/local/bin/gleann
# Owned by the nonroot user, so a new named volume mounted here is writable.
COPY --from=builder --chown=65532:65532 /out/data /data

# Default index directory — mount a volume here for persistence.
ENV GLEANN_INDEX_DIR=/data/indexes

# Expose default server port.
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/gleann", "serve", "--check", "--addr", "127.0.0.1:8080"]

ENTRYPOINT ["gleann"]
CMD ["serve", "--addr", "0.0.0.0:8080"]
