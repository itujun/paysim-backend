# syntax=docker/dockerfile:1

# ---- Build stage ----
# Selalu jalan di arsitektur mesin build (BUILDPLATFORM) lalu cross-compile ke TARGETARCH:
# image amd64 + arm64 tanpa emulasi QEMU (Go murni, CGO_ENABLED=0).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src

# Cache layer dependency terpisah dari source code
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
ARG TARGETOS TARGETARCH
# VERSION: sha commit (CI); dicatat API saat startup.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    for cmd in api migrate admin; do \
      CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
        -ldflags="-s -w -X main.version=${VERSION}" -o /out/paysim-$cmd ./cmd/$cmd || exit 1; \
    done

# ---- Runtime stage ----
# distroless static: tanpa shell & package manager, user non-root, ~2MB
FROM gcr.io/distroless/static-debian12:nonroot
# paysim-api (default), paysim-migrate (langkah deploy sebelum API baru; migrasi ter-embed),
# paysim-admin (buat akun admin: docker exec -i <container> /paysim-admin -email …).
COPY --from=build /out/ /
EXPOSE 8080
# /metrics (METRICS_ADDR=:9091) — hanya untuk Prometheus di network internal, jangan dipublish.
EXPOSE 9091
USER nonroot:nonroot
ENTRYPOINT ["/paysim-api"]
