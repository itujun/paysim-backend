-include .env
export

MIGRATIONS := db/migrations
GOLANGCI_LINT ?= golangci-lint
SQLC ?= go tool sqlc

.PHONY: help infra-up infra-down run test lint build docker-build migrate-up migrate-down migrate-new sqlc

help: ## Tampilkan daftar perintah
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

infra-up: ## Jalankan postgres + redis
	docker compose up -d postgres redis

infra-down: ## Hentikan semua container
	docker compose down

run: ## Jalankan API di host
	go run ./cmd/api

test: ## Unit test + race detector
	go test -race -count=1 ./...

lint: ## golangci-lint
	$(GOLANGCI_LINT) run ./...

build: ## Build binary ke bin/
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/paysim-api ./cmd/api

docker-build: ## Build image Docker
	docker build -t paysim-backend:local .

migrate-up: ## Terapkan semua migrasi
	migrate -path $(MIGRATIONS) -database "$(DATABASE_URL)" up

migrate-down: ## Rollback 1 migrasi terakhir
	migrate -path $(MIGRATIONS) -database "$(DATABASE_URL)" down 1

migrate-new: ## Buat migrasi baru: make migrate-new name=create_xxx
	migrate create -ext sql -dir $(MIGRATIONS) -seq -digits 6 $(name)

sqlc: ## Generate kode Go dari db/queries/*.sql
	$(SQLC) generate
