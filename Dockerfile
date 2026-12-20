# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.25-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437 AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY . .

ENV GOWORK=off \
    CGO_ENABLED=0 \
    GOPROXY=off \
    GOOS=$TARGETOS \
    GOARCH=$TARGETARCH

RUN go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
      -o /out/gotreesitter ./cmd/gotreesitter && \
    go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
      -o /out/grammargen ./cmd/grammargen && \
    go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
      -o /out/tsquery ./cmd/tsquery

FROM scratch

COPY --from=builder /out/gotreesitter /usr/local/bin/gotreesitter
COPY --from=builder /out/grammargen /usr/local/bin/grammargen
COPY --from=builder /out/tsquery /usr/local/bin/tsquery
COPY --from=builder /src/LICENSE /licenses/LICENSE
COPY --from=builder /src/THIRD_PARTY_NOTICES /licenses/THIRD_PARTY_NOTICES
COPY --from=builder /src/licenses /licenses/licenses

ENTRYPOINT ["/usr/local/bin/gotreesitter"]
