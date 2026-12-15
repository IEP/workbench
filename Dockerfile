# syntax=docker/dockerfile:1

# ---------- 1. Web UI ----------
FROM oven/bun:1 AS ui
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN --mount=type=cache,target=/root/.bun/install/cache bun install --frozen-lockfile
COPY web ./
RUN bun run build

# ---------- 2. DuckDB extensions remote imports load (httpfs, postgres_scanner, mysql_scanner) ----------
# They must match the DuckDB release the Go driver embeds, and the image's platform. Kept gzipped: the server
# embeds them so, and unpacks them into the data directory on first use.
FROM debian:bookworm-slim AS extensions
ARG TARGETARCH
ARG DUCKDB_VERSION=v2.0.1
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "$TARGETARCH" in amd64) platform=linux_amd64;; arm64) platform=linux_arm64;; *) echo "unsupported architecture $TARGETARCH" >&2; exit 1;; esac; \
    mkdir -p "/out/extensions/$platform"; \
    for ext in httpfs postgres_scanner mysql_scanner; do \
      curl -fsSL "https://extensions.duckdb.org/$DUCKDB_VERSION/$platform/$ext.duckdb_extension.gz" -o "/out/extensions/$platform/$ext.duckdb_extension.gz"; \
    done

# ---------- 3. Server (cgo: the DuckDB driver links DuckDB's C++ library) ----------
# bookworm, to match the glibc of the distroless debian12 runtime below.
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=ui /src/web/dist web/dist
COPY --from=extensions /out/extensions internal/duck/extensions
# Stamped into the binary (internal/buildinfo, `workbench --version`); the image workflow passes the tag or commit.
# Declared here, not above: it changes every commit, and every RUN after it would miss the cache.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X github.com/IEP/workbench/internal/buildinfo.version=${VERSION}" -o /out/workbench ./cmd/workbench \
 && mkdir -p /out/data

# ---------- 4. Runtime (glibc and libstdc++ for DuckDB) ----------
FROM gcr.io/distroless/cc-debian12:nonroot
COPY --from=build /out/workbench /usr/local/bin/workbench
COPY --from=build --chown=nonroot:nonroot /out/data /data
# Inside a container the server must listen on all interfaces. Single-user mode (no login) still refuses that
# unless WORKBENCH_SINGLE_ALLOW_REMOTE=true: set it only where the published port stays private.
ENV WORKBENCH_ADDR=0.0.0.0:8080 \
    WORKBENCH_DATA_DIR=/data
# The metadata database, secret.key (encrypts stored provider keys and connection secrets), every workspace's
# DuckDB database (workspaces/<id>/data.duckdb) and staged uploads live here: keep it on a volume and back it up.
# extensions/ holds the unpacked built-in DuckDB extensions: the server rewrites it as needed, no backup needed.
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/workbench"]
CMD ["serve"]
