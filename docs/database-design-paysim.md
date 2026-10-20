# Database Design: PaySim

*Turunan dari entitas di [PRD](https://claude.ai/artifact/7GiKc85zbaHJ93t2CSok6c) & [Tasks](https://claude.ai/artifact/HhDpxGWL4BCRttPMjGQ2LM) — PostgreSQL 18.x + Redis. Fokus pada skema data; keputusan struktur folder/layer aplikasi menyusul di tahap Arsitektur.*

---

## 1. Keputusan Desain

| Keputusan | Pilihan | Alasan |
|---|---|---|
| Primary key | `uuidv7()` (fungsi native PostgreSQL 18) | Time-ordered → locality index lebih baik dari UUIDv4 acak, tanpa bocorkan jumlah row seperti auto-increment. Tidak butuh extension tambahan, sudah built-in di PG18. |
| Tipe data uang | `NUMERIC(19,2)`, **bukan** `FLOAT`/`DOUBLE` | Floating point punya rounding error yang tidak bisa ditoleransi untuk data finansial — ini poin yang biasanya langsung dicek reviewer teknis. |
| Status/role/type | `TEXT` + `CHECK` constraint, bukan native Postgres `ENUM` | Lebih gampang di-evolve (tambah value baru = migration biasa) dibanding `ENUM` yang punya beberapa gotcha di `ALTER TYPE` dalam transaction. |
| Timestamp | Selalu `TIMESTAMPTZ` | Jangan pernah pakai `TIMESTAMP` naive untuk data aplikasi — `TIMESTAMPTZ` menghindari bug seputar timezone server vs klien. |
| Audit trail | Setiap perubahan saldo = baris baru di `transactions` (immutable ledger), bukan sekadar update angka | Saldo saat ini = hasil agregasi/snapshot, tapi histori lengkap selalu bisa direkonstruksi ulang. |
| Locking | Pessimistic (`SELECT ... FOR UPDATE`) | Lebih sederhana untuk dibuktikan benar dibanding optimistic locking, dan kontensi pada wallet yang sama biasanya tidak setinggi itu. Detail di Bagian 5. |

## 2. Entity-Relationship Diagram

```mermaid
erDiagram
    USERS {
        uuid id PK
        text email UK
        text password_hash
        text role
        boolean is_active
    }
    WALLETS {
        uuid id PK
        uuid user_id FK
        numeric balance
    }
    MERCHANTS {
        uuid id PK
        uuid user_id FK
        text business_name
        text api_key_hash UK
        text callback_url
        numeric balance
    }
    REFRESH_TOKENS {
        uuid id PK
        uuid user_id FK
        uuid family_id
        text token_hash UK
        timestamptz expires_at
    }
    TOPUPS {
        uuid id PK
        uuid wallet_id FK
        text order_id UK
        numeric amount
        text status
        text source
    }
    PAYMENT_REQUESTS {
        uuid id PK
        uuid merchant_id FK
        uuid paid_by_user_id FK
        numeric amount
        text status
        timestamptz expires_at
    }
    TRANSACTIONS {
        uuid id PK
        uuid wallet_id FK
        uuid merchant_id FK
        uuid payment_request_id FK
        text type
        numeric amount
        numeric balance_after
        uuid reference_id
    }
    REFUNDS {
        uuid id PK
        uuid payment_request_id FK
        uuid merchant_id FK
        numeric amount
        text status
    }
    WEBHOOK_LOGS {
        uuid id PK
        uuid merchant_id FK
        text event_type
        text status
        int attempt_count
    }

    USERS ||--o| WALLETS : "punya (role=user)"
    USERS ||--o| MERCHANTS : "adalah (role=merchant)"
    USERS ||--o{ REFRESH_TOKENS : punya
    USERS ||--o{ PAYMENT_REQUESTS : membayar
    MERCHANTS ||--o{ PAYMENT_REQUESTS : membuat
    MERCHANTS ||--o{ WEBHOOK_LOGS : menerima
    MERCHANTS ||--o{ REFUNDS : mengajukan
    WALLETS ||--o{ TOPUPS : "top-up Midtrans"
    WALLETS ||--o{ TRANSACTIONS : "ledger entry"
    MERCHANTS ||--o{ TRANSACTIONS : "ledger entry"
    PAYMENT_REQUESTS ||--o{ TRANSACTIONS : menghasilkan
    PAYMENT_REQUESTS ||--o| REFUNDS : "bisa punya"
```

**Catatan penting:** `merchants` dan `wallets` sama-sama merujuk ke `users` secara 1:1 — bukan tabel yang berdiri sendiri dengan login terpisah. Satu baris `users` dengan `role='merchant'` punya pasangan baris di `merchants` (menyimpan API key, callback URL, balance); `role='user'` punya pasangan baris di `wallets`. Ini artinya login dashboard (email/password/JWT) dan autentikasi Payment API (API key) sengaja dipisah — sama seperti Midtrans/Xendit membedakan akses dashboard dari akses server-to-server.

## 3. Skema Tabel — Detail

**`users`**

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | `uuidv7()` |
| email | TEXT UNIQUE NOT NULL | CHECK `email = lower(email)` (`chk_users_email_lower`) — UNIQUE jadi efektif case-insensitive di semua jalur insert |
| password_hash | TEXT NOT NULL | Argon2id |
| role | TEXT NOT NULL | CHECK IN ('user','merchant','admin') |
| is_active | BOOLEAN NOT NULL DEFAULT true | untuk nonaktifkan akun (US5.5) |
| created_at, updated_at | TIMESTAMPTZ | |

**`wallets`** (1:1 dengan `users` ber-role `user`)

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| user_id | UUID UNIQUE NOT NULL FK → users | |
| balance | NUMERIC(19,2) NOT NULL DEFAULT 0 | CHECK (balance >= 0) |
| updated_at | TIMESTAMPTZ | |

**`merchants`** (1:1 dengan `users` ber-role `merchant`)

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| user_id | UUID UNIQUE NOT NULL FK → users | |
| business_name | TEXT NOT NULL | |
| api_key_hash | TEXT UNIQUE NOT NULL | Hash, bukan plaintext — sama prinsip dengan password |
| callback_url | TEXT NOT NULL | Default webhook target |
| webhook_secret_enc | BYTEA | Secret HMAC webhook terenkripsi AES-256-GCM (kunci env `WEBHOOK_SECRET_KEY`); NULL = merchant sebelum T2.6, belum punya secret (migrasi `000010`) |
| balance | NUMERIC(19,2) NOT NULL DEFAULT 0 | CHECK (balance >= 0) |

**`topups`** (top-up via Midtrans — gerbang idempotensi webhook)

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | `transactions.reference_id` entri `topup` menunjuk kolom ini |
| wallet_id | UUID NOT NULL FK → wallets | |
| order_id | TEXT UNIQUE NOT NULL | `order_id` yang dikirim ke Snap API; notifikasi Midtrans dicocokkan lewat kolom ini. CHECK panjang 1–50 (batas Midtrans) |
| amount | NUMERIC(19,2) NOT NULL | CHECK (amount > 0 AND amount = trunc(amount)) — rupiah utuh, `gross_amount` IDR Midtrans wajib integer; nominal notifikasi wajib sama dengan kolom ini |
| status | TEXT NOT NULL DEFAULT 'pending' | pending / success / failed / expired |
| source | TEXT NOT NULL DEFAULT 'midtrans' | midtrans / simulated (migrasi `000008`); simulasi = jalur cadangan demo, order_id `SIM-<hex>`, langsung success dalam satu tx |
| snap_token | TEXT | nullable — diisi setelah Snap API sukses |
| redirect_url | TEXT | nullable — untuk melanjutkan pembayaran yang masih pending |
| settled_at | TIMESTAMPTZ | terisi saat pending → success; `chk_topups_settled_at`: terisi ⇔ status `success` |

*Aturan idempotensi:* credit wallet hanya terjadi pada transisi `pending → success`, dalam SATU transaksi dengan `SELECT ... FOR UPDATE` baris `topups` + lock wallet + insert ledger. Notifikasi duplikat menemukan status sudah `success` → no-op (tetap 200 ke Midtrans).

**`payment_requests`**

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| merchant_id | UUID NOT NULL FK → merchants | |
| amount | NUMERIC(19,2) NOT NULL | CHECK (amount > 0) |
| description | TEXT | NULL = tanpa deskripsi; CHECK 1–255 karakter (`domain.MaxPaymentDescriptionLen`) |
| callback_url | TEXT NOT NULL | Bisa override default merchant per-invoice; CHECK tidak kosong |
| status | TEXT NOT NULL DEFAULT 'pending' | pending / paid / expired / refunded |
| paid_by_user_id | UUID FK → users | NULL sampai dibayar |
| expires_at | TIMESTAMPTZ NOT NULL | dari TTL configurable (PRD Bagian 9.3) |
| paid_at | TIMESTAMPTZ | |
| created_at / updated_at | TIMESTAMPTZ NOT NULL | `created_at` diisi Go (dasar `expires_at`) |

*Constraint:* `chk_payment_requests_expiry` (`expires_at > created_at`); `chk_payment_requests_paid` — `paid_at` & `paid_by_user_id` terisi bersamaan, tepat untuk status `paid`/`refunded` (refund selalu penuh). TTL 5 menit–7 hari (default 24 jam) aturan domain, bukan CHECK (kebijakan bisa berubah).

*Idempotensi checkout (T2.4, tiga lapis):* Idempotency-Key → baris ini dikunci `FOR NO KEY UPDATE` dan hanya `pending` (belum lewat `expires_at`) yang bisa jadi `paid`; dibayar user yang sama → respons direkonstruksi → `uq_transactions_payment_request_type` di ledger.

**`transactions`** (ledger utama — audit trail semua pergerakan saldo)

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| wallet_id | UUID FK → wallets, nullable | |
| merchant_id | UUID FK → merchants, nullable | |
| payment_request_id | UUID FK → payment_requests, nullable | terisi untuk payment/refund |
| type | TEXT NOT NULL | topup / topup_simulated / transfer_in / transfer_out / payment_in / payment_out / refund_in / refund_out |
| amount | NUMERIC(19,2) NOT NULL | selalu positif — arah ditentukan `type` |
| balance_after | NUMERIC(19,2) NOT NULL | snapshot saldo setelah entry ini, memudahkan audit tanpa replay penuh |
| reference_id | UUID | mengaitkan baris-baris dari satu event yang sama (mis. dua sisi transfer) |

*Constraint penting:* `CHECK ((wallet_id IS NOT NULL AND merchant_id IS NULL) OR (wallet_id IS NULL AND merchant_id IS NOT NULL))` — tepat satu pemilik per baris ("exclusive arc"), supaya satu tabel ini bisa jadi sumber tunggal untuk "semua transaksi" di admin panel (US5.1) tanpa perlu UNION dua tabel berbeda.

**`refunds`**

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| payment_request_id | UUID NOT NULL FK → payment_requests | |
| merchant_id | UUID NOT NULL FK → merchants | denormalized untuk query tanpa join |
| amount | NUMERIC(19,2) NOT NULL | MVP: selalu sama dengan amount payment (refund penuh, bukan partial) |
| status | TEXT NOT NULL | succeeded / failed — **tanpa pending** (refund sinkron dalam satu tx, T2.9) |
| reason | TEXT | alasan merchant, 1–255 karakter (NULL = tanpa alasan) |
| failure_code | TEXT | `insufficient_merchant_balance` / `wallet_balance_limit`; terisi ⇔ failed |
| reference_id | UUID NOT NULL UNIQUE | UUIDv5 Idempotency-Key — backstop bila state Redis hilang |
| processed_at | TIMESTAMPTZ NOT NULL | |

*Refund penuh sekali, tiga lapis:* status invoice `refunded` (baris invoice dikunci), `uq_refunds_succeeded` (maks. satu refund sukses per invoice; refund gagal boleh berulang), UNIQUE ledger `(payment_request_id, type)`. Urutan lock = checkout: `payment_requests → wallets → merchants`.

**`webhook_logs`** (pengiriman keluar: PaySim → merchant)

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| merchant_id | UUID NOT NULL FK → merchants | |
| event_type | TEXT NOT NULL | payment.succeeded / refund.succeeded / refund.failed |
| payload | JSONB NOT NULL | body webhook yang dikirim |
| target_url | TEXT NOT NULL | |
| status | TEXT NOT NULL DEFAULT 'pending' | pending / delivered / retrying / failed |
| attempt_count | INT NOT NULL DEFAULT 0 | |
| next_retry_at | TIMESTAMPTZ | dipakai worker retry untuk cari job yang jatuh tempo |
| response_status_code | INT | HTTP status dari endpoint merchant di percobaan terakhir |

**`refresh_tokens`**

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | UUID PK | |
| user_id | UUID NOT NULL FK → users | |
| family_id | UUID NOT NULL | satu family = satu sesi login; token hasil rotasi mewarisi family_id. Dipakai untuk deteksi reuse (revoke seluruh family) |
| token_hash | TEXT UNIQUE NOT NULL | hash, bukan plaintext |
| expires_at | TIMESTAMPTZ NOT NULL | |
| revoked | BOOLEAN NOT NULL DEFAULT false | |

*Aturan locking sesi:* rotasi refresh token, logout, dan logout-all mengunci baris `users` pemilik lebih dulu (`SELECT ... FOR NO KEY UPDATE`), baru membaca/mengubah `refresh_tokens` di statement berikutnya — urutan lock selalu `users → refresh_tokens`. Tanpa itu (READ COMMITTED) logout yang menunggu baris token yang sedang dirotasi tidak melihat token pengganti yang baru di-INSERT, sehingga sesi lolos dari logout.

## 4. DDL Lengkap

```sql
CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    email TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('user', 'merchant', 'admin')),
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_users_email_lower CHECK (email = lower(email)) -- ditambahkan via migrasi 000005
);

CREATE TABLE wallets (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    user_id UUID NOT NULL UNIQUE REFERENCES users(id),
    balance NUMERIC(19,2) NOT NULL DEFAULT 0 CHECK (balance >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE merchants (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    user_id UUID NOT NULL UNIQUE REFERENCES users(id),
    business_name TEXT NOT NULL,
    api_key_hash TEXT NOT NULL UNIQUE,
    callback_url TEXT NOT NULL,
    balance NUMERIC(19,2) NOT NULL DEFAULT 0 CHECK (balance >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE refresh_tokens (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    user_id UUID NOT NULL REFERENCES users(id),
    family_id UUID NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_refresh_tokens_user_id ON refresh_tokens(user_id);
CREATE INDEX idx_refresh_tokens_family_id ON refresh_tokens(family_id);

CREATE TABLE topups (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    wallet_id UUID NOT NULL REFERENCES wallets(id),
    order_id TEXT NOT NULL UNIQUE CHECK (char_length(order_id) BETWEEN 1 AND 50), -- dikirim ke Midtrans Snap; kunci lookup notifikasi webhook
    amount NUMERIC(19,2) NOT NULL CHECK (amount > 0 AND amount = trunc(amount)), -- rupiah utuh (gross_amount IDR wajib integer)
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'success', 'failed', 'expired')),
    snap_token TEXT,   -- nullable, diisi setelah Snap API sukses
    redirect_url TEXT, -- nullable, untuk melanjutkan pembayaran pending
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at TIMESTAMPTZ, -- terisi saat status pending → success (bersamaan dengan credit wallet)
    CONSTRAINT chk_topups_settled_at CHECK ((status = 'success') = (settled_at IS NOT NULL))
);
-- 000008_add_topups_source
ALTER TABLE topups
    ADD COLUMN source TEXT NOT NULL DEFAULT 'midtrans' CHECK (source IN ('midtrans', 'simulated'));
CREATE INDEX idx_topups_wallet_id ON topups(wallet_id, created_at DESC);

CREATE TABLE payment_requests (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    merchant_id UUID NOT NULL REFERENCES merchants(id),
    amount NUMERIC(19,2) NOT NULL CHECK (amount > 0),
    description TEXT,
    callback_url TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'paid', 'expired', 'refunded')),
    paid_by_user_id UUID REFERENCES users(id),
    expires_at TIMESTAMPTZ NOT NULL,
    paid_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 000009 (versi final): description CHECK 1–255, callback_url <> '', chk_payment_requests_expiry,
-- chk_payment_requests_paid; idx_payment_requests_status DIHAPUS (kardinalitas rendah, tidak ada query).
CREATE INDEX idx_payment_requests_merchant_id ON payment_requests(merchant_id, created_at DESC);
CREATE INDEX idx_payment_requests_expires_at
    ON payment_requests(expires_at) WHERE status = 'pending';
-- 000009 juga menambah ke transactions (di bawah): fk_transactions_payment_request,
--   chk_transactions_payment_request CHECK ((type IN ('payment_in','payment_out','refund_in','refund_out'))
--     = (payment_request_id IS NOT NULL)),
--   UNIQUE INDEX uq_transactions_payment_request_type ON (payment_request_id, type) WHERE payment_request_id IS NOT NULL

CREATE TABLE transactions (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    wallet_id UUID REFERENCES wallets(id),
    merchant_id UUID REFERENCES merchants(id),
    payment_request_id UUID REFERENCES payment_requests(id), -- FK baru dipasang di migrasi payment_requests (lihat Bagian 7)
    type TEXT NOT NULL CHECK (type IN (
        'topup', 'topup_simulated', 'transfer_in', 'transfer_out',
        'payment_in', 'payment_out', 'refund_in', 'refund_out'
    )),
    amount NUMERIC(19,2) NOT NULL CHECK (amount > 0),
    balance_after NUMERIC(19,2) NOT NULL,
    reference_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_exactly_one_owner CHECK (
        (wallet_id IS NOT NULL AND merchant_id IS NULL) OR
        (wallet_id IS NULL AND merchant_id IS NOT NULL)
    )
);
CREATE INDEX idx_transactions_wallet_id ON transactions(wallet_id, created_at DESC);
CREATE INDEX idx_transactions_merchant_id ON transactions(merchant_id, created_at DESC);
CREATE INDEX idx_transactions_reference_id ON transactions(reference_id);
-- 000014 (panel admin T3.10): seluruh ledger terbaru dulu, keyset tanpa filter pemilik.
CREATE INDEX idx_transactions_created_at ON transactions(created_at DESC, id DESC);

CREATE TABLE refunds (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    payment_request_id UUID NOT NULL REFERENCES payment_requests(id),
    merchant_id UUID NOT NULL REFERENCES merchants(id),
    amount NUMERIC(19,2) NOT NULL CHECK (amount > 0),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'succeeded', 'failed')),
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ
);
CREATE INDEX idx_refunds_payment_request_id ON refunds(payment_request_id);
-- 000015 (riwayat refund US5.4 + admin): keyset (processed_at, id) — menggantikan
-- idx_refunds_merchant_id. Kolom refunds yang berlaku: lihat db/migrations/000012 (status
-- succeeded/failed tanpa pending, failure_code, reference_id UNIQUE).
CREATE INDEX idx_refunds_merchant_processed ON refunds(merchant_id, processed_at DESC, id DESC);
CREATE INDEX idx_refunds_processed ON refunds(processed_at DESC, id DESC);

CREATE TABLE webhook_logs (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    merchant_id UUID NOT NULL REFERENCES merchants(id),
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    target_url TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'delivered', 'retrying', 'failed')),
    attempt_count INT NOT NULL DEFAULT 0,
    last_attempted_at TIMESTAMPTZ,
    next_retry_at TIMESTAMPTZ,
    response_status_code INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_webhook_logs_merchant_id ON webhook_logs(merchant_id);
CREATE INDEX idx_webhook_logs_status ON webhook_logs(status);
CREATE INDEX idx_webhook_logs_next_retry_at
    ON webhook_logs(next_retry_at) WHERE status = 'retrying';
-- Skema webhook_logs yang berlaku (payment_request_id, lease klaim, last_error, delivered_at)
-- ada di db/migrations/000011; 000013 = (payment_request_id, created_at DESC) untuk ringkasan
-- webhook per invoice; 000014 = (created_at DESC, id DESC) untuk daftar admin.
```

## 5. Strategi Konkurensi & Locking

Pola dasar untuk **semua** operasi yang mengubah saldo (top-up, transfer, payment, refund): kunci baris dengan `SELECT ... FOR UPDATE` di dalam satu DB transaction sebelum membaca/mengubah saldo.

```sql
BEGIN;

-- Transfer P2P melibatkan DUA wallet — kunci dalam urutan ID yang KONSISTEN
-- (mis. selalu ID lebih kecil dulu), apa pun arah transfernya
SELECT balance FROM wallets WHERE id = $id_lebih_kecil FOR UPDATE;
SELECT balance FROM wallets WHERE id = $id_lebih_besar FOR UPDATE;

-- cek saldo cukup di application code, lalu:
UPDATE wallets SET balance = balance - $amount, updated_at = now()
    WHERE id = $pengirim_id;
UPDATE wallets SET balance = balance + $amount, updated_at = now()
    WHERE id = $penerima_id;

INSERT INTO transactions (wallet_id, type, amount, balance_after, reference_id)
    VALUES ($pengirim_id, 'transfer_out', $amount, $saldo_baru_pengirim, $ref_id);
INSERT INTO transactions (wallet_id, type, amount, balance_after, reference_id)
    VALUES ($penerima_id, 'transfer_in', $amount, $saldo_baru_penerima, $ref_id);

COMMIT;
```

**Kenapa urutan locking harus konsisten:** kalau dua transfer terjadi bersamaan antara wallet A dan B tapi arah berlawanan (A→B dan B→A), dan masing-masing mengunci wallet dalam urutan berbeda, keduanya bisa saling menunggu selamanya (**deadlock**). Solusi standarnya: selalu kunci wallet dengan ID lebih kecil dulu, terlepas dari arah transfernya. Ini detail yang gampang terlewat tapi sering jadi pembeda antara "paham transaction" dan "paham transaction secara mendalam."

Constraint `balance >= 0` di level database (Bagian 4) adalah lapisan pertahanan kedua — kalaupun ada bug di application code, database akan menolak update yang membuat saldo negatif.

**Urutan lock kanonik antar tabel (T2.4).** Selain urutan antar wallet, setiap jalur yang mengunci lebih dari satu jenis baris memakai urutan tabel yang sama:

| Jalur | Urutan lock |
|---|---|
| Checkout invoice (T2.4), refund (T2.11) | `payment_requests` → `wallets` → `merchants` |
| Webhook top-up | `topups` → `wallets` |
| Refresh token / logout | `users` → `refresh_tokens` |

Semua lock baris memakai `FOR NO KEY UPDATE` (tidak bentrok dengan `FOR KEY SHARE` milik INSERT anak ber-FK). Memory repository menolak urutan jalur invoice yang terbalik (`errLockOrder`) dan INSERT entri ledger merchant/ber-invoice sebelum induknya dikunci (`errParentNotLocked`) — mutex global memory tidak pernah deadlock, jadi hanya guard ini yang menangkap pola yang di Postgres berpotensi deadlock.

**Idempotensi checkout tiga lapis:** (1) Idempotency-Key (fingerprint = path param + body); (2) baris invoice dikunci pertama — hanya `pending` yang belum lewat `expires_at` bisa jadi `paid`, dan invoice yang sudah dibayar user yang sama dijawab dengan hasil yang sama dari ledger walau key berbeda; (3) UNIQUE parsial `(payment_request_id, type)`. Terbukti di Postgres: tanpa lock invoice, 20 pembayar serentak tetap hanya satu yang tercatat — sisanya ditolak lapis 3 (`23505`).

## 6. Desain Redis — Idempotency-Key

*Direvisi sebelum T2.5 (desain awal `idempotency:{endpoint}:{key}` tanpa pemilik dan tanpa hash payload — user lain dengan key sama bisa membaca response orang lain, dan payload berbeda dengan key sama diam-diam dibalas response lama).*

```
Key:    idempotency:{user_id}:{endpoint}:{idempotency_key}
Value:  hash Redis { status: processing | completed, token, hash, code?, ctype?, body? }
TTL:    processing IDEMPOTENCY_PROCESSING_TTL (60s, wajib > HTTP_REQUEST_TIMEOUT),
        completed IDEMPOTENCY_COMPLETED_TTL (24h)
```

- **`user_id`** = pemilik dari `Principal` (JWT). Untuk Payment API merchant (Fase 2) = user pemilik merchant dari API key. Tanpa pemilik di key, dua user dengan key sama saling bentrok/membaca response.
- **`endpoint`** = nama tetap per route (`wallet.transfer`, `wallet.topup_simulated`, `payment.refund`), bukan path mentah.
- **`idempotency_key`** = header `Idempotency-Key` (**wajib**), 1–255 karakter ASCII terlihat; kosong/format salah → `400 VALIDATION_ERROR`.
- **`hash`** = SHA-256 body JSON **ter-kanonikalisasi** (decode generik lalu marshal ulang, angka dipertahankan lewat `json.Number`): spasi & urutan key tidak memengaruhi hash; nilai atau field yang berbeda memengaruhi. Body bukan JSON valid di-hash mentah (handler menolak 400, key dilepas). Generik di middleware, bukan per DTO — satu implementasi untuk semua endpoint.
- **`token`** = nilai acak per request, agar hanya pemilik `processing` yang boleh menyelesaikan/menghapus key — request yang sudah melewati TTL tidak menimpa milik request lain.
- Setiap operasi = **satu skrip Lua** (atomik): Begin (`EXISTS` → `HGETALL` atau `HSET` + `PEXPIRE` — setara `SET NX` sekaligus membaca state lama), Complete & Release (cek `token` lalu `HSET`/`DEL`). Implementasi `internal/repository/redis/idempotency.go`, kontrak `repotest.RunIdempotencyStoreContract` (memory + Redis asli).

Endpoint yang dicakup: `POST /api/wallet/transfer`, `POST /api/wallet/topup/simulated`, refund (Fase 2); create-payment (Fase 2, PRD US3.4) memakai pola yang sama. `POST /api/wallet/topup` (Midtrans) tidak dicakup — retry hanya membuat top-up `pending` baru tanpa saldo berpindah (dibatasi rate limit T4.2).

Alur:
1. Validasi header → hitung `hash` → Begin (ambil key bila belum ada, status `processing`).
2. Key sudah ada:
   - `hash` berbeda → `422 IDEMPOTENCY_KEY_REUSED` (berlaku untuk `processing` maupun `completed`).
   - `processing` → `409 IDEMPOTENCY_IN_PROGRESS`.
   - `completed` → kembalikan `code` + `ctype` + `body` tersimpan tanpa memproses ulang (header `Idempotent-Replayed: true`, `Cache-Control: no-store`).
3. Key diambil request ini → proses dengan `reference_id` deterministik (lihat bawah). Hasil:
   - **Deterministik (2xx, 422)** → Complete: status `completed` + `code`/`ctype`/`body`, TTL 24 jam (hanya bila `token` masih milik request ini).
   - **Tidak deterministik (400 isi body, 403, 404, 409, 499, 503, 500, panic)** → Release (bila `token` cocok) agar klien bisa mengulang; kondisi seperti akun nonaktif/penerima tidak ada bisa berubah.
   - Complete/Release memakai ctx terpisah (`WithoutCancel` + 3 dtk): tetap jalan walau client sudah pergi (499). Gagal → dicatat (`c.Error`); key kedaluwarsa sendiri, response yang gagal disimpan tetap aman lewat backstop.
4. Redis tidak terjangkau → `503` (fail closed); mutasi uang tidak dijalankan tanpa gerbang. Begin dibatasi 2 dtk (go-redis `ContextTimeoutEnabled`) — Redis yang menggantung tidak menahan request sampai deadline 10 dtk.

**Backstop di DB — `reference_id = UUIDv5(namespace PaySim, user_id + ":" + endpoint + ":" + idempotency_key)`.** Redis bisa kehilangan state *setelah* COMMIT (restart tanpa persistence, eviction, key `processing` kedaluwarsa saat respons hilang di jaringan). Retry dengan key sama lalu menghasilkan `reference_id` yang sama dan dicek **di dalam tx, setelah lock wallet pemilik** (lock menyerialkan dua retry serentak, statement sesudahnya membaca hasil commit yang lain):
- Transfer (`GetWalletTransactionByReference`, index `idx_transactions_reference_id`): `transfer_out` milik pengirim dengan `reference_id` sama sudah ada → tanpa debit baru; response direkonstruksi (`amount`, `balance_after` dari baris ledger, tujuan dari request) → 201 identik byte demi byte. `transfer_in` tujuan tidak ada (tujuan beda) atau `amount` beda → `422 IDEMPOTENCY_KEY_REUSED`. Dicek **sebelum** cek akun nonaktif/saldo: retry operasi yang sudah sukses tetap mendapat hasilnya. **Terbukti wajib setelah lock**: cek dipindah sebelum `LockByIDs` → 20 retry serentak di Postgres mendebit lebih dari sekali (memory tidak bisa melihatnya — mutex global).
- Top-up simulasi: `topups.order_id = "SIM-" + hex(reference_id)` (sudah `UNIQUE`); `id` tetap UUIDv7, ledger tetap `reference_id = topups.id`. Setelah lock wallet, `LockTopupByOrderID`: order sudah ada → kembalikan top-up itu tanpa credit baru (nominal beda → 422).
- Refund (Fase 2): pola sama di tabel `refunds`.

**Header wajib** di semua endpoint yang dicakup (diputuskan user): kosong → `400 VALIDATION_ERROR` (sebelum menyentuh Redis/DB). Klien membuat satu UUID per *aksi* user (bukan per percobaan ulang) dan memakai ulang key yang sama saat retry.

## 6b. Desain Redis — Rate Limit (T4.2)

```
Key:    ratelimit:{policy}:{subjek}     mis. ratelimit:auth.login:203.0.113.7
Value:  string TAT (theoretical arrival time, µs epoch), PEXPIRE = sampai jatah penuh kembali
```

- **GCRA** (setara token bucket, burst = limit, jatah pulih bertahap satu per `period/limit`) — satu skrip Lua per request, waktu dari `redis.call('TIME')` (bukan jam aplikasi). Fixed window tidak dipakai: mengizinkan 2× limit di sekitar batas jendela. Rumus sama di `domain.RateLimit.Allow/Refund` (dipakai limiter memory); kesetaraan dikunci `repotest.RunRateLimiterContract` (memory + Redis asli).
- **Subjek**: IP klien (IPv4 apa adanya, IPv6 per `/64`; `X-Forwarded-For` hanya dari `TRUSTED_PROXIES`), `user_id` dari JWT, atau SHA-256 email login ternormalisasi (email tidak tersimpan di Redis).
- **Hanya kegagalan yang dihitung** (login per email): jatah dihabiskan di muka secara atomik, lalu dikembalikan (`Refund`) bila response bukan 401 — tebakan serentak tidak bisa melewati batas sebelum kegagalan pertama tercatat. **Trade-off**: penyerang bisa menjaga jatah email korban kosong (10 tebakan, lalu 1 per 90 dtk) → korban terkunci (lihat README); mitigasi opsional kunci `(email, IP)` + batas email global longgar.
- **Redis gagal/lambat → limiter lokal (memory, GCRA sama)**: batas tunggu `RATE_LIMIT_REDIS_TIMEOUT` (250 ms), lalu circuit breaker 5 dtk (request berikutnya langsung lokal, tanpa menunggu timeout lagi); setelah itu half-open — tepat **satu** request menjadi probe ke Redis, sisanya tetap lokal sampai probe berhasil (breaker tertutup) atau gagal (terbuka 5 dtk lagi). ERROR dicatat sekali per gangguan. Beda dengan Idempotency (fail closed): rate limit mati tidak boleh membuat login mustahil.

| Policy | Subjek | Default | Env |
|---|---|---|---|
| `auth.register` (user + merchant berbagi) | IP | 10 / jam | `RATE_LIMIT_REGISTER` |
| `auth.login` | IP | 10 / menit | `RATE_LIMIT_LOGIN` |
| `auth.login_email` | email, hanya 401 | 10 / 15 menit | `RATE_LIMIT_LOGIN_EMAIL` |
| `auth.refresh` | IP | 30 / menit | `RATE_LIMIT_REFRESH` |
| `auth.logout` | IP | 30 / menit | `RATE_LIMIT_LOGOUT` |
| `wallet.transfer` | user | 20 / menit | `RATE_LIMIT_TRANSFER` |
| `wallet.topup` (Midtrans) | user | 5 / menit | `RATE_LIMIT_TOPUP` |
| `wallet.topup_simulated` | user | 10 / menit | `RATE_LIMIT_TOPUP_SIMULATED` |

Response: `429 RATE_LIMITED` + `Retry-After`; header `RateLimit-Policy: "nama";q=10;w=60` dan `RateLimit: "nama";r=sisa;t=detik` (draft IETF; `RateLimit` untuk rule yang hanya menghitung kegagalan hanya dikirim saat 429). Rate limit dipasang **sebelum** Idempotency — request yang ditolak tidak mengambil Idempotency-Key.

## 7. Urutan Migrasi

Mengikuti dependency foreign key, sesuai konvensi `golang-migrate`. Migrasi yang sudah di-apply tidak pernah diedit — perubahan skema selalu lewat file baru, sehingga nomor rencana di bawah bergeser.

1. `000001_create_users` ✅
2. `000002_create_wallets` ✅
3. `000003_create_merchants` ✅
4. `000004_create_refresh_tokens` ✅
5. `000005_add_users_email_lower_check` ✅ — sisipan T1.2 (bukan bagian rencana awal)
6. `000006_create_transactions` ✅ — T1.8, sebelum `payment_requests`: kolom `payment_request_id` sementara tanpa FK
7. `000007_create_topups` ✅ — sebelum T1.13; gerbang idempotensi webhook Midtrans (sisipan, bukan bagian rencana awal)
8. `000008_add_topups_source` ✅ — T1.16 (top-up simulasi memakai tabel `topups`; sisipan)
9. `000009_create_payment_requests` ✅ — T2.1, sekaligus `fk_transactions_payment_request`, `chk_transactions_payment_request` (entri payment/refund ⇔ menunjuk invoice), dan UNIQUE parsial `uq_transactions_payment_request_type` (maks. satu entri per invoice per tipe)
10. `000010_add_merchants_webhook_secret` ✅ — T2.6, `merchants.webhook_secret_enc BYTEA` (nullable, terenkripsi AES-256-GCM)
11. `000011_create_webhook_logs` ✅ — T2.7 (dikerjakan sebelum refund)
12. `000012_create_refunds` ✅ — T2.9 (+ `uq_webhook_logs_payment_event` dipersempit ke `payment.succeeded`)
13. `000013_add_webhook_logs_payment_index` ✅ — T3.7, ringkasan webhook terbaru per invoice (daftar invoice merchant)
14. `000014_add_admin_listing_indexes` ✅ — T3.10, daftar admin seluruh ledger & webhook (keyset `created_at, id`)
15. `000015_add_refunds_listing_indexes` ✅ — riwayat refund merchant & admin (keyset `processed_at, id`), menggantikan `idx_refunds_merchant_id`

**Sumber kebenaran skema = file di `db/migrations`** (sqlc juga membacanya). DDL di Bagian 4 adalah rancangan awal + catatan perubahan; bila berbeda, migrasi yang berlaku.

## 8. Langkah Selanjutnya

1. Desain arsitektur — struktur layer/folder, pembagian package, keputusan detail implementasi (GORM vs sqlc+pgx, dsb.)
2. Mulai eksekusi Tasks dari Fase 0
