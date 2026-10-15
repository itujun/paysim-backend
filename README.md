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

## Keamanan Sesi (Auth)

- **Access token** JWT HS256, 15 menit. Dikembalikan di body respons login/refresh, lalu dikirim klien lewat header `Authorization: Bearer ...`. Stateless, tidak bisa dicabut — karena itu umurnya pendek.
- **Refresh token** opaque, hanya di cookie `paysim_refresh` (`HttpOnly; SameSite=Strict; Path=/api/auth`). Database hanya menyimpan SHA-256-nya.
- **Rotasi + deteksi reuse:** setiap `POST /api/auth/refresh` mencabut token lama dan menerbitkan token baru dalam satu transaksi (`SELECT ... FOR UPDATE`). Token lama yang dipakai lagi dianggap dicuri → seluruh sesi (family) dicabut.
- **Umur sesi absolut** 7 hari sejak login; rotasi tidak memperpanjangnya.
- **Logout** (`POST /api/auth/logout`) mencabut sesi perangkat ini; **logout-all** (`POST /api/auth/logout-all`, wajib access token) mencabut semua sesi. Access token yang sudah terbit tetap berlaku sampai kedaluwarsa (≤ 15 menit). Token yang sudah di-logout lalu dipakai refresh akan dijawab `TOKEN_REUSED` — tidak dibedakan dari pencurian karena server tidak menyimpan alasan pencabutan.

### Trade-off sadar: tanpa grace window

Reuse dideteksi tanpa toleransi waktu. Akibatnya dua kasus sah ikut mematikan sesi:

| Kasus | Mitigasi |
|---|---|
| Dua tab/request refresh bersamaan | Frontend **wajib single-flight**: satu refresh berjalan, request lain menunggu hasilnya |
| Respons refresh hilang di jaringan (token baru tak sampai, klien retry dengan token lama) | Tidak dimitigasi — pengguna login ulang |

Kasus kedua hanya bisa ditutup dengan *grace window* singkat (±10 detik): token yang baru dirotasi masih diterima dalam jendela itu tanpa dianggap reuse. Sengaja tidak diimplementasikan — menambah state (waktu rotasi per token) dan kompleksitas, sekaligus membuka jendela kecil bagi pencuri; deteksi pencurian yang ketat lebih diutamakan untuk simulasi payment gateway.
