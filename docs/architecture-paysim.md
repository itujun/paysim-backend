# Desain Arsitektur: PaySim

*Dokumen perencanaan terakhir — menerjemahkan [PRD](https://claude.ai/artifact/7GiKc85zbaHJ93t2CSok6c), [Tasks](https://claude.ai/artifact/HhDpxGWL4BCRttPMjGQ2LM), dan [Database Design](https://claude.ai/artifact/2G2FGyhXRCptY6uRJ3u9VM) jadi blueprint siap-eksekusi. Setelah ini, lanjut langsung ke Tasks Fase 0.*

---

## 1. Gambaran Umum Sistem

```mermaid
flowchart TB
    Browser["Browser — React SPA"]
    Caddy["Caddy — reverse proxy + TLS + static files"]
    API["Go API (Gin)"]
    Worker["Worker Pool (goroutines)"]
    PG[("PostgreSQL 18")]
    Redis[("Redis")]
    Midtrans["Midtrans Sandbox"]
    Merchant["Callback URL Merchant"]

    Browser --> Caddy
    Caddy -->|"/api/*"| API
    Caddy -->|static assets| Browser
    API --> PG
    API --> Redis
    API -->|create transaction| Midtrans
    Midtrans -->|webhook notifikasi| API
    API -->|enqueue job| Worker
    Worker --> Merchant
    Worker --> PG
```

Satu binary Go (`paysim-backend`) menjalankan HTTP server (Gin) **dan** worker pool dalam proses yang sama — cukup untuk skala portofolio, tanpa kompleksitas orkestrasi proses terpisah. Caddy di depan menangani TLS otomatis, reverse proxy ke API, dan menyajikan build statis frontend.

## 2. Keputusan Arsitektur Kunci

| Keputusan | Pilihan | Alasan |
|---|---|---|
| Data access layer | **sqlc + pgx/v5** (bukan GORM) | Riset awal menempatkan ini sebagai opsi "lebih senior" — dan proyek ini secara spesifik dibangun untuk membuktikan pemahaman SQL/locking yang eksplisit (Database Design Bagian 5). Query mentah lewat sqlc membuat pola `SELECT ... FOR UPDATE` transparan, bukan tersembunyi di balik method chaining ORM. |
| Background job | Goroutine pool **dalam binary API yang sama** | Skala portofolio tidak butuh proses worker terpisah. Struktur kode tetap dipisah (`internal/worker/`) supaya gampang diekstrak jadi binary sendiri kalau suatu saat perlu. |
| Penyajian frontend | Caddy sajikan static build, bukan `embed` di binary Go | Konsisten dengan pola repo terpisah backend/frontend yang sudah dipakai di dua project portofolio sebelumnya. |
| Container registry | GitHub Container Registry (ghcr.io) | Gratis, terintegrasi langsung dengan GitHub Actions yang sudah jadi bagian workflow CI/CD. |

## 3. Struktur Folder Backend

Clean Architecture — dependency selalu mengarah **ke dalam**: `domain` tidak bergantung pada apa pun di luar dirinya; `usecase` hanya bergantung pada interface di `domain`; `repository` mengimplementasikan interface `domain`; `handler` bergantung pada `usecase`. Kalau ada baris kode di `domain/` yang meng-import `internal/handler` atau library HTTP, itu tandanya arahnya salah.

```
paysim-backend/
├── cmd/api/main.go            # load config, wire dependency, start server + worker
├── internal/
│   ├── config/                # load & validasi env var (fail fast kalau ada yang kosong)
│   ├── domain/                # entities + interface repository (User, Wallet, Merchant, ...)
│   ├── usecase/                # business logic: auth/, wallet/, payment/, refund/, webhook/
│   ├── repository/
│   │   ├── postgres/           # implementasi interface domain (pakai sqlc-generated code)
│   │   └── redis/              # idempotency store, cache
│   ├── handler/http/            # Gin handler + request/response DTO
│   ├── middleware/               # auth, RBAC, idempotency, rate limit, request-id/logging
│   ├── worker/                    # webhook delivery pool, invoice-expiry ticker
│   └── external/midtrans/          # klien Snap API
├── db/
│   ├── migrations/                 # file golang-migrate (urutan sesuai Database Design Bagian 7)
│   └── queries/                    # *.sql sumber untuk sqlc generate
├── pkg/                              # utilitas yang aman diimpor proyek lain (opsional)
├── sqlc.yaml
├── Dockerfile
├── docker-compose.yml                # untuk dev lokal: app + postgres + redis
├── .github/workflows/ci.yml
└── go.mod
```

## 4. Alur Request Kunci

**Transfer P2P** — `POST /wallet/transfer`
1. Middleware cek `Idempotency-Key` di Redis (key per user + hash body, Database Design Bagian 6); `reference_id` diturunkan dari key (UUIDv5).
2. Usecase `BEGIN`, kunci kedua wallet dalam urutan ID konsisten (Database Design Bagian 5), cek `reference_id` belum ada (backstop), update saldo, `INSERT` dua baris `transactions`.
3. `COMMIT`, simpan response (hanya 2xx/422) ke Redis idempotency store, kembalikan ke client.

**Top-up via Midtrans**
1. User pilih nominal top-up di frontend.
2. Usecase memanggil `external/midtrans` untuk membuat Snap transaction, dapat `redirect_url`.
3. Frontend redirect user ke halaman pembayaran Midtrans Sandbox.
4. Midtrans mengirim webhook ke `POST /webhooks/midtrans` setelah user "bayar".
5. Handler verifikasi signature Midtrans → usecase `BEGIN`, kunci wallet, `UPDATE` saldo, `INSERT transactions`, `COMMIT`.

**Pembayaran Invoice Merchant + Pengiriman Webhook** (paling banyak moving part, lihat diagram)

```mermaid
sequenceDiagram
    participant U as Browser
    participant API as Go API
    participant DB as PostgreSQL
    participant W as Worker Pool
    participant M as Callback URL Merchant

    U->>API: POST /payments/{id}/pay
    API->>DB: BEGIN; lock payment_requests → wallets → merchants (FOR NO KEY UPDATE)
    API->>DB: UPDATE saldo wallet & merchant; INSERT transactions ×2
    API->>DB: UPDATE payment_requests SET status='paid'
    API->>DB: INSERT webhook_logs (pending) — outbox, tx yang sama; COMMIT
    API->>W: sinyal bangun (non-blocking, tanpa data)
    API-->>U: 201 Created
    W->>DB: klaim + lease (UPDATE … SKIP LOCKED RETURNING)
    W->>M: POST callback_url + PaySim-Signature (HMAC-SHA256 secret merchant)
    alt merchant respons 2xx
        M-->>W: 200 OK
        W->>DB: status='delivered' (WHERE attempt_count = percobaan ini)
    else gagal / timeout
        M-->>W: error/timeout
        W->>DB: status='retrying', next_retry_at = now + 30s·2^(n-1) ±20%
        Note over W: diklaim ulang oleh dispatcher yang sama saat jatuh tempo; percobaan ke-5 gagal → 'failed'
    end
```

Poin penting: API merespons ke user **segera setelah pembayaran tercatat**, tanpa menunggu webhook terkirim ke merchant — pengiriman webhook terjadi asinkron lewat worker pool supaya endpoint merchant yang lambat/down tidak pernah memperlambat respons ke pengguna.

## 5. Background Workers

- **Webhook dispatcher** ✅ T2.7–T2.8 — satu job `worker.WebhookDispatch` (polling `WEBHOOK_POLL_INTERVAL` + dibangunkan sinyal setelah checkout) mengklaim event `pending`/`retrying` yang jatuh tempo dengan **lease** (`SKIP LOCKED`), lalu mengirim paling banyak `WEBHOOK_WORKERS` serentak lewat `external/webhookhttp` (proteksi SSRF di level dial). Sukses → `delivered`; gagal → `retrying` + backoff eksponensial; percobaan maksimal (5) → `failed` (terlihat di admin, US5.2). Pengiriman pertama dan retry lewat jalur yang sama — tidak ada retry scanner terpisah. At-least-once: merchant men-dedupe lewat `PaySim-Event-Id`.
- **Invoice-expiry scanner** — goroutine ticker serupa, tandai `payment_requests` yang `status = 'pending'` dan lewat `expires_at` jadi `status = 'expired'`. ✅ T2.3: `worker.Run` + job `PaymentExpiry` (default tiap 1 menit, batch 500), `FOR NO KEY UPDATE SKIP LOCKED` sehingga invoice yang sedang dikunci checkout dilewati, bukan ditunggu. Checkout tetap memeriksa `expires_at` sendiri (scanner bisa terlambat).
- Semua goroutine ini didaftarkan ke `context` yang sama dengan HTTP server, supaya `graceful shutdown` (NFR di PRD) menunggu job yang sedang berjalan selesai dulu sebelum proses benar-benar berhenti.

## 6. Struktur Folder Frontend

```
paysim-frontend/
├── src/
│   ├── routes/                 # halaman per role: user/, merchant/, admin/
│   ├── components/              # komponen reusable (shadcn/ui)
│   ├── features/                 # per fitur: wallet/, payment/, refund/
│   │   └── wallet/{api.ts, types.ts, components/}
│   ├── lib/
│   │   ├── auth.ts               # token storage, refresh-token flow
│   │   └── api-client.ts          # wrapper fetch/axios + interceptor 401
│   ├── routes.tsx                  # routing + guard berbasis role
│   └── main.tsx
├── tailwind.config.ts
└── vite.config.ts
```

RBAC di sisi frontend (route guard per role) memakai pola yang sama seperti project RBAC sebelumnya — tinggal diterapkan ulang, bukan didesain dari nol.

## 7. Konvensi Error Handling

Satu bentuk response error yang konsisten di semua endpoint:

```json
{ "error": { "code": "INSUFFICIENT_BALANCE", "message": "Saldo tidak mencukupi" } }
```

| Situasi | HTTP Status |
|---|---|
| Input tidak valid | 400 |
| Token tidak valid/kadaluwarsa | 401 |
| Role tidak diizinkan (RBAC) | 403 |
| Resource tidak ditemukan | 404 |
| Konflik state: duplikat resource (`EMAIL_ALREADY_EXISTS`) atau Idempotency-Key sedang diproses (`IDEMPOTENCY_IN_PROGRESS`) — dibedakan lewat `error.code` | 409 |
| Pelanggaran aturan bisnis (mis. saldo kurang) | 422 |
| Jatah rate limit habis (`RATE_LIMITED`, header `Retry-After`) | 429 |
| Kesalahan tak terduga | 500 |

> 409 `EMAIL_ALREADY_EXISTS` membuka celah enumerasi email (status apa pun yang berbeda akan begitu). Mitigasinya rate limit di `/auth/register` (per IP) & `/auth/login` (per IP + per email) — ✅ T4.2, lihat Database Design Bagian 6b.

## 8. Konfigurasi & Secrets

Semua konfigurasi lewat environment variable, dimuat & divalidasi sekali di `internal/config` saat startup (gagal cepat kalau ada yang kosong, bukan gagal diam-diam di tengah request). Commit `.env.example` sebagai template, **jangan pernah** commit `.env` asli. Secrets yang dibutuhkan: `DATABASE_URL`, `REDIS_URL`, `JWT_SECRET`, `MIDTRANS_SERVER_KEY`, `MIDTRANS_CLIENT_KEY`, `WEBHOOK_HMAC_SECRET`.

## 9. Arsitektur Deployment

Mengacu ke [riset VPS](https://claude.ai/artifact/MHJ5hnzRzuyoGTrUqFrk2U) sebelumnya — satu VPS menjalankan `docker-compose.yml` dengan 4 service: `api`, `postgres`, `redis`, `caddy`.

```
paysim.namadomainmu.com {
    handle /api/* {
        reverse_proxy api:8080
    }
    handle {
        root * /srv/frontend
        try_files {path} /index.html
        file_server
    }
}
```

**Alur CI/CD:** push ke `main` → GitHub Actions lint+test+build image → push ke `ghcr.io` → SSH ke VPS → `docker compose pull && docker compose up -d`.

## 10. Langkah Selanjutnya

Keempat dokumen perencanaan (PRD, Tasks, Database Design, Arsitektur) sudah lengkap dan saling terhubung. Langkah berikutnya murni eksekusi: mulai dari **Fase 0** di dokumen Tasks (scaffolding repo, CI/CD, skeleton database) dan jalan berurutan. Kabari saja kalau butuh bantuan waktu eksekusi — mulai dari nulis kode per task, debugging, sampai review sebelum merge.
