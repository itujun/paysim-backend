# syntax=docker/dockerfile:1

# ---- Build stage ----
FROM golang:1.26-alpine AS build
WORKDIR /src

# Cache layer dependency terpisah dari source code
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/paysim-api ./cmd/api

# ---- Runtime stage ----
# distroless static: tanpa shell & package manager, user non-root, ~2MB
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/paysim-api /paysim-api
EXPOSE 8080
# /metrics (METRICS_ADDR=:9091) — hanya untuk Prometheus di network internal, jangan dipublish.
EXPOSE 9091
USER nonroot:nonroot
ENTRYPOINT ["/paysim-api"]
