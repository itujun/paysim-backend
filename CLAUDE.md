# PaySim Backend — Panduan Konteks Claude Code

Simulasi Payment Gateway & E-Wallet (Go 1.27.x, Gin, PostgreSQL 18, Redis, Midtrans Sandbox).
Satu binary menjalankan HTTP API server dan goroutine worker pool secara bersamaan.

## Referensi Dokumen (Baca Hanya Saat Dibutuhkan)

- **Progres & keputusan antar sesi** (dimuat otomatis): @docs/progress.md — perbarui status task, keputusan + alasan, dan isu terbuka di commit yang sama dengan task yang diselesaikan.
- PRD & Aturan Bisnis: `@docs/prd-paysim.md`
- Urutan Task (Fase 0-4): `@docs/tasks-paysim.md`
- Skema DB, DDL & Locking: `@docs/database-design-paysim.md`
- Arsitektur & Alur Sistem: `@docs/architecture-paysim.md`

## Perintah Utama (Commands)

- Jalankan infra lokal: `docker compose up -d postgres redis`
- Generate kode sqlc: `sqlc generate`
- Jalankan server dev: `go run ./cmd/api/main.go`
- Jalankan unit test: `go test -v -race ./...`
- Generate Swagger/OpenAPI: `make docs` (swag v1 → `internal/apidocs`, Swagger UI di `/api/docs/` bila `ENABLE_API_DOCS=true`)

## Aturan Clean Architecture (WAJIB)

Arah dependency selalu ke dalam: `handler/http` -> `usecase` -> `domain` <- `repository (postgres/redis)`.

- `internal/domain/`: Hanya berisi struct entitas dan interface repository. DILARANG mengimpor package luar, library HTTP/Gin, atau sqlc — satu-satunya pengecualian `github.com/google/uuid`. Uang memakai `domain.Money` (int64 sen), konversi ke `NUMERIC` di repository.
- `internal/usecase/`: Berisi logika bisnis (`auth/`, `wallet/`, `payment/`, `refund/`, `webhook/`). Hanya bergantung pada interface di `domain`.
- `internal/repository/postgres/`: Implementasi interface domain menggunakan kode hasil generate `sqlc` (`db/queries/*.sql`). DILARANG menggunakan ORM (GORM).
- `internal/worker/`: Goroutine pool pengiriman webhook, retry scanner, dan invoice-expiry scanner. Wajib terikat pada `context` utama untuk graceful shutdown.

## Pantangan & Aturan Kritis Database / Finansial

1. **Tipe Data:** Gunakan `uuidv7()` bawaan PG18 untuk PK, `NUMERIC(19,2)` untuk uang (JANGAN PERNAH gunakan float/double), `TIMESTAMPTZ` untuk waktu, dan `TEXT` + `CHECK` constraint untuk status/role (bukan Postgres ENUM).
2. **Pessimistic Locking & Anti-Deadlock:** Semua mutasi saldo (top-up, transfer, payment, refund) WAJIB di dalam satu DB transaction menggunakan `SELECT ... FOR UPDATE`.
3. **Urutan Lock Transfer P2P:** Saat mengunci 2 wallet pada transfer P2P, WAJIB mengunci wallet dengan UUID lebih kecil terlebih dahulu (`$id_lebih_kecil` lalu `$id_lebih_besar`) terlepas dari siapa pengirim/penerima untuk mencegah deadlock. Antar tabel: jalur invoice (checkout, refund) `payment_requests → wallets → merchants`; top-up `topups → wallets`; auth `users → refresh_tokens`. Semua lock baris `FOR NO KEY UPDATE`, kunci induk sebelum INSERT anak ber-FK (database-design Bagian 5).
4. **Immutable Ledger:** Setiap perubahan saldo wajib menyisipkan baris baru di tabel `transactions` beserta snapshot `balance_after` dan mematuhi constraint `chk_exactly_one_owner` (`wallet_id` XOR `merchant_id`).
5. **Relasi User 1:1:** `users` dengan `role='user'` berpasangan 1:1 dengan `wallets`; `role='merchant'` berpasangan 1:1 dengan `merchants` (autentikasi dashboard via JWT, autentikasi Payment API via API Key yang di-hash).
6. **Idempotency-Key (Redis):** Header wajib di endpoint mutasi uang (kosong → 400). Key `idempotency:{user_id}:{endpoint}:{idempotency_key}` (hash Redis, skrip Lua atomik setara `SET NX`; TTL `processing` ±60 dtk, `completed` 24 jam), simpan SHA-256 path param + body kanonik: hash beda → `422 IDEMPOTENCY_KEY_REUSED`, `processing` → `409 IDEMPOTENCY_IN_PROGRESS`, `completed` → response tersimpan tanpa proses ulang. Hanya hasil deterministik (2xx, 422) yang disimpan. `reference_id = UUIDv5(user_id+endpoint+key)` dicek di dalam tx sebagai backstop. Detail: database-design Bagian 6.
7. **Keamanan & Midtrans:** Hash password dengan Argon2id. Verifikasi signature webhook Midtrans sebelum menambah saldo (dilarang optimistic update dari client). Payload webhook keluar ke merchant wajib ditandatangani dengan HMAC-SHA256.

## Konvensi Error Response & Config

- Semua error HTTP wajib menggunakan format JSON tunggal:
  `{ "error": { "code": "KODE_ERROR", "message": "Pesan deskriptif" } }`
- Kode status: `400` (input tidak valid), `401` (token salah/kedaluwarsa), `403` (RBAC), `404` (tidak ditemukan), `409` (konflik state: duplikat resource atau Idempotency-Key sedang diproses — dibedakan lewat `error.code`, mis. `EMAIL_ALREADY_EXISTS` vs `IDEMPOTENCY_IN_PROGRESS`), `422` (aturan bisnis gagal, mis. `INSUFFICIENT_BALANCE`), `429` (`RATE_LIMITED` + header `Retry-After` detik — jatah rate limit habis), `500` (internal error), `502` (`PAYMENT_GATEWAY_ERROR` — gateway hulu gagal), `503` (+ `Retry-After`; server sibuk / Redis idempotency mati).
- **Rate limit (WAJIB untuk setiap route baru):** isi kolom `limits` di `routePolicy` (`rbac_test.go`) — `limited(nama...)` atau `exemptLimit("alasan")`; test gagal bila kosong. Urutan chain: `Auth` → `RequireRole` → rate limit → `Idempotency` → handler. Subjek: IP (`ByClientIP`, IP klien hanya dari `TRUSTED_PROXIES`), user (`ByUser`), atau email login.
- **Dokumentasi API (WAJIB untuk setiap route baru):** anotasi swag di handler (`@Router`, `@Security` sesuai `routePolicy`, `@Param Idempotency-Key` bila middleware Idempotency terpasang, `@Failure 401/403/429` sesuai policy) lalu `make docs`; `TestAPIDocs_*` gagal bila tidak cocok. Dua pintu satu handler (API key & JWT) = method tipis terpisah (`CreateFromDashboard`) agar tiap pintu punya `@Security` sendiri.
- Seluruh environment variable dimuat & divalidasi saat startup di `internal/config` (fail fast). Jangan pernah membaca `os.Getenv` di luar `internal/config` dan jangan pernah commit file `.env`.

## Aturan Efisiensi Token (Instruksi Respons Claude)

- Jawab langsung ke inti teknis tanpa basa-basi pembuka/penutup.
- Saat memodifikasi kode, berikan perubahan secara terarah (fokus pada fungsi/blok yang diubah).
- Jangan mengubah file hasil generate `sqlc` secara manual; ubah file `.sql` di `db/queries/` lalu jalankan `sqlc generate`.
- Penjelasannya bisa dibuat lebih mudah dipahami sebagai pembelajaran atau dalam bentuk analogi jika sekiranya lebih mudah dipahami, namun tetap harus ringkas, jelas, padat, to the point, dan tidak bertele-tele.
- Gunakan best practice penulisan kode yang modular, type-safe, don't repeat your self, dan efisien.
- Jika instruksi kurang jelas atau ada asumsi arsitektur yang krusial, tanyakan dahulu sebelum menulis kode panjang.
- Terapkan dan tonjolkan fitur-fitur essensial pada kedua bagian, yaitu bagian backend dan frontend.
