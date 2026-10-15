# PaySim Backend

Simulasi Payment Gateway & E-Wallet — Go, Gin, PostgreSQL 18, Redis, Midtrans Sandbox.
Satu binary menjalankan HTTP API dan worker pool (webhook delivery, retry, invoice expiry).

> Desain lengkap ada di [`docs/`](docs/): PRD, task breakdown, desain database, dan arsitektur.

## Prasyarat

| Tool | Versi | Kegunaan |
|---|---|---|
| Go | 1.26+ | build & run |
| Docker + Compose v2 | terbaru | PostgreSQL & Redis lokal |
| [golang-migrate](https://github.com/golang-migrate/migrate) CLI | v4 | migrasi DB dari host |
| [golangci-lint](https://golangci-lint.run) | v2 | lint (opsional lokal, wajib di CI) |

## Menjalankan Lokal

```bash
cp .env.example .env     # sesuaikan bila port bentrok
make infra-up            # postgres + redis
make migrate-up          # terapkan migrasi
make run                 # API di http://localhost:8080
```

Cek kesehatan:

```bash
curl localhost:8080/api/health/live    # proses hidup
curl localhost:8080/api/health/ready   # postgres & redis terjangkau (503 jika tidak)
```

**Alternatif full Docker** (API + migrasi otomatis): `docker compose up -d --build`

Nama container: `paysim-postgres`, `paysim-redis`, `paysim-migrate`, `paysim-api`. Contoh:

```bash
docker exec -it paysim-postgres psql -U paysim -d paysim
docker exec -it paysim-redis redis-cli
docker logs -f paysim-api
```

## Perintah

Jalankan `make help` untuk daftar lengkap.

| Perintah | Fungsi |
|---|---|
| `make test` | unit test + race detector |
| `make lint` | golangci-lint |
| `make build` | build binary ke `bin/` |
| `make migrate-new name=create_xxx` | buat file migrasi baru |
| `make migrate-down` | rollback 1 migrasi |

## Struktur

```
cmd/api/              entrypoint: load config, wiring, graceful shutdown
internal/
  config/             satu-satunya pembaca env var (fail fast)
  domain/             entitas + interface repository
  usecase/            logika bisnis per fitur
  repository/         implementasi postgres (sqlc + pgx) & redis
  handler/http/       router Gin, handler, format response
  middleware/         request ID, logging, recovery, (auth, idempotency, ...)
  worker/             goroutine pool & scanner
db/migrations/        file golang-migrate
```

Dependency selalu mengarah ke dalam: `handler → usecase → domain ← repository`.

## Konvensi API

Semua error memakai satu format:

```json
{ "error": { "code": "INSUFFICIENT_BALANCE", "message": "Saldo tidak mencukupi" } }
```

Setiap response membawa header `X-Request-ID` (diteruskan dari client jika valid) yang juga tercatat di log.
