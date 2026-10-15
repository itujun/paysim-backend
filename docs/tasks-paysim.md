# Tasks: PaySim

*Breakdown pekerjaan dari [PRD PaySim](https://claude.ai/artifact/7GiKc85zbaHJ93t2CSok6c), per fase. Urutan task di tiap fase mengikuti urutan pengerjaan yang masuk akal (task di atas jadi dasar task di bawahnya).*

**Ukuran (estimasi kasar, bisa beda tergantung jam terbang):** S = beberapa jam · M = ±1 hari kerja · L = beberapa hari

---

## Fase 0 — Scaffolding, CI/CD, Skeleton Database

*11 task — fondasi project sebelum fitur apa pun ditulis.*

| ID | Task | Ukuran |
|---|---|---|
| T0.1 | Init repo terpisah `paysim-backend` & `paysim-frontend` (konsisten dengan pola project sebelumnya) | S |
| T0.2 | Setup Go module + struktur folder Clean Architecture (`cmd/`, `internal/{handler,usecase,repository,domain}`, `pkg/`) | S |
| T0.3 | Setup Gin base server + endpoint health check | S |
| T0.4 | Setup koneksi PostgreSQL (pgx pool) + Redis | S |
| T0.5 | Setup `golang-migrate` + migration skeleton awal (tabel users, merchants minimal) | S |
| T0.6 | Setup structured logging (zap) + middleware request ID | S |
| T0.7 | Docker multi-stage Dockerfile + `docker-compose.yml` (app + postgres + redis) untuk dev lokal | M |
| T0.8 | Setup GitHub Actions CI (lint → test → build) | M |
| T0.9 | Setup Vite + React + TypeScript + Tailwind v4 + shadcn/ui | S |
| T0.10 | Setup ESLint + Prettier di frontend | S |
| T0.11 | README awal (cara menjalankan lokal) | S |

## Fase 1 — Auth + Wallet Inti

*18 task — fondasi identitas & saldo, termasuk integrasi Midtrans Sandbox.*

| ID | Task | Ukuran |
|---|---|---|
| T1.1 | Domain model `User` + `Merchant` | S |
| T1.2 | Endpoint register (user & merchant) dengan hashing Argon2id | S |
| T1.3 | Endpoint login — generate access + refresh token (JWT) | M |
| T1.4 | Refresh token rotation + endpoint refresh | M |
| T1.5 | Middleware JWT auth + RBAC per role | M |
| T1.6 | Endpoint logout (revoke refresh token) | S |
| T1.7 | Unit test alur auth | M |
| T1.8 | Domain model `Wallet` + `Transaction` (ledger) | S |
| T1.9 | Endpoint get balance | S |
| T1.10 | Endpoint transfer P2P — atomik dengan row-level locking / DB transaction | L |
| T1.11 | Test konkurensi eksplisit untuk transfer (N goroutine bersamaan dari saldo sama) | M |
| T1.12 | Setup akun developer Midtrans + baca dokumentasi Snap API | S |
| T1.13 | Endpoint create top-up transaction (panggil Snap API Midtrans) | M |
| T1.14 | Endpoint webhook receiver dari Midtrans + verifikasi signature | M |
| T1.15 | Logic credit saldo setelah webhook Midtrans terverifikasi (atomik) | M |
| T1.16 | Endpoint "Top-up Simulasi Instan" (jalur cadangan demo) | S |
| T1.17 | Endpoint riwayat transaksi (paginated + filter tipe/tanggal) | S |
| T1.18 | Integration test wallet dengan testcontainers-go | M |

## Fase 2 — Merchant Payment API, Webhook, Idempotency, Refund

*12 task — inti "provider" dari PaySim ke merchant-nya sendiri.*

| ID | Task | Ukuran |
|---|---|---|
| T2.1 | Domain model `PaymentRequest` (invoice) | S |
| T2.2 | Endpoint create payment request (merchant, dengan TTL configurable) | M |
| T2.3 | Job/scheduler auto-expire invoice yang lewat TTL | M |
| T2.4 | Endpoint checkout — bayar invoice pakai saldo wallet (atomik: debit user, credit balance merchant) | L |
| T2.5 | Middleware/util Idempotency-Key (simpan status request di Redis) | M |
| T2.6 | Implementasi HMAC-SHA256 signing untuk payload webhook keluar (PaySim → merchant) | S |
| T2.7 | Worker pool + goroutine untuk pengiriman webhook asinkron | L |
| T2.8 | Retry + exponential backoff webhook gagal, catat status di `WebhookLog` | M |
| T2.9 | Domain model `Refund` | S |
| T2.10 | Endpoint create refund (merchant-initiated, validasi status "paid") | M |
| T2.11 | Logic refund atomik (debit balance merchant, credit wallet user) + webhook `refund.succeeded`/`failed` | L |
| T2.12 | Unit + integration test: payment, webhook delivery, refund, idempotency | L |

## Fase 3 — Frontend

*12 task — satu React app, tampilan berbeda per role.*

| ID | Task | Ukuran |
|---|---|---|
| T3.1 | Setup routing + layout per role (RBAC di sisi FE) | M |
| T3.2 | Halaman login/register | S |
| T3.3 | Dashboard User — saldo, tombol top-up (2 jalur), riwayat transaksi | M |
| T3.4 | Flow top-up — integrasi Snap.js/redirect Midtrans + halaman status | M |
| T3.5 | Flow transfer P2P | S |
| T3.6 | Halaman checkout invoice (bayar payment request merchant) | M |
| T3.7 | Dashboard Merchant — API key, callback URL, daftar payment request, balance | M |
| T3.8 | Form create payment request dari UI merchant | S |
| T3.9 | Aksi refund dari sisi merchant (UI) | S |
| T3.10 | Dashboard Admin — semua transaksi, kelola user/merchant, log webhook + retry manual | L |
| T3.11 | Integrasi TanStack Query untuk semua data-fetching + error/loading states | M |
| T3.12 | Validasi form dengan Zod, konsisten dengan validasi backend | S |

## Fase 4 — Hardening

*9 task — siap production & siap didemokan.*

| ID | Task | Ukuran |
|---|---|---|
| T4.1 | Naikkan test coverage di area kritis (wallet, refund, idempotency) — review gap | M |
| T4.2 | Rate limiting middleware di endpoint sensitif | S |
| T4.3 | Load/concurrency test terdokumentasi (50–100 concurrent transfer/refund) | M |
| T4.4 | Setup observability (zap terstruktur, opsional Grafana Loki seperti project RBAC) | M |
| T4.5 | Dokumentasi API (OpenAPI/Swagger via swaggo) | S |
| T4.6 | Deployment ke VPS — provisioning, domain, TLS (Caddy) | M |
| T4.7 | CI/CD deploy pipeline (build image → push → deploy) | M |
| T4.8 | README final — rationale arsitektur, cara demo, akun contoh | S |
| T4.9 | Review akhir terhadap Definition of Done di PRD | S |

---

**Total: 62 task di 5 fase.**

## Langkah Selanjutnya

1. Database design — turunan dari entitas di Bagian 5.1 PRD (User, Wallet, Merchant, Transaction, PaymentRequest, Refund, WebhookLog)
2. Desain arsitektur — struktur layer, pembagian package, keputusan detail implementasi
3. Mulai eksekusi dari Fase 0
