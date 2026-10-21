# Load & Concurrency Test (T4.3)

Bukti DoD PRD: *"hasil load/concurrency test terdokumentasi (50–100 concurrent transfer/refund request, saldo akhir terbukti konsisten)"*.

## Kenapa lewat HTTP, padahal suite konkurensi Go sudah ada?

Suite Go (`wallettest`, `paymenttest`, testcontainers) memanggil usecase + Postgres langsung — mesin diuji di bengkel. Load test ini *test drive*: request melewati seluruh tumpukan produksi yang tidak disentuh suite Go — parsing JSON, `Auth`, `Idempotency` di **Redis asli**, pool koneksi berukuran produksi (**10**, suite Go memakai 150), deadline request, serialisasi respons — dengan server dari image Docker yang sama dengan deploy.

## Kriteria lulus = invarian uang, bukan "semua 201"

Setiap skenario punya hasil yang **bisa dihitung pasti**. Hot-spot dengan saldo untuk 70 transfer **wajib** menghasilkan 70×201 + 30×422 — "100×201" di sana berarti *double spending*. Latensi dicatat sebagai observasi (bergantung mesin), bukan gerbang.

Tiga lapis bukti, masing-masing berdiri sendiri:

1. **Hasil per request** (threshold k6): jumlah tiap status per skenario tepat; status di luar daftar yang diharapkan (5xx, 429, deadlock) = gagal.
2. **Invarian saldo lewat API** (`teardown` k6): saldo akhir setiap akun = hitungan manual.
3. **Rekonsiliasi SQL** (`scripts/loadtest.sh`) untuk semua akun milik run: saldo = Σ ledger, rantai `balance_after` utuh (entri ke-n = entri ke-(n−1) ± nominal → tidak ada *lost update*), snapshot terakhir = saldo, tidak ada saldo negatif, setiap `transfer_out` punya tepat satu `transfer_in`.

## Skenario

| # | Skenario | Beban | Membuktikan | Hasil wajib |
|---|---|---|---|---|
| S1 | Hot-spot | 100 transfer serentak dari **satu** wallet berisi tepat 70 × Rp1.000,50 | lock baris wallet (tanpa *double spending*) | 70×201 + 30×422 `INSUFFICIENT_BALANCE`, saldo pengirim 0,00 |
| S2 | Silang | 50 A→B ∥ 50 B→A serentak, nominal beda per arah | urutan lock kanonik (tanpa deadlock) | 100×201, saldo A/B tepat |
| S3 | Retry badai | 100 request serentak dengan **Idempotency-Key sama** | idempotensi (Redis + backstop DB) | hanya 201 (asli/replay) atau 409 `IDEMPOTENCY_IN_PROGRESS`; didebit tepat sekali |
| S4 | Checkout badai | 100 user berbeda membayar **satu** invoice | lock invoice + UNIQUE ledger | 1×201 + 99×409 `PAYMENT_ALREADY_PAID` |
| S5 | Refund badai | 100 refund serentak (key berbeda) untuk invoice S4 | refund tepat sekali | 1×201 `succeeded` + 99×409 `PAYMENT_ALREADY_REFUNDED`, saldo merchant 0 |
| S6 | Refund massal | 100 refund serentak untuk 100 invoice berbeda milik **satu** merchant | kontensi lock merchant | 100×201 `succeeded`, saldo merchant tepat 0 |
| S7 | Throughput | 50 VU × 20 dtk transfer Rp1,00 bolak-balik antar pasangan berbeda | beban tersebar | semua 201, total uang pool tetap |

Fixture (108 akun, 100 invoice terbayar) dibuat lewat API di `setup()` dengan prefix email `lt-<RUN_ID>-` — tidak menyentuh data lain, bisa dijalankan berulang.

## Menjalankan

```bash
# server dengan rate limit mati (100 aksi serentak satu user memang melampaui limit produksi)
# dan top-up simulasi aktif (dana fixture)
RATE_LIMIT_ENABLED=false docker compose up -d --build api
make obs-up      # opsional: observasi Prometheus (pool vs lock)
make loadtest    # k6 + rekonsiliasi SQL; exit ≠ 0 bila satu invarian pun dilanggar

docker compose up -d api   # kembalikan rate limit
```

Log dan ringkasan JSON per run ada di `loadtest/results/` (diabaikan git).

## Hasil (2026-10-21)

Lingkungan: laptop 4 vCPU, Docker Desktop (VM 1,7 GiB), k6 v2.3.0 **di mesin yang sama** (berebut CPU dengan server), `DATABASE_MAX_CONNS=10`, PostgreSQL 18 + Redis 8 di container.

**Kebenaran — tiga run berturut-turut, semuanya lulus.** Run terakhir: 108 akun, 10.440 entri ledger direkonsiliasi tanpa pelanggaran.

| Skenario | Hasil | p50 | p95 | p99 |
|---|---|---|---|---|
| S1 hot-spot | 70×201 + 30×422 | 839 ms | 1.140 ms | 1.197 ms |
| S2 silang | 100×201 | 548 ms | 976 ms | 1.004 ms |
| S3 retry badai | 85×201 (asli + replay) + 15×409, debit 1× | 50 ms | 165 ms | 171 ms |
| S4 checkout badai | 1×201 + 99×409 | 169 ms | 238 ms | 245 ms |
| S5 refund badai | 1×201 + 99×409 | 265 ms | 370 ms | 407 ms |
| S6 refund massal | 100×201 | 751 ms | 1.357 ms | 1.409 ms |
| S7 throughput | 4.795 transfer / 20 dtk ≈ **240 transfer/dtk**, 0 gagal | 201 ms | 268 ms | 335 ms |

**Di mana waktu habis?** Metrik Prometheus (T4.4) selama jendela uji: p99 antre **pool koneksi 470 ms** vs p99 tunggu **lock wallet 133 ms** dan lock invoice 46 ms. Pada 100 request serentak, antrean terbesar ada di pool (10 koneksi), bukan di row lock. S1/S6 lambat karena memang **serial by design**: 100 transaksi pada satu baris wallet/merchant hanya bisa berjalan satu per satu. Itulah harga kebenaran, dan yang bisa diturunkan adalah antrean pool, bukan lock-nya.

## Bukti test ini bisa gagal (mutation)

Server dibangun ulang dengan bug yang sengaja disuntikkan, lalu `make loadtest` dijalankan:

| Mutasi | Ditangkap oleh | Gejala |
|---|---|---|
| `FOR NO KEY UPDATE` dihapus dari `LockWalletsByIDs` | ketiga lapis | S1 **100×201** dengan saldo untuk 70 (*double spending*); penerima tercatat Rp11.005,50 padahal ledger Rp100.050 (*lost update*); S2 79×503 + 20×500 (deadlock); SQL: saldo ≠ Σ ledger di banyak akun pool |
| `FOR NO KEY UPDATE` dihapus dari `LockPaymentRequestByID` | lapis 1 | S4 7×500 (pembayaran ganda diblok UNIQUE ledger lapis 3 — uang aman, tapi klien melihat 500); S5 10×201 (refund berstatus `failed` tercatat berulang) |
| Invarian teardown diubah salah satu sen | lapis 2 | k6 exit 99, `checks{kind:invariant}` 90% |

Temuan dari mutasi kedua: refund `201` berstatus `failed` sempat dihitung sama dengan sukses. Kini hasil refund dicatat bersama statusnya (`201:succeeded` / `201:failed`).
