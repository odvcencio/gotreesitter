# Base images are pinned by digest to remove floating-tag drift as a source
# of CI network flakes (a tag re-pull can hit a transient registry error at
# an unpredictable time; a digest pin makes the pull content-addressed and
# retry-safe). Digests resolved 2026-09-19 via:
#   docker buildx imagetools inspect <image>:<tag>
# Refresh procedure: re-run that command, replace the digest below, and keep
# the tag suffix for human readability.
FROM node:22-bookworm@sha256:dd5847a04b0deee391fa145f1f4c6d214196668b6bcc7988ebed67249f226844 AS node-runtime

# The unmodified tree-sitter generator at v0.27.1 and v0.27.2, built from the
# crates.io source of each release (--locked) against this image's glibc. The
# npm builds of these versions need glibc 2.39 and do not start on bookworm.
FROM rust:1-bookworm@sha256:75d26c23c24cc6ea1cdabf0714a6bff8fd7bf3248716043fd7ae86dac7f41b94 AS tree-sitter-cli-build
RUN for v in 0.27.1 0.27.2; do \
      cargo install tree-sitter-cli --version "$v" --locked --root "/out/$v" || exit 1; \
    done

FROM golang:1.25-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437

RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential \
    ca-certificates \
    curl \
    git \
    gnupg \
    pkg-config \
    time \
    && rm -rf /var/lib/apt/lists/*

# Debian's git links against GnuTLS. GnuTLS resolves its default "system
# trust" through the p11-kit PKCS#11 trust module instead of reading the CA
# bundle file directly. Under this harness's process churn (many short-lived
# git clones per exhaustive parity run), that indirection has produced
# intermittent "server certificate verification failed. CAfile: none" clone
# failures against C-oracle grammar repos that need a fresh network clone.
# Pointing git straight at the installed CA bundle skips the p11-kit lookup
# and gives every git subprocess in the container a fixed, known-good file to
# verify against.
ENV GIT_SSL_CAINFO=/etc/ssl/certs/ca-certificates.crt

COPY --from=node-runtime /usr/local/bin/node /usr/local/bin/node
COPY --from=node-runtime /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

# tree-sitter-cli stays on 0.24.7. Neither cgo_harness/README.md nor docs/benchmarks.md
# binds this version to the C runtime oracle (the independently pinned
# runtime in parity_c_loader_cgo.go covers parity, not the grammar-generation
# CLI). parity_c_loader_cgo.go already
# targets ABI 15 first and falls back through lower ABI values when the
# installed CLI cannot emit it, so 0.24.7 works inside that negotiated
# range today. This change is scoped to CI network flakes; a CLI version
# bump needs its own parity validation pass and stays out of this change.
RUN set -e; \
    delay=2; \
    for attempt in 1 2 3 4 5; do \
      if npm --global --loglevel=warn install tree-sitter-cli@0.24.7; then \
        break; \
      fi; \
      if [ "$attempt" -eq 5 ]; then exit 1; fi; \
      echo "npm install tree-sitter-cli@0.24.7 failed (attempt $attempt/5); retrying in ${delay}s" >&2; \
      sleep "$delay"; \
      delay=$((delay * 2)); \
    done

# The table-build reference set (cgo_harness/docker/tablebuild_reference.sh)
# needs the unmodified generator at three versions: v0.27.1, which
# internal/lexbuild ports, v0.27.2, the newest release (it writes Swift's
# parser.c, whose pinned commit holds none), and v0.25.8, which wrote the
# pinned Go parser.c.
# Each lives under its own prefix and is not on PATH, so every other harness
# path keeps running the global 0.24.7 above.
RUN set -e; \
    for v in 0.25.8; do \
      delay=2; \
      for attempt in 1 2 3 4 5; do \
        if npm --global --prefix "/opt/tree-sitter-cli/$v" --loglevel=warn install "tree-sitter-cli@$v"; then \
          break; \
        fi; \
        if [ "$attempt" -eq 5 ]; then exit 1; fi; \
        echo "npm install tree-sitter-cli@$v failed (attempt $attempt/5); retrying in ${delay}s" >&2; \
        sleep "$delay"; \
        delay=$((delay * 2)); \
      done; \
      "/opt/tree-sitter-cli/$v/bin/tree-sitter" --version | grep -F "tree-sitter $v" || exit 1; \
    done
COPY --from=tree-sitter-cli-build /out/0.27.1/bin/tree-sitter /opt/tree-sitter-cli/0.27.1/bin/tree-sitter
COPY --from=tree-sitter-cli-build /out/0.27.2/bin/tree-sitter /opt/tree-sitter-cli/0.27.2/bin/tree-sitter
RUN for v in 0.27.1 0.27.2; do \
      "/opt/tree-sitter-cli/$v/bin/tree-sitter" --version | grep -F "tree-sitter $v" || exit 1; \
    done

WORKDIR /workspace

ENV PATH="/usr/local/go/bin:${PATH}"
ENV CGO_ENABLED=1
ENV GO111MODULE=on
