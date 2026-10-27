# Buku Panduan PaySim

Oct 23, 2026 · @Juna

## 1. Pendahuluan

PaySim adalah simulasi Payment Gateway dan E-Wallet: user menyimpan saldo, merchant menagih lewat invoice, dan admin mengawasi seluruh ledger. Satu binary Go menjalankan HTTP API dan worker latar belakang sekaligus; frontend React terpisah di repo `paysim-frontend`.

Analoginya: PaySim adalah "bank mini" plus "kasir online". Wallet = rekening, transfer = pindah buku, invoice = tagihan yang dibayar dari rekening, webhook = SMS notifikasi ke toko.

**Tujuan proyek** (portofolio backend finansial):

- Uang tidak pernah hilang atau tercipta ganda — dibuktikan dengan locking, ledger immutable, idempotency, dan load test.
- Clean architecture yang bisa diuji: setiap aturan bisnis punya test, banyak di antaranya dibuktikan dengan mutation test.
- Siap production: rate limit, observability, image container, CI/CD.

**Cakupan buku ini**

| Bagian | Untuk siapa |
| --- | --- |
| 2–3 Arsitektur & memulai | Developer baru di proyek |
| 4–7 Peran & fitur | Siapa pun yang ingin tahu apa yang bisa dilakukan aplikasi |
| 8 Alur penggunaan & simulasi | Demo, QA, dan uji manual end-to-end per kasus |
| 9 Referensi API | Integrator (merchant) & frontend |
| 10–11 Jaminan finansial & worker | Reviewer teknis, pewawancara |
| 12–14 Observability, testing, deploy | Operator & maintainer |
| 15 Troubleshooting & status | Semua |

Sumber kebenaran detail tetap di repo: `docs/prd-paysim.md` (aturan bisnis), `docs/architecture-paysim.md`, `docs/database-design-paysim.md`, `docs/progress.md` (keputusan & status), dan Swagger UI di `/api/docs/`.

## 2. Arsitektur & Teknologi

Dependency selalu mengarah ke dalam: `handler/http` → `usecase` → `domain` ← `repository`. Domain tidak tahu soal HTTP, SQL, atau Redis — ia hanya berisi entitas, aturan, dan interface.

&#91;embedded content: arsitektur backend · lapisan dan arah dependency\]

Request masuk lewat rantai middleware ke handler; handler dan worker sama-sama memanggil usecase, yang hanya mengenal interface di domain. Repository dan klien eksternal adalah implementasi interface itu, sehingga test bisa menukarnya dengan versi memory.

### Stack

| Lapisan | Teknologi |
| --- | --- |
| Bahasa & HTTP | Go 1.26.10, Gin |
| Database | PostgreSQL 18 (`uuidv7()`, `NUMERIC(19,2)`, `TIMESTAMPTZ`), akses via sqlc + pgx (tanpa ORM) |
| Cache & koordinasi | Redis 8 (Idempotency-Key, rate limit) |
| Gateway | Midtrans Sandbox (Snap redirect + webhook) |
| Migrasi | golang-migrate, file ter-embed di binary |
| Logging & metrik | zap, Prometheus, Grafana |
| Dokumentasi API | swag v1 (Swagger 2.0) + Swagger UI ter-embed |
| Frontend | React 19, TypeScript 6, Vite 8, Tailwind v4, shadcn/ui, TanStack Query, React Router 7, Zod |
| Infra | Docker, docker-compose, GitHub Actions, GHCR |

### Struktur folder backend

| Path | Isi |
| --- | --- |
| `cmd/api` | Entry point server HTTP + worker |
| `cmd/migrate` | Binary migrasi (`paysim-migrate up`) |
| `cmd/admin` | CLI pembuat akun admin |
| `internal/domain` | Entitas (`Wallet`, `Transaction`, `PaymentRequest`, `Refund`, `Topup`, `WebhookLog`, `Money`) + interface repository |
| `internal/usecase` | Logika bisnis: `auth`, `wallet`, `payment`, `refund`, `webhook`, `merchant`, `admin`, + helper `keyset`, `callbackurl`, `apikey`, `webhooksecret` |
| `internal/handler/http` | Router Gin, handler, DTO, anotasi Swagger, `routePolicy` (kontrak RBAC & rate limit di test) |
| `internal/middleware` | Auth JWT, API key, RBAC, rate limit, Idempotency, timeout, logger, recovery, request ID |
| `internal/repository/postgres` | Implementasi repository dengan kode sqlc (`sqlcgen`, jangan diedit manual) |
| `internal/repository/redis` | Store Idempotency & rate limiter (skrip Lua) |
| `internal/repository/memory` | Implementasi in-memory untuk test, meniru constraint DB |
| `internal/worker` | Runner periodik, scanner expiry invoice, dispatcher webhook |
| `internal/external` | Klien Midtrans, sender webhook dengan proteksi SSRF |
| `internal/observability` | Satu-satunya pengimpor Prometheus |
| `internal/config` | Semua env var dimuat & divalidasi saat startup |
| `pkg/` | Utilitas murni: `password` (Argon2id), `accesstoken` (JWT), `secretbox` (AES-GCM), `webhooksig` (HMAC), `randtoken`, `logger` |
| `db/migrations`, `db/queries` | DDL berurutan `000001`–`000015`, query sqlc |
| `loadtest/`, `scripts/` | k6, coverage, mutation test SQL |
| `deploy/observability` | Konfigurasi Prometheus + dashboard Grafana |

### Struktur frontend (`paysim-frontend`)

- `src/lib` — `api-client` (satu tempat yang tahu envelope `{data, meta}` & alur 401), `auth` (sesi di memori, refresh single-flight antar tab), `api-error`, `money`, `datetime`.
- `src/features/{auth,wallet,payment,merchant,admin,config}` — API, query TanStack, skema Zod (cermin validasi backend), komponen.
- `src/routes` — halaman per role, di-lazy-load; guard RBAC per area.
- Dev: Vite mem-proxy `/api` ke `localhost:8080`, sehingga browser melihat satu origin seperti production (tanpa CORS).

## 3. Memulai (Setup Lokal)

Empat perintah sudah cukup untuk menjalankan backend: salin `.env`, nyalakan Postgres + Redis, migrasi, lalu `make run`.

### Prasyarat

| Tool | Versi | Kegunaan |
| --- | --- | --- |
| Go | 1.26.10 (otomatis via `GOTOOLCHAIN=auto`) | Build & run |
| Docker + Compose v2 | terbaru | Postgres, Redis, observability, integration test |
| Node.js | 24 (`.nvmrc`) | Frontend |
| golang-migrate CLI | v4 | Hanya untuk `make migrate-down` / `migrate-new` |
| k6 | terbaru | Opsional, load test |

### Langkah backend

1. `cp .env.example .env`, lalu isi `JWT_SECRET` (`openssl rand -base64 48`), `WEBHOOK_SECRET_KEY` (`openssl rand -base64 32`), dan `MIDTRANS_SERVER_KEY` (dashboard sandbox Midtrans).
2. `make infra-up` — Postgres 18 + Redis.
3. `make migrate-up` — menerapkan migrasi sampai `000015`.
4. `make run` — API di `http://localhost:8080`.
5. Cek: `curl localhost:8080/api/health/ready` → `{"status":"ok","checks":{"postgres":"up","redis":"up"}}`.
6. Swagger UI: `http://localhost:8080/api/docs/`.

Alternatif full Docker: `docker compose up -d --build` (migrasi otomatis lewat container `paysim-migrate`). Nama container: `paysim-postgres`, `paysim-redis`, `paysim-migrate`, `paysim-api`.

### Langkah frontend

1. `cd ../paysim-frontend && npm ci`
2. `npm run dev` → `http://localhost:5173` (proxy `/api` ke `:8080`).
3. Pemeriksaan: `npm run lint && npm run format:check && npm test && npm run build`.

### Membuat akun admin

Tidak ada endpoint register admin (sengaja). Password dibaca dari stdin agar tidak tercatat di riwayat shell:

```bash
printf '%s\n' 'PasswordKuat123' | go run ./cmd/admin -email admin@paysim.test
```

Di container: `printf '%s\n' "$PW" | docker exec -i paysim-api /paysim-admin -email admin@...`.

### Perintah Makefile

| Perintah | Fungsi |
| --- | --- |
| `make help` | Daftar semua perintah |
| `make infra-up` / `infra-down` | Nyalakan / hentikan Postgres + Redis |
| `make obs-up` / `obs-down` | Prometheus (`:9090`) + Grafana (`:3000`) |
| `make run` | Jalankan API di host |
| `make migrate-up` / `migrate-down` / `migrate-new name=...` | Migrasi |
| `make sqlc` | Generate kode Go dari `db/queries/*.sql` |
| `make docs` / `docs-check` | Generate / periksa spec OpenAPI |
| `make test` | Unit test + race detector (tanpa Docker) |
| `make test-integration` | Test ke Postgres & Redis asli (testcontainers) |
| `make coverage` | Coverage gabungan + gerbang ambang per paket |
| `make mutate-sql [only=nama]` | Mutation test query SQL |
| `make loadtest` | Load test k6 + rekonsiliasi ledger |
| `make lint` | golangci-lint v2.14.0 (dipin) |
| `make build` / `docker-build` | Binary ke `bin/` / image lokal |

### Environment variable penting

Semua 55 env dimuat dan divalidasi di `internal/config` saat startup; nilai salah = server menolak start (fail fast). **Wajib** = tanpa default, server tidak start bila kosong. Kombinasi yang sah tetapi berisiko dicatat sebagai WARN `konfigurasi berisiko` saat startup.

| Grup | Variabel | Default | Keterangan |
| --- | --- | --- | --- |
| Aplikasi | `APP_ENV` | `development` | `development` / `production` / `test`; production mengaktifkan aturan lebih ketat (`TRUSTED_PROXIES` wajib, callback merchant wajib https, cookie `Secure`) |
| Aplikasi | `LOG_LEVEL` | `info` | Level log zap (`debug`, `info`, `warn`, `error`) |
| Aplikasi | `PUBLIC_APP_URL` | kosong | Origin frontend untuk `checkout_url` invoice; URL absolut http(s) tanpa query |
| HTTP | `HTTP_PORT` | `8080` | Port API, 1–65535 |
| HTTP | `HTTP_READ_TIMEOUT` / `HTTP_WRITE_TIMEOUT` / `HTTP_IDLE_TIMEOUT` | `10s` / `15s` / `60s` | Timeout koneksi server HTTP |
| HTTP | `HTTP_REQUEST_TIMEOUT` | `10s` | Deadline per request; wajib < `HTTP_WRITE_TIMEOUT` |
| HTTP | `HTTP_SHUTDOWN_TIMEOUT` | `20s` | Batas menunggu request berjalan saat graceful shutdown |
| HTTP | `TRUSTED_PROXIES` | kosong | CIDR reverse proxy, dipisah koma; **wajib di production**. Kosong = IP koneksi langsung |
| Database | `DATABASE_URL` | — | **Wajib** |
| Database | `DATABASE_MIN_CONNS` / `DATABASE_MAX_CONNS` | `2` / `10` | Ukuran pool pgx; load test menunjukkan antrean terbesar ada di pool (Bab 13) |
| Redis | `REDIS_URL` | — | **Wajib**; production: pakai password (`requirepass`) |
| Auth | `JWT_SECRET` | — | **Wajib**, ≥ 32 byte (`openssl rand -base64 48`) |
| Auth | `JWT_ISSUER` | `paysim` | Klaim `iss` access token |
| Auth | `JWT_ACCESS_TTL` / `JWT_REFRESH_TTL` | `15m` / `168h` | Umur access token & sesi; refresh wajib > access |
| Webhook | `WEBHOOK_SECRET_KEY` | — | **Wajib**, base64 tepat 32 byte (AES-256); mengganti = semua merchant wajib rotate secret |
| Webhook | `WEBHOOK_TIMEOUT` | `10s` | Timeout per pengiriman, 0–30s |
| Webhook | `WEBHOOK_MAX_ATTEMPTS` | `5` | Percobaan sebelum `failed`, 1–20 |
| Webhook | `WEBHOOK_RETRY_BASE` | `30s` | Jeda retry = base·2^(n−1) ±20%; `2s` untuk demo cepat |
| Webhook | `WEBHOOK_WORKERS` / `WEBHOOK_POLL_INTERVAL` | `5` / `5s` | Concurrency pengiriman (1–50) & interval klaim outbox (≥ 1s) |
| Webhook | `WEBHOOK_ALLOW_PRIVATE_TARGETS` | `false` | `true` hanya untuk dev (merchant contoh di localhost); di production → WARN |
| Midtrans | `MIDTRANS_SERVER_KEY` | — | **Wajib**; key `SB-` ditolak bila `MIDTRANS_ENV=production` |
| Midtrans | `MIDTRANS_CLIENT_KEY` | kosong | Hanya untuk popup snap.js; alur redirect PaySim tidak memakainya |
| Midtrans | `MIDTRANS_ENV` | `sandbox` | `sandbox` / `production`, terpisah dari `APP_ENV` |
| Midtrans | `MIDTRANS_NOTIFICATION_URL` | kosong | https, harus berakhiran `/api/webhooks/midtrans` (dev: URL tunnel). Kosong → Midtrans memakai Notification URL dashboard + WARN saat startup |
| Midtrans | `MIDTRANS_FINISH_URL` | kosong | Halaman frontend setelah bayar di Snap (`/user/topups/finish`); http boleh |
| Midtrans | `MIDTRANS_TIMEOUT` | `8s` | Timeout panggilan Snap; wajib < `HTTP_REQUEST_TIMEOUT` |
| Fitur | `ENABLE_SIMULATED_TOPUP` | `false` | Top-up tanpa pembayaran (demo); di production → WARN |
| Fitur | `ENABLE_API_DOCS` | `false` | Swagger UI di `/api/docs/` |
| Idempotency | `IDEMPOTENCY_PROCESSING_TTL` / `IDEMPOTENCY_COMPLETED_TTL` | `60s` / `24h` | Umur state Idempotency-Key; processing > `HTTP_REQUEST_TIMEOUT`, completed > processing |
| Rate limit | `RATE_LIMIT_ENABLED` | `true` | `false` mematikan semua limit (load test); di production → WARN |
| Rate limit | `RATE_LIMIT_REDIS_TIMEOUT` | `250ms` | Batas tunggu Redis sebelum pindah ke limiter lokal |
| Rate limit | `RATE_LIMIT_REGISTER` | `10/1h` | Per IP; register user & merchant berbagi |
| Rate limit | `RATE_LIMIT_LOGIN` / `RATE_LIMIT_LOGIN_EMAIL` | `10/1m` / `10/15m` | Per IP (semua percobaan) / per email (hanya yang gagal) |
| Rate limit | `RATE_LIMIT_REFRESH` / `RATE_LIMIT_LOGOUT` | `30/1m` / `30/1m` | Per IP |
| Rate limit | `RATE_LIMIT_TRANSFER` / `RATE_LIMIT_CHECKOUT` | `20/1m` / `20/1m` | Per user |
| Rate limit | `RATE_LIMIT_TOPUP` / `RATE_LIMIT_TOPUP_SIMULATED` | `5/1m` / `10/1m` | Per user; tiap top-up Midtrans = satu transaksi Snap |
| Rate limit | `RATE_LIMIT_PAYMENT_CREATE` / `RATE_LIMIT_REFUND` | `60/1m` / `30/1m` | Per merchant; dua pintu (API key & dashboard) berbagi |
| Rate limit | `RATE_LIMIT_WEBHOOK_SECRET` / `RATE_LIMIT_API_KEY` / `RATE_LIMIT_MERCHANT_SETTINGS` | `5/1h` / `5/1h` / `30/1h` | Per merchant: rotasi secret, rotasi API key, ubah callback |
| Rate limit | `RATE_LIMIT_ADMIN_WRITE` | `60/1m` | Per admin, aksi tulis panel |
| Worker | `PAYMENT_EXPIRY_INTERVAL` / `PAYMENT_EXPIRY_BATCH` | `1m` / `500` | Scanner invoice kedaluwarsa (≥ 1s; batch 1–10000) |
| Observability | `METRICS_ADDR` | `127.0.0.1:9091` | Listener metrik terpisah dari API; port wajib beda dengan `HTTP_PORT` |

Format rate limit = `N/durasi`, mis. `20/1m` atau `10/15m`.

Jangan pernah membaca `os.Getenv` di luar `internal/config`, dan jangan commit file `.env`.

## 4. Peran & Autentikasi

Ada tiga role — `user`, `merchant`, `admin` — dan hak akses ditetapkan eksplisit per route; admin tidak otomatis boleh semua.

| Role | Pasangan data | Cara masuk | Bisa melakukan |
| --- | --- | --- | --- |
| `user` | 1 wallet (1:1) | Register publik, login JWT | Saldo, top-up, transfer, riwayat, bayar invoice |
| `merchant` | 1 merchant (1:1) | Register publik, login JWT (dashboard) + **API key** (Payment API) | Buat invoice, refund, kelola webhook & API key |
| `admin` | — | Hanya via CLI `cmd/admin` | Lihat seluruh transaksi, webhook, refund; aktif/nonaktifkan akun |

### Password

Argon2id (m = 19 MiB, t = 2, p = 1, format PHC). Jumlah hashing serentak dibatasi semaphore (`GOMAXPROCS`) agar banyak login sekaligus tidak menghabiskan RAM. Login dengan email tidak terdaftar tetap menjalankan Argon2 terhadap hash dummy, supaya waktu respons tidak membocorkan email mana yang ada. Aturan password: 8–128 karakter, wajib huruf dan angka. Email dinormalisasi (trim + lowercase).

### Access token & refresh token

| Token | Bentuk | Umur | Disimpan di |
| --- | --- | --- | --- |
| Access token | JWT HS256 (`sub`, `role`, `iss`, `aud`, `jti`) | 15 menit | Memori frontend, dikirim sebagai `Authorization: Bearer` |
| Refresh token | 32 byte acak, opaque | 7 hari absolut sejak login | Cookie `paysim_refresh` (`HttpOnly; Secure; SameSite=Strict; Path=/api/auth`); DB hanya menyimpan SHA-256 |

- **Rotasi**: setiap `POST /api/auth/refresh` mencabut token lama dan menerbitkan yang baru dalam satu transaksi berkunci.
- **Deteksi reuse**: token lama dipakai lagi = dianggap dicuri → seluruh sesi (family) dicabut. Karena itu frontend wajib *single-flight* refresh (satu refresh untuk semua tab, via Web Locks).
- **401 dibedakan**: `ACCESS_TOKEN_EXPIRED` (cukup refresh) vs `UNAUTHORIZED` (login ulang).
- **Logout** mencabut sesi perangkat ini (idempoten, selalu 204); **logout-all** mencabut semua sesi dan wajib access token.
- Access token tetap sah ≤ 15 menit setelah logout (konsekuensi JWT stateless). Mutasi uang menutup jendela ini dengan memeriksa status akun di dalam transaksi.

### API key merchant

Format `psk_sb_` + 32 byte base64url, tampil **sekali** saat register atau rotasi, disimpan sebagai SHA-256. Dipakai server merchant untuk Payment API: `Authorization: Bearer psk_...`. Rotasi hanya bisa dari dashboard (JWT) — API key yang bocor tidak bisa merotasi dirinya sendiri dan mengunci pemiliknya.

### RBAC

- `middleware.Auth` (verifikasi JWT, tanpa DB) → `RequireRole(...)` → rate limit → `Idempotency` → handler.
- Salah wiring selalu gagal tertutup: `RequireRole` tanpa `Auth` = 500, daftar role kosong = panic saat startup.
- `routePolicy` di `rbac_test.go` adalah kontrak hak akses seluruh API. Route baru tanpa entri kebijakan membuat test gagal.
- RBAC di frontend hanya UX (guard halaman); penegakan selalu di backend.

### Akun nonaktif

Admin dapat menonaktifkan user/merchant. Efeknya: semua refresh token dicabut, login 403, mutasi uang dengan token lama 403 `ACCOUNT_INACTIVE`. Baca saldo/riwayat tetap boleh. Uang yang sudah dibayar (settlement top-up, refund) tetap dikreditkan ke akun nonaktif — menolak berarti menghilangkan uang pemiliknya.

## 5. Fitur User (Wallet)

User punya satu wallet; saldo hanya berubah lewat empat jalur — top-up, transfer, pembayaran invoice, dan refund — dan setiap perubahan tercatat di ledger.

### Halaman frontend user

| Halaman | Path | Isi |
| --- | --- | --- |
| Dashboard | `/user` | Kartu saldo, nomor wallet (salin), riwayat transaksi dengan filter |
| Top-up | `/user/topup` (`?via=simulasi`) | Pilih Midtrans atau simulasi, preset Rp50rb–500rb |
| Status top-up | `/user/topups/:id` | Polling otomatis sampai berhasil/gagal/kedaluwarsa |
| Kembali dari Midtrans | `/user/topups/finish?order_id=...` | Mengarahkan ke halaman status |
| Transfer | `/user/transfer` | Isi → konfirmasi → ringkasan |
| Bayar invoice | `/pay/:id` | Tujuan `checkout_url` dari merchant |

### Saldo & nomor wallet

`GET /api/wallet/balance` membaca DB langsung (tanpa cache) dengan `Cache-Control: no-store`. Wallet ID (UUID) berfungsi sebagai "nomor rekening": penerima transfer dikenali lewat ID ini, bukan email, agar akun orang lain tidak bisa ditebak.

Uang di JSON selalu string desimal dua digit (`"150000.05"`), baik input maupun output. Number JSON ditolak karena JavaScript membacanya sebagai float yang tidak eksak.

### Top-up via Midtrans

1. User memilih nominal (rupiah utuh, Rp10.000–Rp10.000.000).
2. `POST /api/wallet/topup` → baris `topups` berstatus `pending` dibuat dulu, lalu Snap Midtrans dipanggil → respons berisi `redirect_url`.
3. Browser diarahkan ke halaman Snap (hanya `https:`); user membayar di sana.
4. Midtrans mengirim notifikasi ke `POST /api/webhooks/midtrans`. Signature SHA-512 diverifikasi **sebelum** menyentuh DB, nominal dicocokkan dengan DB.
5. Settlement → dalam satu transaksi: kunci `topups` → kunci wallet → kredit saldo → ledger `topup` → status `success`.
6. Halaman status melakukan polling tiap 3 detik dan berhenti 10 menit setelah `expires_at` (masa berlaku Snap 60 menit).

Saldo **tidak pernah** dinaikkan oleh klien atau oleh status di query string Midtrans — hanya oleh webhook bertanda tangan. Midtrans gagal → `502 PAYMENT_GATEWAY_ERROR`, dan frontend menawarkan top-up simulasi dengan nominal yang sama. Notifikasi duplikat dijawab 200 tanpa efek; anomali (mis. settlement untuk top-up yang sudah `failed`) dijawab 200 + log ERROR untuk rekonsiliasi.

### Top-up simulasi (demo)

Aktif hanya bila `ENABLE_SIMULATED_TOPUP=true`; bila mati, route tidak didaftarkan sama sekali (404). Frontend mengetahui statusnya dari `GET /api/config` → `features.simulated_topup`. Simulasi memakai jalur kredit yang sama dengan webhook, tercatat sebagai ledger `topup_simulated` dan ditandai badge "Mode Simulasi (demo)". Wajib header `Idempotency-Key`.

### Transfer P2P

`POST /api/wallet/transfer` dengan body `{ to_wallet_id, amount }` + header `Idempotency-Key`.

- Nominal gaya Indonesia di form: `25000`, `25.000`, `25.000,50` (koma = sen).
- Kedua wallet dikunci dalam satu transaksi dengan urutan UUID terkecil dulu (anti-deadlock).
- Ledger mendapat dua baris: `transfer_out` (pengirim) dan `transfer_in` (penerima) dengan `reference_id` yang sama.

| Kondisi | Respons |
| --- | --- |
| Sukses | `201` + `reference_id`, `balance_after` pengirim |
| Saldo kurang | `422 INSUFFICIENT_BALANCE` |
| Ke wallet sendiri | `422 SELF_TRANSFER` |
| Saldo penerima melebihi batas | `422 BALANCE_LIMIT_EXCEEDED` |
| Tujuan tidak ada **atau** nonaktif | `404 RECIPIENT_NOT_FOUND` (body identik, anti-enumerasi) |
| Pengirim nonaktif | `403 ACCOUNT_INACTIVE` |

### Riwayat transaksi

`GET /api/wallet/transactions?limit=&cursor=&type=&from=&to=`

- Keyset pagination `(created_at, id)`, terbaru dulu; `meta.next_cursor` opaque, `null` di halaman terakhir.
- `type` boleh berulang (OR); `from` inklusif dan `to` eksklusif dalam RFC3339 **dengan offset zona**.
- Setiap entri membawa `direction` dan `counterparty_wallet_id` untuk transfer.
- Frontend: "Muat lebih banyak", filter tersimpan di URL, kategori Top-up mencakup `topup` + `topup_simulated`.

### Membayar invoice (`/pay/:id`)

Pembeli membuka tautan `checkout_url` dari merchant. Bila belum login, ia login/daftar lalu dikembalikan ke halaman bayar.

- `GET /api/payments/:id` menampilkan nama merchant, nominal, deskripsi, status efektif, dan `paid_by_me`.
- `POST /api/payments/:id/pay` (Idempotency-Key wajib) mendebit wallet dan mengkredit merchant secara atomik.
- Bayar ulang oleh user yang sama (meski key baru, reload, tab lain) mengembalikan hasil sukses yang sama tanpa debit kedua.

| Kondisi | Respons |
| --- | --- |
| Sukses | `201` + `reference_id`, `balance_after` |
| Dibayar user lain / sudah di-refund | `409 PAYMENT_ALREADY_PAID` |
| Kedaluwarsa | `422 PAYMENT_EXPIRED` |
| Saldo kurang | `422 INSUFFICIENT_BALANCE` |
| Merchant nonaktif | `422 MERCHANT_INACTIVE` |
| Invoice tidak ada | `404 PAYMENT_NOT_FOUND` |

## 6. Fitur Merchant

Merchant menagih pelanggan lewat invoice (payment request), menerima uang ke saldo merchant, bisa me-refund, dan diberi tahu lewat webhook bertanda tangan. Semua bisa dilakukan dari dashboard browser maupun dari server merchant lewat API key.

### Register merchant

`POST /api/auth/register/merchant` dengan email, password, nama bisnis, dan `callback_url`. Respons menampilkan **API key** dan **webhook secret** sekali saja (`no-store`); frontend menahan tombol lanjut sampai merchant mencentang "sudah menyimpan". Callback boleh `http` kecuali di production.

### Dua pintu, satu usecase

| Aksi | Payment API (server merchant, API key) | Dashboard (browser, JWT) |
| --- | --- | --- |
| Buat invoice | `POST /api/payments` | `POST /api/merchant/payments` |
| Refund | `POST /api/payments/:id/refund` | `POST /api/merchant/payments/:id/refund` |

Kedua pintu menghasilkan identitas (`Principal`) yang sama, sehingga kuota rate limit dan scope Idempotency-Key dibagi: pindah pintu tidak menambah kuota, dan retry lewat pintu lain menjadi replay.

### Membuat invoice

Body: `{ amount, description?, callback_url?, expires_in? }` + `Idempotency-Key`.

- `expires_in` dalam detik, 300 (5 menit) sampai 604800 (7 hari); default 24 jam. Dashboard menawarkan pilihan tetap 15 menit / 1 jam / 24 jam / 3 hari / 7 hari.
- `callback_url` opsional untuk mengganti callback default khusus invoice ini.
- Respons `201` berisi `payment_id`, `status: pending`, `expires_at`, dan **`checkout_url`** = `PUBLIC_APP_URL/pay/{id}` — tautan yang dibagikan ke pelanggan.

### Siklus status invoice

&#91;embedded content: siklus status invoice · 4 status\]

`refunded` hanya bisa dicapai dari `paid`, dan `expired` hanya dari `pending`.

### Refund

Body opsional `{ reason? }` (≤ 255 karakter) + `Idempotency-Key`. Refund diproses **sinkron dalam satu transaksi**: kunci invoice → wallet pembayar → merchant, debit merchant, kredit pembayar, ledger `refund_out`/`refund_in`, invoice `refunded`, dan event webhook.

| Kondisi | Respons |
| --- | --- |
| Sukses | `201`, `status: succeeded` |
| Saldo merchant kurang | `201`, `status: failed`, `failure_code: insufficient_merchant_balance` (tercatat + webhook `refund.failed`) |
| Saldo pembayar melebihi batas | `201`, `status: failed`, `failure_code: wallet_balance_limit` |
| Invoice tidak ada / milik merchant lain | `404 PAYMENT_NOT_FOUND` (body identik, anti-IDOR) |
| Sudah di-refund | `409 PAYMENT_ALREADY_REFUNDED` |
| Belum dibayar / kedaluwarsa | `422 PAYMENT_NOT_REFUNDABLE` |

Bedanya: 4xx = permintaan ditolak tanpa jejak; `201 failed` = refund dicoba, tercatat untuk audit, dan boleh dicoba lagi dengan key baru setelah saldo cukup.

### Webhook ke merchant

Event: `payment.succeeded`, `refund.succeeded`, `refund.failed`. Dikirim POST JSON ke `callback_url` invoice dengan header:

- `PaySim-Event-Id` — ID unik event; pakai untuk dedupe (pengiriman *at-least-once*).
- `PaySim-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>." + body)>`.

Cara verifikasi di sisi merchant: ambil `t` dan `v1`, hitung HMAC-SHA256 dari `t + "." + body mentah` dengan webhook secret, bandingkan constant-time, dan tolak bila `t` berselisih lebih dari 5 menit dari jam sekarang. Contoh envelope:

```json
{ "id": "...", "type": "payment.succeeded", "created_at": "...",
  "data": { "payment_id": "...", "merchant_id": "...", "amount": "15000.00",
            "currency": "IDR", "status": "paid", "description": null,
            "paid_at": "...", "reference_id": "..." } }
```

Respons 2xx = terkirim. Selain itu diulang dengan jeda 30 dtk, 1 mnt, 2 mnt, 4 mnt (±20% jitter); setelah 5 percobaan status menjadi `failed`. Redirect tidak diikuti, dan target ke IP privat/loopback/metadata cloud diblokir (SSRF).

### Pengaturan & dashboard merchant

| Fitur | Endpoint | Catatan |
| --- | --- | --- |
| Profil & saldo | `GET /api/merchant/profile` | Saldo, callback, status secret webhook |
| Daftar invoice | `GET /api/merchant/payments` | Keyset, status efektif, status webhook terakhir per invoice |
| Riwayat refund | `GET /api/merchant/refunds` | Termasuk refund `failed` + alasan |
| Ubah callback default | `PATCH /api/merchant/callback-url` | Hanya berlaku untuk invoice baru |
| Rotasi webhook secret | `POST /api/merchant/webhook-secret/rotate` | Secret lama langsung tidak berlaku; 5/jam |
| Rotasi API key | `POST /api/merchant/api-key/rotate` | Hanya JWT; key lama langsung 401; 5/jam |

Di dashboard (`/merchant`): kartu saldo, form buat invoice → tautan bayar untuk disalin, daftar invoice dengan tombol refund untuk invoice `paid` (konfirmasi inline + alasan), riwayat refund, dan panel rotasi kredensial.

## 7. Fitur Admin

Admin adalah operator: membaca seluruh ledger, memantau webhook, mengirim ulang webhook gagal, dan mengaktif/nonaktifkan akun. Akun admin hanya dibuat lewat CLI agar tidak ada celah eskalasi hak lewat register publik.

| Halaman | Path frontend | Endpoint | Fungsi |
| --- | --- | --- | --- |
| Transaksi | `/admin` | `GET /api/admin/transactions` | Seluruh ledger + pemilik (wallet/merchant, email); filter tipe, `wallet_id`/`merchant_id`, rentang tanggal |
| Webhook | `/admin/webhooks` | `GET /api/admin/webhooks` | Event + nama merchant, status, `attempt_count`, `last_error`, kode HTTP (tanpa payload) |
| Kirim ulang | tombol di halaman Webhook | `POST /api/admin/webhooks/:id/retry` | Hanya event `failed`; lainnya `409 WEBHOOK_NOT_RETRYABLE` |
| Refund | `/admin/refunds` | `GET /api/admin/refunds` | Semua refund, filter status/merchant |
| Akun | `/admin/users` | `GET /api/admin/users`, `PATCH /api/admin/users/:id/status` | Cari email, filter role, saldo, aktif/nonaktifkan |

Catatan perilaku:

- **Kirim ulang** tidak mengirim langsung dari request admin; event dijadwalkan ulang (`retrying`, `next_retry_at = now`) lalu worker membangun tanda tangan baru dan menjaga proteksi SSRF. `attempt_count` tidak di-reset, jadi satu klik = satu percobaan tambahan.
- **Nonaktifkan akun** berjalan dalam satu transaksi: kunci user → set `is_active=false` → cabut semua refresh token. Akun admin dilindungi (`422 ADMIN_ACCOUNT_PROTECTED`). Setiap perubahan dicatat log INFO berisi `admin_id`, `target_id`, `is_active`.
- Halaman webhook me-refresh otomatis tiap 5 detik hanya selama ada event `pending`/`retrying`.
- Semua filter disimpan di URL, sehingga tampilan bisa dibagikan sebagai tautan.
- Rate limit tulis admin: 60/menit; endpoint baca tidak dibatasi.

## 8. Alur Penggunaan & Simulasi

Bab ini adalah naskah demo: enam skenario berurutan (A–F) yang memakai tiga tokoh, dan setiap kasus menyebut langkah, lewat UI atau curl, beserta hasil yang wajib terlihat. Jalankan berurutan karena skenario berikutnya memakai data skenario sebelumnya.

### Tokoh

| Tokoh | Role | Email contoh | Dipakai di |
| --- | --- | --- | --- |
| Budi | user (pembeli) | `budi@demo.test` | A–F |
| Sari | user (penerima transfer) | `sari@demo.test` | C, D |
| Toko Kopi | merchant | `kopi@demo.test` | D–F |
| Admin | admin | `admin@demo.test` (CLI) | F |

### Persiapan

1. Backend jalan (`make run`) dengan `.env.example` dev: `ENABLE_SIMULATED_TOPUP=true`, `WEBHOOK_ALLOW_PRIVATE_TARGETS=true`, `RATE_LIMIT_ENABLED=true`.
2. Frontend jalan (`npm run dev`) di `http://localhost:5173`.
3. Penerima webhook palsu untuk Toko Kopi, mencetak setiap request yang masuk:

```bash
python3 -c '
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        print(self.headers.get("PaySim-Event-Id"), self.headers.get("PaySim-Signature"), body.decode())
        self.send_response(200); self.end_headers()
http.server.HTTPServer(("127.0.0.1", 9000), H).serve_forever()'
```

4. Variabel shell yang dipakai semua contoh curl:

```bash
B=http://localhost:8080/api
J='Content-Type: application/json'
key() { uuidgen; }   # Idempotency-Key baru
```

Setiap kasus ditulis dalam format **Langkah → Hasil yang diharapkan**. Status HTTP dan `error.code` adalah kontrak; angka saldo mengikuti nominal contoh.

### Gambaran alur end-to-end

Urutan uang dalam demo: Budi top-up → Budi transfer ke Sari → Toko Kopi membuat invoice → Budi membayar → webhook `payment.succeeded` → Toko Kopi me-refund → webhook `refund.succeeded` → admin memeriksa ledger.

| Langkah | Saldo Budi | Saldo Sari | Saldo Toko Kopi |
| --- | --- | --- | --- |
| Awal | 0,00 | 0,00 | 0,00 |
| B1 top-up simulasi Rp100.000 | 100.000,00 | 0,00 | 0,00 |
| C1 transfer Rp25.000,50 ke Sari | 74.999,50 | 25.000,50 | 0,00 |
| D2 bayar invoice Rp15.000 | 59.999,50 | 25.000,50 | 15.000,00 |
| E1 refund invoice | 74.999,50 | 25.000,50 | 0,00 |

Total uang di sistem selalu sama dengan total top-up (Rp100.000) — cara cepat memeriksa tidak ada uang yang hilang atau tercipta.

### Skenario A — Akun & sesi

**A1. Register user (jalur sukses).** UI: `/register` → isi email + password → Daftar. Hasil: login otomatis dan masuk ke `/user`.

```bash
curl -si $B/auth/register -H "$J" -d '{"email":"budi@demo.test","password":"Rahasia123"}'   # 201
curl -si $B/auth/register -H "$J" -d '{"email":"sari@demo.test","password":"Rahasia123"}'   # 201
```

**A2. Register merchant.** UI: `/register?as=merchant` → email, password, nama bisnis "Toko Kopi", callback `http://127.0.0.1:9000/webhook`. Hasil: layar menampilkan API key `psk_sb_...` dan webhook secret `whsec_...` **sekali**; tombol lanjut aktif setelah centang "sudah menyimpan". Simpan keduanya:

```bash
curl -s $B/auth/register/merchant -H "$J" -d '{"email":"kopi@demo.test","password":"Rahasia123","business_name":"Toko Kopi","callback_url":"http://127.0.0.1:9000/webhook"}'
APIKEY=psk_sb_...   # dari respons
WHSEC=whsec_...     # dari respons
```

**A3. Login dan simpan token.** Cookie refresh disimpan di file (`-c`), seperti browser:

```bash
login() { curl -s -c "/tmp/$1.jar" $B/auth/login -H "$J" -d "{\"email\":\"$1@demo.test\",\"password\":\"Rahasia123\"}" | jq -r .access_token; }
BUDI=$(login budi); SARI=$(login sari); KOPI=$(login kopi)
curl -s $B/auth/me -H "Authorization: Bearer $BUDI"            # role user
```

**Kasus gagal akun & login**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| A4 | Register `Budi@Demo.test` (huruf besar) | `409 EMAIL_ALREADY_EXISTS` — email dinormalisasi lowercase |
| A5 | Register password `abcdefgh` (tanpa angka) | `400 VALIDATION_ERROR`, pesan di field password |
| A6 | Login password salah | `401 INVALID_CREDENTIALS`, pesan generik; UI mengosongkan password |
| A7 | Login email yang tidak terdaftar | `401 INVALID_CREDENTIALS` — body dan waktu respons sama dengan A6 |
| A8 | Budi membuka `/merchant` atau `/admin` | UI "Akses ditolak"; API `403 FORBIDDEN` |
| A9 | Panggil endpoint user tanpa header Authorization | `401 UNAUTHORIZED` + `WWW-Authenticate` |

**Kasus sesi (refresh token)**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| A10 | Refresh normal: `curl -s -b /tmp/budi.jar -c /tmp/budi.jar -X POST $B/auth/refresh` | `200` + access token baru, cookie berganti |
| A11 | Simpan cookie lama sebelum A10, lalu kirim lagi setelah A10 | `401 TOKEN_REUSED`; seluruh sesi Budi dicabut, cookie terbaru ikut mati |
| A12 | Tunggu 15 menit, panggil `/auth/me` dengan token lama | `401 ACCESS_TOKEN_EXPIRED` (curl). UI me-refresh lebih dulu sebelum request bila token tersisa < 30 dtk, sehingga 401 jarang terlihat; bila tetap 401, UI refresh lalu mengulang request sekali |
| A13 | Reload halaman di browser | Sesi pulih dari cookie tanpa login ulang |
| A14 | Buka dua tab, biarkan token kedaluwarsa | Tiap tab menyimpan sesinya di memori, jadi tiap tab refresh sekali, berurutan lewat Web Locks: tab berikutnya memakai cookie hasil rotasi tab sebelumnya. Semua `200`, tanpa `TOKEN_REUSED`, kedua tab tetap login. Refresh tidak memakai timer: ia terjadi di request berikutnya bila token tersisa < 30 dtk |
| A15 | Logout, lalu refresh dengan cookie yang sama | Logout `204`; refresh `401` |
| A16 | `POST /auth/logout-all` dari perangkat lain | Semua sesi Budi dicabut; access token lama masih sah ≤ 15 menit |

Setelah A11 dan A15, login ulang Budi (`BUDI=$(login budi)`) sebelum lanjut ke Skenario B.

### Skenario B — Top-up

**B1. Top-up simulasi Rp100.000 (jalur sukses).** UI: dashboard Budi → "Top-up Simulasi" → `100.000` → Top-up. Hasil: halaman status "Berhasil" + badge "Mode Simulasi (demo)"; saldo Rp100.000; riwayat berisi `topup_simulated`.

```bash
K=$(key)
curl -si $B/wallet/topup/simulated -H "Authorization: Bearer $BUDI" -H "$J" -H "Idempotency-Key: $K" -d '{"amount":"100000"}'   # 201
curl -s $B/wallet/balance -H "Authorization: Bearer $BUDI"                                                                  # 100000.00
```

**B2. Top-up via Midtrans Sandbox.** UI: "Top-up Saldo" → `50.000` → diarahkan ke Snap sandbox → bayar dengan simulator Midtrans → kembali ke `/user/topups/finish` → halaman status "Menunggu pembayaran" lalu berubah "Berhasil" tanpa reload (polling 3 dtk). Syarat: `MIDTRANS_NOTIFICATION_URL` berisi URL tunnel (ngrok/cloudflared) agar notifikasi sampai ke laptop.

**B3. Mensimulasikan notifikasi Midtrans tanpa browser.** Buat top-up, lalu kirim notifikasi settlement bertanda tangan sendiri (muat dulu server key ke shell: `set -a; . ./.env; set +a`):

```bash
OID=$(curl -s $B/wallet/topup -H "Authorization: Bearer $BUDI" -H "$J" -d '{"amount":"50000"}' | jq -r .data.order_id)
SIG=$(printf '%s' "${OID}20050000.00${MIDTRANS_SERVER_KEY}" | sha512sum | cut -d' ' -f1)
curl -si $B/webhooks/midtrans -H "$J" -d "{\"order_id\":\"$OID\",\"status_code\":\"200\",\"gross_amount\":\"50000.00\",\"transaction_status\":\"settlement\",\"fraud_status\":\"accept\",\"signature_key\":\"$SIG\"}"
```

Hasil: `200`, top-up `success`, saldo +50.000, satu entri ledger `topup`. (Untuk mengikuti tabel saldo demo, lewati B2/B3 atau kurangi angkanya dari perhitungan.)

**Kasus top-up**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| B4 | Simulasi `5000` (di bawah minimum) | `400 VALIDATION_ERROR` — batas Rp10.000–Rp10.000.000 |
| B5 | Simulasi `50000.50` | `400 VALIDATION_ERROR` — top-up wajib rupiah utuh |
| B6 | `amount` dikirim sebagai number `100000` | `400` — uang wajib string |
| B7 | Simulasi tanpa header `Idempotency-Key` | `400 VALIDATION_ERROR` |
| B8 | Ulang B1 dengan key `$K` yang sama | `201` dengan header `Idempotent-Replayed: true`; saldo **tidak** bertambah lagi |
| B9 | Key `$K` yang sama, nominal `200000` | `422 IDEMPOTENCY_KEY_REUSED` |
| B10 | B3 dikirim ulang 20× | Semua `200`; saldo bertambah tepat sekali |
| B11 | B3 dengan signature salah | `401 INVALID_SIGNATURE`; DB tidak disentuh |
| B12 | B3 dengan `gross_amount` beda dari DB (signature dihitung ulang) | `200` + log ERROR (anomali), saldo tidak berubah |
| B13 | B3 dengan `order_id` asing | `404 TOPUP_NOT_FOUND` |
| B14 | B3 dengan `transaction_status` `expire` | Top-up `expired`, saldo tetap |
| B15 | Kirim `settlement` untuk top-up yang sudah `expired` | `200` + log ERROR untuk rekonsiliasi; tidak ada kredit |
| B16 | `ENABLE_SIMULATED_TOPUP=false` lalu restart | Tombol simulasi hilang; endpoint `404` |
| B17 | `MIDTRANS_SERVER_KEY` salah lalu top-up Midtrans | `502 PAYMENT_GATEWAY_ERROR`; UI menawarkan simulasi dengan nominal sama |
| B18 | Budi membuka `/user/topups/<id milik Sari>` | "Top-up tidak ditemukan" (`404`, anti-IDOR) |

### Skenario C — Transfer P2P

**C1. Budi transfer Rp25.000,50 ke Sari (jalur sukses).** Sari menyalin nomor wallet dari dashboard-nya. UI Budi: "Transfer" → tempel wallet Sari → `25.000,50` → Lanjut → layar konfirmasi (isian terkunci) → Kirim. Hasil: ringkasan dengan `reference_id` dan saldo akhir Rp74.999,50; riwayat Budi "Transfer ke …", riwayat Sari "Transfer dari …".

```bash
SARI_W=$(curl -s $B/wallet/balance -H "Authorization: Bearer $SARI" | jq -r .data.wallet_id)
BUDI_W=$(curl -s $B/wallet/balance -H "Authorization: Bearer $BUDI" | jq -r .data.wallet_id)
K=$(key)
curl -si $B/wallet/transfer -H "Authorization: Bearer $BUDI" -H "$J" -H "Idempotency-Key: $K" \
  -d "{\"to_wallet_id\":\"$SARI_W\",\"amount\":\"25000.50\"}"   # 201, balance_after 74999.50
```

**Kasus validasi & aturan bisnis**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| C2 | Transfer ke `$BUDI_W` (wallet sendiri) | UI menolak tanpa request; API `422 SELF_TRANSFER` |
| C3 | Transfer `999999` (melebihi saldo) | `422 INSUFFICIENT_BALANCE`, pesan di field nominal; saldo tetap |
| C4 | Transfer ke UUID acak | `404 RECIPIENT_NOT_FOUND` di field tujuan |
| C5 | Transfer ke wallet milik akun nonaktif (setelah F1) | `404 RECIPIENT_NOT_FOUND` — body identik dengan C4 |
| C6 | `to_wallet_id` bukan UUID | `400 BAD_REQUEST`; UI sudah menolak sebelum kirim |
| C7 | Nominal `0`, negatif, atau 3 digit sen `1.005` | `400 VALIDATION_ERROR` |
| C8 | Di form: `25000.50` (titik sebagai desimal) | Ditolak — gaya Indonesia: titik = ribuan, koma = sen |
| C9 | Wallet ID ditulis huruf besar | Diterima (dinormalisasi lowercase) |

**Kasus retry & idempotency**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| C10 | Ulang C1 dengan key `$K` yang sama | `201` byte-identik + `Idempotent-Replayed: true`; tidak ada debit kedua |
| C11 | Key `$K`, nominal `1000` | `422 IDEMPOTENCY_KEY_REUSED` |
| C12 | 20 request serentak key sama: `seq 20 \| xargs -P20 -I{} curl ...` | Satu `201`, sisanya `409 IDEMPOTENCY_IN_PROGRESS` atau replay `201`; Budi didebit sekali. Butuh jatah rate limit transfer yang masih penuh (20/menit): setelah kasus C lain, sebagian akan `429` |
| C13 | Hapus state Redis (`redis-cli DEL idempotency:*` untuk key itu), ulang C1 | `201` identik dari backstop DB; tetap satu `transfer_out` |
| C14 | Setelah C3 (422), isi saldo, lalu tekan Kirim lagi di UI | UI membuat key baru (422 adalah hasil final) dan transfer berhasil |
| C15 | Matikan backend saat konfirmasi, tekan Kirim, nyalakan lagi, Kirim ulang | Key lama dipakai ulang (hasil belum pasti) — tidak ada transfer ganda |

**Kasus konkurensi** (bukti locking, bisa diulang dengan `make loadtest`)

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| C16 | Saldo Sari 25.000,50; 30 transfer Rp1.000 serentak ke Budi, key berbeda | 25×`201` + 5×`422`; saldo Sari 0,50, tidak pernah negatif |
| C17 | 50 transfer Budi→Sari ∥ 50 Sari→Budi serentak | Semua `201`, tanpa deadlock; total saldo keduanya tetap. Kedua akun wajib bersaldo cukup — langsung setelah C16 (saldo 0,50) sebagian `422 INSUFFICIENT_BALANCE` |

Rate limit transfer 20/menit per user: request ke-21 dalam semenit → `429` (lihat F12). C16–C17 mengubah saldo, jadi jalankan pada akun terpisah agar tabel saldo demo tetap berlaku, dan nyalakan server dengan `RATE_LIMIT_ENABLED=false`.

### Skenario D — Invoice & pembayaran

**D1. Toko Kopi membuat invoice Rp15.000.** Dua cara, hasilnya sama:

- UI merchant: `/merchant` → form "Buat invoice" → `15.000`, deskripsi "Kopi susu", masa berlaku 1 jam → Buat → tautan bayar tampil, tombol salin.
- Payment API (server merchant):

```bash
PAY=$(curl -s $B/payments -H "Authorization: Bearer $APIKEY" -H "$J" -H "Idempotency-Key: $(key)" \
  -d '{"amount":"15000.00","description":"Kopi susu","expires_in":3600}')
PID=$(echo "$PAY" | jq -r .data.payment_id); echo "$PAY" | jq -r .data.checkout_url
# http://localhost:5173/pay/<PID>, status pending
```

**D2. Budi membayar (jalur sukses).** Buka `checkout_url` di browser. Belum login → halaman login → setelah login kembali ke `/pay/<PID>` → terlihat "Toko Kopi", Rp15.000, "Kopi susu" → Bayar. Hasil: ringkasan lunas, saldo Budi Rp59.999,50; dashboard merchant menunjukkan invoice `paid` dan saldo Rp15.000; penerima webhook mencetak `payment.succeeded`.

```bash
curl -s $B/payments/$PID -H "Authorization: Bearer $BUDI"                                   # status pending, paid_by_me false
curl -si -X POST $B/payments/$PID/pay -H "Authorization: Bearer $BUDI" -H "Idempotency-Key: $(key)"   # 201
```

**Kasus membuat invoice**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| D3 | Kirim D1 lewat API key, lalu key sama lewat dashboard (`POST /merchant/payments` dengan JWT Kopi) | Replay `201` — satu invoice saja; kedua pintu berbagi scope |
| D4 | `expires_in: 60` | `400 VALIDATION_ERROR` (minimal 300 detik) |
| D5 | `callback_url: "ftp://x"` | `400 VALIDATION_ERROR` |
| D6 | API key palsu `psk_sb_xxx` | `401 UNAUTHORIZED` + `WWW-Authenticate` |
| D7 | JWT Kopi ke `POST /payments` (pintu API key) | `401` — Payment API hanya menerima API key |
| D8 | JWT Budi ke `POST /merchant/payments` | `403 FORBIDDEN` |
| D9 | Rotasi API key di dashboard, lalu pakai key lama | Key lama `401`, key baru `201` |

**Kasus membayar**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| D10 | Budi menekan Bayar lagi / reload / tab lain dengan key baru | `201` identik dengan pembayaran pertama; UI "Sudah kamu bayar"; tidak ada debit kedua |
| D11 | Sari membuka dan membayar invoice yang sama | UI "Invoice sudah dibayar"; API `409 PAYMENT_ALREADY_PAID` |
| D12 | Invoice baru Rp999.999, Budi membuka | Peringatan saldo kurang, tombol nonaktif; API `422 INSUFFICIENT_BALANCE` |
| D13 | Invoice baru `expires_in: 300`, tunggu 5 menit, bayar | UI status kedaluwarsa; API `422 PAYMENT_EXPIRED`; dalam ≤ 1 menit scanner menandai `expired` di daftar merchant |
| D14 | Key yang sama dipakai untuk invoice lain | `422 IDEMPOTENCY_KEY_REUSED` (fingerprint memuat id di path) |
| D15 | `/pay/<UUID acak>` | "Invoice tidak ditemukan" (`404 PAYMENT_NOT_FOUND`) |
| D16 | Akun Toko Kopi dinonaktifkan admin, Budi membayar invoice pending | `422 MERCHANT_INACTIVE` |
| D17 | Toko Kopi login lalu membuka `/pay/<PID>` | UI "Akses ditolak" (halaman bayar khusus role user) |
| D18 | 20 user berbeda membayar satu invoice serentak | Tepat satu `201`, 19×`409`; merchant dikredit sekali |
| D19 | Pembeli baru tanpa akun: dari login klik Daftar | Setelah daftar, login otomatis lalu kembali ke `/pay/<PID>` |

### Skenario E — Refund & webhook

**E1. Toko Kopi me-refund invoice D2 (jalur sukses).** UI: daftar invoice → tombol "Refund" pada invoice `paid` → isi alasan "Stok habis" → Konfirmasi. Hasil: refund `succeeded`; invoice `refunded`; saldo Budi kembali Rp74.999,50 dan saldo Toko Kopi Rp0; penerima webhook mencetak `refund.succeeded`; riwayat refund merchant berisi satu baris.

```bash
curl -si $B/payments/$PID/refund -H "Authorization: Bearer $APIKEY" -H "$J" -H "Idempotency-Key: $(key)" \
  -d '{"reason":"Stok habis"}'   # 201, status succeeded
```

**E2. Memverifikasi tanda tangan webhook** (yang wajib dilakukan server merchant). Ambil header `PaySim-Signature` dan body mentah dari output penerima webhook:

```bash
SIGHDR='t=1792750000,v1=ab12...'; BODY='{"id":"...",...}'
T=${SIGHDR#t=}; T=${T%%,*}; V1=${SIGHDR#*v1=}
printf '%s.%s' "$T" "$BODY" | openssl dgst -sha256 -hmac "$WHSEC" | awk '{print $2}'   # harus sama dengan $V1
```

Tolak bila tidak sama, atau bila `t` berselisih lebih dari 5 menit dari jam sekarang. Simpan `PaySim-Event-Id` untuk dedupe karena event bisa terkirim lebih dari sekali.

**Kasus refund**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| E3 | Refund invoice yang sama lagi (key baru, via dashboard) | `409 PAYMENT_ALREADY_REFUNDED` |
| E4 | Ulang E1 dengan key yang sama | Replay `201` identik; tidak ada refund kedua |
| E5 | Refund invoice yang masih `pending` / `expired` | `422 PAYMENT_NOT_REFUNDABLE`; tidak ada baris refund |
| E6 | Refund invoice milik merchant lain | `404 PAYMENT_NOT_FOUND` — identik dengan invoice tidak ada |
| E7 | Saldo merchant selalu sama dengan jumlah invoice `paid` yang belum di-refund (tidak ada penarikan), jadi kondisi ini **tidak bisa dibuat lewat API**. Untuk demo: catat saldo Toko Kopi, `UPDATE merchants SET balance = 0` di DB, refund satu invoice `paid`, lalu kembalikan saldonya (refund `failed` tidak mengubah saldo, jadi rekonsiliasi tetap cocok) | `201` dengan `status: failed`, `failure_code: insufficient_merchant_balance`; invoice tetap `paid`; webhook `refund.failed` |
| E8 | Setelah saldo merchant cukup lagi, refund E7 dengan key baru | `201 succeeded` |
| E9 | Alasan > 255 karakter | `400 VALIDATION_ERROR` |
| E10 | 20 refund serentak untuk satu invoice (key berbeda) | Tepat satu `201 succeeded`, 19×`409`; satu webhook |
| E11 | Akun Budi dinonaktifkan, lalu Toko Kopi me-refund invoice Budi | Tetap `201 succeeded` — uang milik pembayar tetap dikembalikan |

**Kasus pengiriman webhook**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| E12 | Matikan penerima webhook, lalu jalankan D1–D2 lagi | Status webhook di daftar invoice `retrying`; percobaan ulang ±30 dtk, 1 mnt, 2 mnt, 4 mnt |
| E13 | Nyalakan penerima sebelum percobaan ke-5 | Event terkirim, status `delivered`, `PaySim-Event-Id` sama dengan percobaan sebelumnya |
| E14 | Biarkan penerima mati sampai 5 percobaan | Status `failed`; muncul di `/admin/webhooks` (lanjut ke F4) |
| E15 | Penerima membalas `302` (redirect) | Redirect tidak diikuti, dihitung gagal lalu di-retry |
| E16 | `WEBHOOK_ALLOW_PRIVATE_TARGETS=false`, callback `127.0.0.1` / `169.254.169.254` | `failed` di percobaan 1 tanpa koneksi keluar (proteksi SSRF) |
| E17 | Rotasi webhook secret di dashboard, lalu verifikasi event baru dengan secret lama | Verifikasi gagal; dengan secret baru berhasil |
| E18 | Ubah callback default di dashboard, buat invoice baru | Webhook invoice baru ke URL baru; invoice lama tetap ke URL lamanya |

Untuk mempercepat E12–E14 saat demo, jalankan server dengan `WEBHOOK_RETRY_BASE=2s`.

### Skenario F — Admin, ketahanan & keamanan

**Persiapan admin:**

```bash
printf '%s\n' 'Rahasia123' | go run ./cmd/admin -email admin@demo.test
ADM=$(login admin)
```

**Kasus admin**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| F1 | `/admin/users` → cari `budi` → Nonaktifkan → konfirmasi | Budi `nonaktif`; semua sesinya dicabut; log INFO berisi `admin_id`, `target_id` |
| F2 | Setelah F1: Budi refresh, login, dan transfer dengan token lama | Refresh `401`; login `403 ACCOUNT_INACTIVE`; transfer `403 ACCOUNT_INACTIVE`; baca saldo tetap `200` |
| F3 | Aktifkan Budi kembali | Login `200`; semua fitur normal |
| F4 | `/admin/webhooks` filter `failed` → "Kirim ulang" (penerima sudah hidup) | Event terkirim ±0,1 dtk, status `delivered`, `attempt_count` +1, signature sah |
| F5 | "Kirim ulang" event yang sudah `delivered` | `409 WEBHOOK_NOT_RETRYABLE` |
| F6 | `/admin` (Transaksi) → klik email Toko Kopi | Hanya ledger merchant: `payment_in`, `refund_out`; chip filter bisa dihapus |
| F7 | Coba nonaktifkan akun admin | Tombol "Dilindungi"; API `422 ADMIN_ACCOUNT_PROTECTED` |
| F8 | `/admin/refunds` filter `failed` | Refund E7 tampil bersama `failure_code` |
| F9 | Budi membuka `/admin` | "Akses ditolak"; API `403 FORBIDDEN` |

**Kasus rate limit**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| F10 | 11× login dari IP yang sama dalam 1 menit | Ke-11 `429 RATE_LIMITED` + `Retry-After`; UI hitung mundur, tombol ditahan |
| F11 | 10× password salah untuk Budi, lalu password benar | `429` walau password benar (10 gagal / 15 menit per email) |
| F12 | 21× transfer dalam 1 menit | 20×`201` + `429`; key Idempotency tidak terpakai oleh request yang kena 429 |
| F13 | 6× top-up Midtrans dalam 1 menit | 5×`201` + `429` |
| F14 | 11× register dari satu IP dalam 1 jam | Ke-11 `429` (reset di dev: hapus key `ratelimit:*` di Redis) |

**Kasus ketahanan (Redis & database)**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| F15 | `docker pause paysim-redis`, lalu transfer | `503` dalam ±2 dtk (Idempotency fail closed); saldo tidak berubah |
| F16 | Redis masih di-pause, login | Tetap bisa login; rate limit pindah ke limiter lokal (metrik `paysim_ratelimit_store_degraded 1` di `127.0.0.1:9091/metrics`, satu log ERROR) |
| F17 | Redis masih di-pause, `GET /health/ready` | `503` dalam 2 dtk |
| F18 | `docker unpause paysim-redis` | Health `200`; satu log INFO pulih; transfer normal |
| F19 | `docker stop paysim-postgres`, lalu panggil saldo | `500`; `/health/ready` `503`; `/health/live` tetap `200` |
| F20 | `Ctrl+C` pada `make run` | Log `shutdown signal received`, `server stopped gracefully`, lalu `worker stopped` untuk kedua job; exit 0 |

**Kasus keamanan lain**

| # | Langkah | Hasil yang diharapkan |
| --- | --- | --- |
| F21 | Kirim `X-Forwarded-For: 1.2.3.4` tanpa proxy tepercaya | Diabaikan; rate limit tetap memakai IP koneksi |
| F22 | `GET :8080/metrics` | `404`; metrik hanya di `127.0.0.1:9091` |
| F23 | Baca cookie `paysim_refresh` dari console browser (`document.cookie`) | Tidak terlihat (HttpOnly) |
| F24 | `ENABLE_API_DOCS=false`, buka `/api/docs/` | `404` |

### Penutup demo: rekonsiliasi

Setelah semua skenario, buktikan saldo = jumlah ledger untuk setiap wallet. Jalankan di DB bersih, atau tambahkan `JOIN users u ON u.id = w.user_id WHERE u.email LIKE '%@demo.test'`: DB dev yang pernah dipakai mutation test atau diedit manual bisa berisi baris lama yang tidak cocok.

```sql
-- docker exec -it paysim-postgres psql -U paysim -d paysim
SELECT w.id, w.balance, COALESCE(SUM(CASE WHEN t.type IN ('topup','topup_simulated','transfer_in','refund_in') THEN t.amount ELSE -t.amount END), 0) AS ledger
FROM wallets w LEFT JOIN transactions t ON t.wallet_id = w.id
GROUP BY w.id, w.balance HAVING w.balance <> COALESCE(SUM(CASE WHEN t.type IN ('topup','topup_simulated','transfer_in','refund_in') THEN t.amount ELSE -t.amount END), 0);
-- hasil yang diharapkan: 0 baris
```

**Status verifikasi (2026-10-23):** semua kasus API A–F dijalankan sekali lewat curl ke server lokal, hasilnya 185 pemeriksaan otomatis lulus tanpa satu pun gagal. 35 wallet demo cocok dengan ledger-nya, dan total saldo sama dengan total top-up. Putaran UI (Chrome headless + Vite, 31 pemeriksaan, 0 gagal) mencakup A1, A2, A6, A8, A13, A14, B1, B2, C1, C2, C8, C9, C14, C15, D1, D2, D10, D11, D12, D17, D19, E1, F1, F3, F4, F6, F7, F10 dan F23. Untuk B2, redirect ke Snap sandbox dan halaman finish sudah diuji, tetapi pembayaran di simulator Midtrans diganti notifikasi settlement bertanda tangan karena tidak ada tunnel.

## 9. Referensi API

API memiliki 37 route di bawah `/api`; kontrak lengkap (body, contoh, kode error) ada di Swagger UI `/api/docs/` dan spec `/api/docs/openapi.json`, yang dikunci test agar selalu sama dengan router.

### Format respons

- Sukses resource: `{ "data": ... }`; daftar: `{ "data": [...], "meta": { "next_cursor": "..." | null } }`.
- Endpoint auth (`login`, `refresh`, register) memakai bentuk OAuth2-like / objek langsung, tanpa envelope.
- Error selalu: `{ "error": { "code": "KODE_ERROR", "message": "Pesan" } }`.
- Uang = string desimal dua digit; waktu = RFC3339 UTC; setiap respons membawa `X-Request-ID`.
- Data finansial dikirim dengan `Cache-Control: no-store`.

### Kode status

| Status | Arti | Contoh `code` |
| --- | --- | --- |
| 400 | Input tidak valid / header wajib kosong | `VALIDATION_ERROR`, `BAD_REQUEST` |
| 401 | Token salah atau kedaluwarsa | `UNAUTHORIZED`, `INVALID_CREDENTIALS`, `ACCESS_TOKEN_EXPIRED`, `TOKEN_REUSED`, `INVALID_SIGNATURE` |
| 403 | RBAC / akun nonaktif | `FORBIDDEN`, `ACCOUNT_INACTIVE` |
| 404 | Tidak ditemukan | `RECIPIENT_NOT_FOUND`, `PAYMENT_NOT_FOUND`, `TOPUP_NOT_FOUND` |
| 409 | Konflik state | `EMAIL_ALREADY_EXISTS`, `IDEMPOTENCY_IN_PROGRESS`, `PAYMENT_ALREADY_PAID`, `PAYMENT_ALREADY_REFUNDED`, `WEBHOOK_NOT_RETRYABLE` |
| 422 | Aturan bisnis gagal | `INSUFFICIENT_BALANCE`, `SELF_TRANSFER`, `PAYMENT_EXPIRED`, `IDEMPOTENCY_KEY_REUSED`, `PAYMENT_NOT_REFUNDABLE` |
| 429 | Rate limit habis (+ `Retry-After`) | `RATE_LIMITED` |
| 499 | Klien memutus koneksi | `CLIENT_CLOSED_REQUEST` |
| 500 | Internal error | `INTERNAL_ERROR` |
| 502 | Gateway hulu (Midtrans) gagal | `PAYMENT_GATEWAY_ERROR` |
| 503 | Server sibuk / Redis idempotency mati (+ `Retry-After`) | `SERVICE_UNAVAILABLE` |

### Daftar lengkap kode error

Ada 37 kode, semuanya didefinisikan di `internal/handler/http/response`. Klien membedakan kasus lewat `error.code`, bukan teks `message`.

| Kode | Status | Kapan muncul |
| --- | --- | --- |
| `BAD_REQUEST` | 400 | Body bukan JSON valid / tipe field salah (mis. `to_wallet_id` bukan UUID) |
| `VALIDATION_ERROR` | 400 | Isi field melanggar aturan, header `Idempotency-Key` kosong, query/param tidak valid |
| `UNAUTHORIZED` | 401 | Tanpa token, token rusak, API key tidak dikenal (+ `WWW-Authenticate`) — login ulang |
| `ACCESS_TOKEN_EXPIRED` | 401 | Access token kedaluwarsa — cukup refresh |
| `INVALID_CREDENTIALS` | 401 | Email/password salah (body identik untuk email tak terdaftar) |
| `TOKEN_INVALID` | 401 | Cookie refresh kosong atau token tidak pernah diterbitkan |
| `TOKEN_EXPIRED` | 401 | Refresh token melewati umur sesi 7 hari |
| `TOKEN_REUSED` | 401 | Refresh token yang sudah dirotasi atau dicabut (termasuk setelah logout) dipakai lagi → seluruh sesi (family) dicabut |
| `INVALID_SIGNATURE` | 401 | Signature notifikasi Midtrans salah |
| `FORBIDDEN` | 403 | Role tidak berhak atas route (RBAC) |
| `ACCOUNT_INACTIVE` | 403 | Akun dinonaktifkan admin (login, mutasi uang) |
| `NOT_FOUND` | 404 | Route tidak ada, atau fitur di balik flag dimatikan |
| `RECIPIENT_NOT_FOUND` | 404 | Wallet tujuan tidak ada **atau** pemiliknya nonaktif (sengaja sama) |
| `TOPUP_NOT_FOUND` | 404 | Top-up tidak ada / bukan milik user; `order_id` notifikasi Midtrans asing |
| `PAYMENT_NOT_FOUND` | 404 | Invoice tidak ada, atau milik merchant lain (refund) |
| `USER_NOT_FOUND` | 404 | Admin mengubah status akun yang tidak ada |
| `WEBHOOK_NOT_FOUND` | 404 | Admin mengirim ulang event webhook yang tidak ada |
| `METHOD_NOT_ALLOWED` | 405 | Method salah untuk path yang ada |
| `EMAIL_ALREADY_EXISTS` | 409 | Register dengan email terdaftar (case-insensitive) |
| `IDEMPOTENCY_IN_PROGRESS` | 409 | Request dengan key sama masih diproses — ulang sebentar lagi dengan key sama |
| `PAYMENT_ALREADY_PAID` | 409 | Invoice sudah dibayar user lain / sudah di-refund |
| `PAYMENT_ALREADY_REFUNDED` | 409 | Refund kedua untuk invoice yang sama |
| `WEBHOOK_NOT_RETRYABLE` | 409 | Kirim ulang event yang bukan berstatus `failed` |
| `CONFLICT` | 409 | Cadangan generik; tidak dipakai endpoint mana pun saat ini |
| `IDEMPOTENCY_KEY_REUSED` | 422 | Key sama dipakai untuk payload/path berbeda |
| `INSUFFICIENT_BALANCE` | 422 | Saldo wallet kurang (transfer, checkout) |
| `SELF_TRANSFER` | 422 | Transfer ke wallet sendiri |
| `BALANCE_LIMIT_EXCEEDED` | 422 | Saldo tujuan akan melewati batas maksimum |
| `PAYMENT_EXPIRED` | 422 | Bayar invoice yang lewat batas waktu |
| `MERCHANT_INACTIVE` | 422 | Bayar invoice milik merchant nonaktif |
| `PAYMENT_NOT_REFUNDABLE` | 422 | Refund invoice yang belum dibayar / kedaluwarsa |
| `ADMIN_ACCOUNT_PROTECTED` | 422 | Admin mencoba mengubah status akun admin |
| `RATE_LIMITED` | 429 | Jatah rate limit habis (+ `Retry-After`) |
| `CLIENT_CLOSED_REQUEST` | 499 | Klien memutus koneksi sebelum respons siap (hanya di log) |
| `INTERNAL_ERROR` | 500 | Kesalahan tak terduga; detail hanya di log server |
| `PAYMENT_GATEWAY_ERROR` | 502 | Midtrans gagal / timeout saat membuat top-up |
| `SERVICE_UNAVAILABLE` | 503 | Deadline request habis atau Redis idempotency mati (+ `Retry-After`) |

### Daftar endpoint

Kolom **Idem** = wajib header `Idempotency-Key`.

| Method & path | Autentikasi | Idem | Rate limit |
| --- | --- | --- | --- |
| `GET /api/health/live`, `/health/ready` | Publik | — | — |
| `GET /api/config` | Publik | — | — |
| `GET /api/docs/*` | Publik (flag) | — | — |
| `POST /api/auth/register`, `/register/merchant` | Publik | — | 10/jam per IP |
| `POST /api/auth/login` | Publik | — | 10/mnt per IP + 10 gagal/15 mnt per email |
| `POST /api/auth/refresh` | Cookie refresh | — | 30/mnt per IP |
| `POST /api/auth/logout` | Cookie refresh | — | 30/mnt per IP |
| `GET /api/auth/me` | JWT semua role | — | — |
| `POST /api/auth/logout-all` | JWT semua role | — | — |
| `POST /api/webhooks/midtrans` | Signature Midtrans | — | — |
| `GET /api/wallet/balance` | JWT user | — | — |
| `POST /api/wallet/transfer` | JWT user | Ya | 20/mnt |
| `POST /api/wallet/topup` | JWT user | — | 5/mnt |
| `POST /api/wallet/topup/simulated` | JWT user (flag) | Ya | 10/mnt |
| `GET /api/wallet/topups/:id` | JWT user | — | — |
| `GET /api/wallet/transactions` | JWT user | — | — |
| `GET /api/payments/:id` | JWT user | — | — |
| `POST /api/payments/:id/pay` | JWT user | Ya | 20/mnt |
| `POST /api/payments` | API key | Ya | 60/mnt per merchant |
| `POST /api/payments/:id/refund` | API key | Ya | 30/mnt per merchant |
| `GET /api/merchant/profile`, `/payments`, `/refunds` | JWT merchant | — | — |
| `POST /api/merchant/payments` | JWT merchant | Ya | 60/mnt (dibagi dengan API key) |
| `POST /api/merchant/payments/:id/refund` | JWT merchant | Ya | 30/mnt (dibagi) |
| `POST /api/merchant/webhook-secret/rotate` | JWT merchant | — | 5/jam |
| `POST /api/merchant/api-key/rotate` | JWT merchant | — | 5/jam |
| `PATCH /api/merchant/callback-url` | JWT merchant | — | 30/jam |
| `GET /api/admin/users`, `/transactions`, `/webhooks`, `/refunds` | JWT admin | — | — |
| `PATCH /api/admin/users/:id/status` | JWT admin | — | 60/mnt |
| `POST /api/admin/webhooks/:id/retry` | JWT admin | — | 60/mnt |

### Contoh cepat (curl)

```bash
# login → access token
TOKEN=$(curl -s localhost:8080/api/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"budi@x.id","password":"Rahasia123"}' | jq -r .access_token)

# transfer
curl -s localhost:8080/api/wallet/transfer \
  -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -H 'Content-Type: application/json' \
  -d '{"to_wallet_id":"<uuid>","amount":"25000.00"}'

# merchant membuat invoice lewat Payment API
curl -s localhost:8080/api/payments -H "Authorization: Bearer psk_sb_..." \
  -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' \
  -d '{"amount":"15000.00","description":"Kopi susu","expires_in":3600}'
```

## 10. Jaminan Finansial & Keamanan

Tujuh lapis pengaman menjaga agar uang tidak hilang, tidak tercipta ganda, dan tidak bisa diambil orang lain. Setiap lapis punya test, dan banyak yang dibuktikan dengan mutation test (aturan sengaja dirusak → test wajib gagal).

### 1. Uang eksak

`domain.Money` = `int64` sen di Go, `NUMERIC(19,2)` di DB. Tidak pernah float. Batas bagian bulat 16 digit agar muat int64; cek overflow ditulis `amount > MaxMoney - balance` supaya penjumlahannya sendiri tidak overflow.

### 2. Ledger immutable

Setiap perubahan saldo menyisipkan baris baru di `transactions` dengan snapshot `balance_after`. Baris tidak pernah diubah atau dihapus. Constraint `chk_exactly_one_owner` memastikan setiap entri milik tepat satu wallet **atau** satu merchant.

| Tipe ledger | Pemilik | Pasangan |
| --- | --- | --- |
| `topup`, `topup_simulated` | Wallet | — |
| `transfer_out` / `transfer_in` | Wallet / wallet | `reference_id` sama |
| `payment_out` / `payment_in` | Wallet / merchant | `payment_request_id` sama |
| `refund_out` / `refund_in` | Merchant / wallet | `payment_request_id` sama |

Analoginya buku tabungan yang ditulis pulpen: koreksi = baris baru, bukan coretan.

### 3. Pessimistic locking & urutan kunci

Semua mutasi saldo terjadi di satu DB transaction dengan lock baris `FOR NO KEY UPDATE`.

- Transfer: dua wallet dikunci urut UUID terkecil dulu, tidak peduli siapa pengirim — dua transfer berlawanan arah tidak bisa saling menunggu (deadlock).
- Urutan antar tabel tetap: invoice `payment_requests → wallets → merchants`; top-up `topups → wallets`; auth `users → refresh_tokens`.
- Kunci induk sebelum INSERT anak ber-FK (pelajaran dari deadlock nyata yang ditemukan saat pengujian top-up simulasi).
- Kenapa `NO KEY UPDATE`: tetap saling eksklusif antar pengunci, tetapi tidak bentrok dengan `KEY SHARE` milik INSERT baris anak.

### 4. Idempotency-Key

Wajib di transfer, top-up simulasi, buat invoice, checkout, dan refund. Klien membuat UUID saat tombol ditekan dan memakai key yang sama untuk retry.

| Keadaan key di Redis | Respons |
| --- | --- |
| Belum ada | Diproses, key ditandai `processing` (TTL ±60 dtk) |
| `processing` | `409 IDEMPOTENCY_IN_PROGRESS` (frontend mengulang otomatis maks. 3×) |
| `completed`, payload sama | Respons tersimpan diputar ulang + header `Idempotent-Replayed: true` |
| Payload/path berbeda | `422 IDEMPOTENCY_KEY_REUSED` |
| Redis mati | `503` (fail closed) |

- Key Redis: `idempotency:{user_id}:{endpoint}:{key}`; fingerprint = SHA-256 path param + body kanonik.
- Hanya hasil deterministik (2xx, 422) yang disimpan 24 jam; 5xx/499/403/404 melepas key agar bisa dicoba lagi.
- **Backstop di DB**: `reference_id = UUIDv5(user_id + endpoint + key)` dicek di dalam transaksi. Bila Redis kehilangan state setelah COMMIT, retry tetap tidak mendebit dua kali.
- Checkout punya lapis tambahan: status invoice sendiri adalah kunci alami, plus UNIQUE `(payment_request_id, type)` di ledger.

### 5. Rate limit

Algoritma GCRA di Redis (skrip Lua atomik). Bila Redis bermasalah: timeout 250 ms → limiter lokal di memori + circuit breaker 5 dtk (fail open yang tetap terbatas). Subjek: IP (hanya dari `TRUSTED_PROXIES`, IPv6 per `/64`), user, atau hash email untuk login. Ditolak = `429 RATE_LIMITED` + `Retry-After`. Setiap route baru wajib mendeklarasikan limit atau alasan bebas limit di `routePolicy`.

### 6. Kriptografi & rahasia

| Rahasia | Perlakuan |
| --- | --- |
| Password | Argon2id |
| Refresh token, API key | SHA-256 (cukup untuk nilai acak 32 byte) |
| Webhook secret merchant | AES-256-GCM (`WEBHOOK_SECRET_KEY`), karena HMAC butuh nilai mentah |
| Webhook keluar | HMAC-SHA256 dengan timestamp (anti-replay) |
| Webhook masuk Midtrans | SHA-512 signature, dibandingkan constant-time |

### 7. Proteksi lain

- **Anti-IDOR**: identitas selalu dari token; data milik orang lain = 404 dengan body identik.
- **Anti-enumerasi**: penerima tidak ada vs nonaktif tidak bisa dibedakan; login timing-safe.
- **SSRF**: sender webhook memeriksa IP yang benar-benar didial (setelah DNS) dan menolak loopback, jaringan privat, link-local/metadata cloud, CGNAT; redirect tidak diikuti; body respons dibatasi 4 KiB.
- **Cookie**: refresh token `HttpOnly` (aman dari XSS) + `SameSite=Strict` (aman dari CSRF).
- **Swagger UI**: di balik flag, dengan CSP ketat.
- **Metrik**: listener terpisah, tidak pernah terjangkau dari internet.

## 11. Worker Latar Belakang

Dua worker berjalan sebagai goroutine di proses API yang sama, terikat ke context utama sehingga berhenti rapi saat shutdown (SIGINT/SIGTERM) sebelum koneksi DB ditutup.

Keduanya memakai runner generik `worker.Run`: putaran pertama langsung saat start, lalu tiap interval; putaran tidak pernah tumpang tindih; error dicatat lalu dicoba lagi di putaran berikutnya.

### Scanner invoice kedaluwarsa (`PaymentExpiry`)

- Tiap `PAYMENT_EXPIRY_INTERVAL` (1 menit), invoice `pending` yang `expires_at` sudah lewat ditandai `expired`, per batch 500 sampai habis.
- Memakai `FOR NO KEY UPDATE SKIP LOCKED`: invoice yang sedang dibayar dilewati, bukan ditunggu — scanner tidak pernah menahan checkout.
- Checkout tidak bergantung pada scanner (memeriksa `expires_at` sendiri); status hanya untuk tampilan daftar merchant/admin.

### Dispatcher webhook (`WebhookDispatch`) — pola transactional outbox

1. Event ditulis ke tabel `webhook_logs` **di transaksi yang sama** dengan pembayaran/refund. Bila transaksi rollback, event ikut hilang; bila proses mati setelah COMMIT, event tetap ada.
2. Setelah COMMIT, sebuah sinyal non-blocking membangunkan dispatcher (pengiriman pertama ±70 ms setelah respons 201).
3. Dispatcher mengklaim event jatuh tempo dengan *lease* (`SKIP LOCKED`), menandatangani payload, dan mengirim lewat sender anti-SSRF dengan `WEBHOOK_WORKERS` (5) pengiriman paralel.
4. Hasil disimpan hanya bila lease masih milik percobaan itu; 2xx → `delivered`, gagal → `retrying` dengan backoff, percobaan ke-5 gagal → `failed`.
5. Bila tidak ada sinyal, dispatcher tetap memeriksa tiap `WEBHOOK_POLL_INTERVAL` (5 dtk).

Gagal permanen tanpa retry: merchant tanpa secret, secret tidak bisa didekripsi (kunci berganti), URL rusak, atau target diblokir SSRF. Admin dapat menjadwalkan ulang event `failed` (Bab 7).

### Belum ada (isu terbuka)

Pembersihan berkala refresh token yang kedaluwarsa/dicabut, dan penandaan top-up `pending` yang notifikasi `expire`-nya tidak pernah datang.

## 12. Observability

Log menjawab *kenapa*, metrik menjawab *apakah dan seberapa sering*. PaySim memakai log zap terstruktur dan metrik Prometheus yang divisualkan di Grafana.

### Menyalakan (dev)

```bash
make infra-up && make obs-up
# Grafana  http://localhost:3000  (dashboard "PaySim — Overview", tanpa login)
# Prometheus http://localhost:9090
```

API di host di-scrape lewat `host.docker.internal:9091`. Docker native Linux: set `METRICS_ADDR=172.17.0.1:9091`.

### Apa yang diukur

| Kelompok | Contoh metrik |
| --- | --- |
| HTTP (RED) | Laju request, error, durasi per route (template Gin, mis. `/api/payments/:id`) |
| Database | Durasi per nama query sqlc, antre pool (`db_pool_acquire_duration_seconds`) |
| Redis | Durasi & error per command |
| Argon2 | Waktu tunggu semaphore hashing |
| Rate limit | Status circuit breaker (`ratelimit_store_degraded`) |
| Worker | Durasi & hasil putaran |
| Webhook | Hasil percobaan per kelas status, backlog outbox (due, scheduled, umur tertua) |
| Runtime Go | Goroutine, heap, GC |

Dashboard berisi 29 panel dan ter-provision dari `deploy/observability/` (ter-versi di git, tidak diubah lewat klik).

### Cara membaca masalah umum

- **Request lambat**: bandingkan durasi query `Lock*` (antre row lock) dengan acquire pool (antre koneksi). Pada load test, antrean terbesar ada di pool (p99 470 ms), bukan lock.
- **Webhook macet**: umur event due tertua naik terus.
- **Redis bermasalah**: `ratelimit_store_degraded = 1` dan error command `ping` naik.

### Logging

- Log JSON zap; setiap request mencatat `request_id`, route, status, durasi, `user_id`, `role`.
- Respons < 400 yang tetap butuh perhatian (mis. anomali webhook Midtrans) dicatat level ERROR.
- Log internal go-redis diteruskan ke zap (WARN).

### Keamanan metrik

`/metrics` hanya ada di listener `METRICS_ADDR` (default loopback), bukan di router publik — `GET :8080/metrics` = 404. Label dibatasi himpunan kecil agar pemindai URL acak tidak bisa meledakkan jumlah seri.

## 13. Testing & Kualitas

Pengujian berlapis dari unit test cepat sampai load test HTTP; kriteria lulus selalu invarian uang yang dihitung pasti, bukan sekadar "semua 201". Coverage gabungan per paket 90,9%, dijaga gerbang ratchet di CI.

### Lapisan test

| Lapisan | Perintah | Butuh Docker | Isi |
| --- | --- | --- | --- |
| Unit | `make test` | Tidak | Domain, usecase, handler, middleware dengan repository `memory` |
| Integration | `make test-integration` | Ya | Postgres 18 & Redis 8 asli via testcontainers (`//go:build integration`) |
| Coverage | `make coverage` | Ya | Unit + integration digabung per paket, gagal bila turun dari ambang |
| Mutation SQL | `make mutate-sql` | Ya | Merusak query (hapus lock, ubah urutan, batas inklusif) → test wajib gagal |
| Load / konkurensi | `make loadtest` | Ya | k6 ke server container + rekonsiliasi SQL ledger |
| Frontend | `npm test` | Tidak | Vitest + Testing Library (jsdom) |

### Pola penting

- **Suite bersama memory + Postgres**: `repotest`, `wallettest`, `paymenttest` dijalankan ke kedua implementasi, sehingga keduanya terbukti setara.
- **Guard di repository memory**: menolak urutan lock salah dan INSERT anak sebelum induk dikunci — kesalahan yang di Postgres hanya muncul sebagai deadlock sesekali.
- **Test lock deterministik**: tx kedua wajib tertahan sampai tx pertama commit (dipaksa lewat channel, bukan timing acak).
- **Sweep rollback (`faulttest`)**: setiap langkah di dalam transaksi, termasuk COMMIT, digagalkan satu per satu; state wajib identik dengan sebelum operasi.
- **Kontrak router**: `routePolicy` (RBAC + rate limit) dan `TestAPIDocs_*` (spec Swagger = router sungguhan).

### Hasil load test (2026-10-21, laptop 4 vCPU, pool DB 10)

| Skenario | Beban | Hasil wajib = hasil nyata |
| --- | --- | --- |
| S1 Hot-spot | 100 transfer serentak dari 1 wallet berisi 70× nominal | 70×201 + 30×422 |
| S2 Silang | 50 A→B ∥ 50 B→A | 100×201, tanpa deadlock |
| S3 Retry badai | 100 request dengan key sama | Didebit tepat sekali (201 asli/replay atau 409) |
| S4 Checkout badai | 100 user bayar 1 invoice | 1×201 + 99×409 |
| S5 Refund badai | 100 refund 1 invoice | 1×201 + 99×409 |
| S6 Refund massal | 100 refund, 100 invoice, 1 merchant | 100×201, saldo merchant 0 |
| S7 Throughput | 50 VU × 20 dtk | ±240 transfer/dtk, p95 268 ms |

Tiga run berturut-turut lulus; 10.440 entri ledger direkonsiliasi tanpa pelanggaran. Detail di `docs/loadtest.md`.

### CI (GitHub Actions)

| Job | Isi |
| --- | --- |
| `lint` | golangci-lint, `sqlc diff`, `make docs-check`, govulncheck |
| `test` | `go mod tidy` check, unit test + race |
| `test-integration` | Integration test + gerbang coverage per paket |
| `image` | Build + smoke test image; di `main` push multi-arch ke GHCR |

Frontend CI: lint → format check → typecheck + build → `npm audit --omit=dev`.

### Sebelum menyatakan task selesai

- [ ] `make test` dan `make lint` hijau
- [ ] `make test-integration` hijau bila menyentuh repository/SQL
- [ ] Entri `routePolicy` + anotasi swag + `make docs` untuk route baru
- [ ] Entri `make mutate-sql` untuk lock/aturan SQL kritis baru
- [ ] Uji e2e nyata (server + curl/browser)
- [ ] `docs/progress.md` diperbarui di commit yang sama

## 14. Build, Rilis & Deploy

Image dibangun hanya di CI dan di-push ke GHCR setelah semua job hijau di `main`; server production cukup `pull`. Deploy ke VPS (T4.6) dan job CD (T4.7 bagian 2) belum dikerjakan — menunggu VPS dan domain.

### Tag image

| Tag | Sifat | Dipakai untuk |
| --- | --- | --- |
| `ghcr.io/itujun/paysim-backend:sha-<40 hex>` | Immutable | Deploy & rollback (pakai sha sebelumnya) |
| `:main` | Bergerak | Penunjuk untuk manusia, bukan deploy |
| `:1.2.3` | Dari tag git `v1.2.3` | Rilis bernomor |

Image multi-arch (amd64 + arm64, cross-compile tanpa QEMU), distroless non-root, dengan SBOM dan attestation provenance (`gh attestation verify oci://...:sha-... -R itujun/paysim-backend`).

### Isi image

| Binary | Fungsi |
| --- | --- |
| `/paysim-api` (default) | API + worker; versi sha tercatat di log startup |
| `/paysim-migrate up` | Migrasi ter-embed; hanya butuh `DATABASE_URL`; sengaja tanpa `down` |
| `/paysim-admin -email ...` | Membuat akun admin |

### Urutan deploy yang direncanakan

1. Pull image `sha-<commit>`.
2. Jalankan `paysim-migrate up` dari image yang sama **sebelum** API baru. Gagal → deploy berhenti, API lama tetap jalan.
3. Nyalakan API baru, tunggu `/api/health/ready` = 200.
4. Gagal health → rollback ke sha sebelumnya.

Migrasi wajib kompatibel mundur (expand → contract): API lama harus tetap jalan di atas skema baru. Rollback skema = migrasi maju baru.

### Checklist wajib production (T4.6)

- [ ] Postgres & Redis **tanpa `ports:`** di compose; hanya Caddy (80/443) yang publish. Docker mem-publish port melewati UFW.
- [ ] Redis dengan `requirepass`, `REDIS_URL` ber-password (Redis menyimpan body replay idempotency 24 jam).
- [ ] `METRICS_ADDR=:9091` tanpa `ports:`; Grafana (bila ada) dengan password kuat, anonim mati, hanya via TLS/SSH tunnel.
- [ ] `TRUSTED_PROXIES` = subnet network compose tempat Caddy (subnet ditetapkan tetap via `ipam`).
- [ ] `WEBHOOK_SECRET_KEY`, `JWT_SECRET`, `MIDTRANS_SERVER_KEY` dari secret, bukan file di repo.
- [ ] `WEBHOOK_ALLOW_PRIVATE_TARGETS=false`; pertimbangkan `ENABLE_SIMULATED_TOPUP` & `ENABLE_API_DOCS` (keduanya memicu WARN di production).
- [ ] Akun admin dibuat lewat `paysim-admin` di container.
- [ ] Hardening VPS: firewall, SSH key-only.

### Spesifikasi VPS

Rekomendasi 2 vCPU / 2 GB RAM / 40 GB, region Singapura/Jakarta, Ubuntu 24.04. Minimum 1 vCPU / 1 GB + swap tanpa observability. Pengukuran puncak saat 100 request serentak: API 66 MiB, Postgres 121 MiB, Redis 40 MiB; Grafana 152 MiB.

## 15. Troubleshooting, FAQ & Status

### Masalah umum

| Gejala | Penyebab | Solusi |
| --- | --- | --- |
| Server menolak start | Env wajib kosong/salah (fail fast) | Baca pesan error; isi `JWT_SECRET`, `WEBHOOK_SECRET_KEY`, `MIDTRANS_SERVER_KEY` |
| `/health/ready` 503 | Postgres/Redis mati | `make infra-up`, cek `docker ps` |
| Transfer/simulasi 503 | Redis idempotency mati (fail closed) | Nyalakan Redis; aman diulang dengan key sama |
| `429` saat uji berulang | Rate limit (mis. register 10/jam per IP) | Tunggu `Retry-After`, atau hapus key `ratelimit:*` di Redis dev, atau `RATE_LIMIT_ENABLED=false` |
| Sesi tiba-tiba keluar | Refresh token dipakai ulang (dua refresh serentak) | Pastikan single-flight di klien; login ulang |
| Saldo top-up Midtrans tidak bertambah (top-up tertahan `pending`), sering disertai email "\[Sandbox\]\[TEST\] midtrans Error Notification" berisi "URL not found" | Notifikasi Midtrans tidak sampai ke PaySim. `MIDTRANS_NOTIFICATION_URL` kosong → Midtrans memakai Notification URL di dashboard Sandbox, yang bisa berisi path salah (sisa proyek lain) atau tunnel yang sudah mati. Startup mencatat WARN `MIDTRANS_NOTIFICATION_URL kosong` | Jalankan tunnel (`ngrok http 8080` / `cloudflared tunnel --url http://localhost:8080`), isi `MIDTRANS_NOTIFICATION_URL=https://<tunnel>/api/webhooks/midtrans`, restart backend. Cek: `POST` ke URL itu harus dibalas `400` oleh PaySim, bukan `404`. Top-up lama yang notifikasinya sudah berhenti tetap `pending` |
| Webhook merchant `failed` di percobaan 1 | Target localhost diblokir SSRF | Dev: `WEBHOOK_ALLOW_PRIVATE_TARGETS=true` |
| Webhook gagal "rotate secret" | Merchant lama tanpa secret, atau `WEBHOOK_SECRET_KEY` berganti | Rotasi secret dari dashboard merchant |
| `422 IDEMPOTENCY_KEY_REUSED` | Key sama dipakai untuk payload berbeda | Buat key baru untuk aksi baru |
| Prometheus tidak bisa scrape API di host (Linux) | Loopback tidak terjangkau container | `METRICS_ADDR=172.17.0.1:9091` |
| Docker Desktop macet saat build | RAM VM habis (build + observability) | `make obs-down` sebelum build; build penuh serahkan ke CI |

### FAQ

**Kenapa error 422 ikut diputar ulang untuk key yang sama?** Hasil deterministik (2xx, 422) tidak akan berubah bila diulang, jadi aman diputar ulang. Setelah kondisi diperbaiki (mis. saldo ditambah), aksi baru = key baru.

**Kenapa refund gagal dijawab 201?** Refund itu tercatat (status `failed`) dan memicu webhook — permintaannya diterima, eksekusinya gagal. 4xx hanya untuk permintaan yang ditolak tanpa jejak.

**Kenapa admin tidak bisa register?** Endpoint register admin publik = celah eskalasi hak. Admin dibuat oleh orang yang punya akses server.

**Kenapa tidak ada grace window refresh token?** Deteksi pencurian yang ketat diutamakan; dua tab ditangani single-flight di frontend.

**Apakah access token bisa dicabut instan?** Tidak; berlaku ≤ 15 menit. Mutasi uang tetap memeriksa status akun di dalam transaksi.

### Glosarium

| Istilah | Arti |
| --- | --- |
| Ledger | Tabel `transactions`: catatan perubahan saldo yang tidak pernah diubah |
| Invoice / payment request | Tagihan merchant yang dibayar pelanggan dari wallet |
| Checkout | Aksi membayar invoice |
| Idempotency-Key | UUID per aksi agar retry tidak memproses dua kali |
| Backstop | Pemeriksaan cadangan di DB bila state Redis hilang |
| Outbox | Event disimpan di DB dalam transaksi yang sama, dikirim belakangan oleh worker |
| Lease | Klaim sementara atas event agar tidak dikirim dua worker sekaligus |
| GCRA | Algoritma rate limit berbasis "waktu kedatangan teoretis" |
| Keyset pagination | Paging berdasarkan `(created_at, id)` terakhir, bukan offset |
| SSRF | Serangan memaksa server memanggil alamat internal |
| IDOR | Mengakses data orang lain dengan menebak ID |
| Mutation test | Merusak kode/SQL dengan sengaja untuk membuktikan test menangkapnya |

### Status proyek (per 2026-10-21)

| Fase | Isi | Status |
| --- | --- | --- |
| 0 Scaffolding | Repo, Gin, DB, migrasi, logging, Docker, CI | Selesai |
| 1 Auth + wallet | Register/login/refresh/logout, RBAC, saldo, transfer, top-up Midtrans & simulasi, riwayat | Selesai |
| 2 Merchant | Invoice, checkout, idempotency, webhook + retry, refund | Selesai |
| 3 Frontend | Halaman user, merchant, admin, halaman bayar | Selesai |
| 4 Hardening | Coverage, rate limit, load test, observability, dokumentasi API, image GHCR | Sebagian besar selesai |
| 4 Sisa | T4.6 deploy VPS + Caddy, T4.7 bagian 2 CD, T4.8 README final, T4.9 review DoD | Menunggu VPS & domain |

Isu terbuka lain: job pembersihan berkala (refresh token, top-up pending), menyamakan versi Go ke 1.27, dan memantau satu kegagalan coverage integration yang belum tereproduksi.
