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

Dokumentasi API interaktif (Swagger UI, `ENABLE_API_DOCS=true` — aktif di `.env.example` & compose): http://localhost:8080/api/docs/ · spec mentah: `/api/docs/openapi.json`.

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

## Akun Admin

Tidak ada endpoint register admin (sengaja) — akun operator dibuat oleh yang punya akses ke server/DB lewat CLI. Password dibaca dari stdin agar tidak muncul di argumen proses / riwayat shell; aturan email & password sama dengan register biasa (Argon2id).

```bash
printf '%s\n' 'PasswordKuat123' | go run ./cmd/admin -email admin@paysim.id
```

Admin bisa menonaktifkan akun user/merchant (`PATCH /api/admin/users/:id/status`) — semua sesinya langsung dicabut; akun admin tidak bisa diubah lewat panel.

## Perintah

Jalankan `make help` untuk daftar lengkap.

| Perintah | Fungsi |
|---|---|
| `make test` | unit test + race detector |
| `make lint` | golangci-lint |
| `make build` | build binary ke `bin/` |
| `make docs` | generate spec OpenAPI dari anotasi handler → `internal/apidocs` |
| `make loadtest` | load/concurrency test k6 + rekonsiliasi ledger — skenario & hasil di [docs/loadtest.md](docs/loadtest.md) |
| `make migrate-new name=create_xxx` | buat file migrasi baru |
| `make migrate-down` | rollback 1 migrasi |

## Image Container

CI mem-push image ke **GHCR** setelah semua job hijau di `main` (PR hanya build + smoke test):

```
ghcr.io/itujun/paysim-backend:sha-<commit 40 hex>   # immutable — dipakai deploy, rollback = sha sebelumnya
ghcr.io/itujun/paysim-backend:main                  # penunjuk bergerak (untuk manusia, bukan deploy)
ghcr.io/itujun/paysim-backend:1.2.3                 # saat tag git v1.2.3
```

Multi-arch (amd64 + arm64), distroless non-root, disertai SBOM + attestation provenance (`gh attestation verify oci://ghcr.io/itujun/paysim-backend:sha-… -R itujun/paysim-backend`). Isinya tiga binary:

| Binary | Fungsi |
|---|---|
| `/paysim-api` (default) | HTTP API + worker; versi (sha) tercatat di log startup |
| `/paysim-migrate up` | migrasi ter-embed — langkah deploy **sebelum** API baru; hanya butuh `DATABASE_URL`; gagal → deploy berhenti, API lama tetap jalan |
| `/paysim-admin -email …` | buat akun admin: `printf '%s\n' "$PW" \| docker exec -i paysim-api /paysim-admin -email admin@…` |

Sebelum push, CI menjalankan image itu lewat compose (migrasi ke Postgres kosong → API ready → versi = commit) dan `govulncheck`.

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

Kontrak lengkap per endpoint (body, kode error, autentikasi, `Idempotency-Key`, rate limit) ada di Swagger UI `/api/docs/`. Spec dihasilkan dari anotasi swag di handler, dan test `TestAPIDocs_*` mengunci kecocokannya dengan router sungguhan — route tanpa anotasi, skema autentikasi atau header `Idempotency-Key` yang tidak sesuai kenyataan membuat test gagal; CI menolak spec yang basi (`make docs-check`).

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

### Trade-off sadar: limit login per email bisa dipakai mengunci akun orang

Login dibatasi per IP (10/menit) **dan** per email (10 kegagalan / 15 menit, hanya 401 yang dihitung) — yang kedua menahan brute-force satu akun dari banyak IP. Konsekuensinya: penyerang yang tahu email korban cukup mengirim 10 password salah, lalu **satu tebakan tiap 90 detik** (15 menit / 10) untuk menjaga jatah email itu tetap kosong. Selama itu korban mendapat `429` walau password-nya benar — lockout (DoS terhadap satu akun), bukan kebocoran akun.

| Pilihan | Brute-force terdistribusi (banyak IP, satu akun) | Lockout oleh orang lain |
|---|---|---|
| Kunci email saja (dipakai sekarang) | Tertahan 10 tebakan / 15 menit | Mungkin, dengan 1 request / 90 dtk |
| Kunci (email, IP) | Tidak tertahan — tiap IP dapat jatah sendiri | Hanya dari IP yang sama dengan korban |
| (email, IP) ketat + email global longgar (mis. 100 / jam) | Tertahan di batas global | Butuh volume jauh lebih besar; batas global tetap bisa dipakai |

Dipilih kunci email saja karena untuk simulasi payment gateway mencegah akun dibobol lebih penting daripada ketersediaan login satu akun; angka 10 (bukan 5) sudah dipilih agar penyerang harus terus aktif. Mitigasi opsional bila dibutuhkan: kunci `(email, IP)` + batas email global yang longgar, atau jalur pemulihan (login lewat tautan email) yang tidak kena limit ini.
