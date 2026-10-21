-include .env
export

MIGRATIONS := db/migrations
# golangci-lint dipin (sama dengan CI) dan dipasang ke bin/ per versi: ganti versi → otomatis
# install ulang. Tidak bergantung binary global di PATH atau cache `go run`.
GOLANGCI_LINT_VERSION := v2.14.0
GOLANGCI_LINT := $(CURDIR)/bin/golangci-lint-$(GOLANGCI_LINT_VERSION)
SQLC ?= go tool sqlc
# OpenAPI (swag v1, Swagger 2.0): spec dari anotasi handler → internal/apidocs (json + yaml saja,
# tanpa docs.go — swag tidak jadi dependency runtime). Override tipe di .swaggo.
SWAG_FLAGS := -g cmd/api/main.go -d ./ --parseInternal --exclude ./bin,./db,./deploy,./scripts --outputTypes json,yaml --quiet
APIDOCS := internal/apidocs

.PHONY: help infra-up infra-down obs-up obs-down run test test-integration coverage mutate-sql lint build docker-build migrate-up migrate-down migrate-new sqlc docs docs-check loadtest

help: ## Tampilkan daftar perintah
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

infra-up: ## Jalankan postgres + redis
	docker compose up -d postgres redis

infra-down: ## Hentikan semua container
	docker compose down

obs-up: ## Jalankan Prometheus (:9090) + Grafana (:3000) — dashboard PaySim ter-provision
	docker compose --profile observability up -d prometheus grafana

obs-down: ## Hentikan Prometheus + Grafana
	docker compose --profile observability stop prometheus grafana

run: ## Jalankan API di host
	go run ./cmd/api

test: ## Unit test + race detector (tanpa Docker)
	go test -race -count=1 ./...

test-integration: ## Integration test PostgreSQL asli (testcontainers, butuh Docker)
	go test -tags integration -race -count=1 -timeout 10m ./...

coverage: ## Coverage gabungan unit + integration per paket + cek ambang (butuh Docker)
	./scripts/coverage.sh

loadtest: ## Load test k6 + rekonsiliasi ledger (server: RATE_LIMIT_ENABLED=false, lihat docs/loadtest.md)
	./scripts/loadtest.sh

mutate-sql: ## Mutation test SQL ke PostgreSQL asli (butuh Docker): make mutate-sql [only=nama]
	./scripts/mutate-sql.sh $(only)

lint: $(GOLANGCI_LINT) ## golangci-lint (versi dipin)
	$(GOLANGCI_LINT) run ./...

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/bin/.golangci go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv $(CURDIR)/bin/.golangci/golangci-lint $@ && rmdir $(CURDIR)/bin/.golangci

build: ## Build binary ke bin/
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/paysim-api ./cmd/api

docker-build: ## Build image Docker
	docker build -t paysim-backend:local .

migrate-up: ## Terapkan semua migrasi (binary yang sama dengan image: migrasi ter-embed)
	go run ./cmd/migrate up

migrate-down: ## Rollback 1 migrasi terakhir
	migrate -path $(MIGRATIONS) -database "$(DATABASE_URL)" down 1

migrate-new: ## Buat migrasi baru: make migrate-new name=create_xxx
	migrate create -ext sql -dir $(MIGRATIONS) -seq -digits 6 $(name)

sqlc: ## Generate kode Go dari db/queries/*.sql
	$(SQLC) generate

docs: ## Generate OpenAPI (Swagger 2.0) dari anotasi handler → internal/apidocs
	go tool swag fmt -g cmd/api/main.go -d ./cmd/api,./internal/handler/http
	go tool swag init $(SWAG_FLAGS) -o $(APIDOCS)

docs-check: ## Gagal bila spec di internal/apidocs basi (dipakai CI)
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	go tool swag init $(SWAG_FLAGS) -o "$$tmp" && \
	diff -u $(APIDOCS)/swagger.json "$$tmp/swagger.json" && diff -u $(APIDOCS)/swagger.yaml "$$tmp/swagger.yaml" && \
	echo "OpenAPI spec mutakhir"
