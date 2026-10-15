# PRD: PaySim — Simulasi Payment Gateway & E-Wallet

*Dokumen requirement — Fase 2 dari roadmap portofolio (setelah riset pasar & pemilihan opsi), sebelum Tasks, Database Design, dan Arsitektur. Semua pertanyaan terbuka di draft awal sudah diputuskan — lihat Bagian 9.*

---

## 1. Ringkasan

PaySim adalah simulasi sistem payment gateway + e-wallet bergaya Midtrans/Xendit yang disederhanakan: pengguna punya dompet digital (wallet), merchant bisa menerima pembayaran lewat API, dan sistem mengirim notifikasi webhook otomatis saat pembayaran berhasil. Alur top-up terintegrasi dengan **Midtrans Sandbox sungguhan**, sehingga PaySim mendemonstrasikan dua arah integrasi payment sekaligus: sebagai *consumer* API pihak ketiga (top-up lewat Midtrans) dan sebagai *provider* API bagi merchant-nya sendiri (webhook ke merchant). Dibangun dengan Go (backend) + React/TypeScript (frontend) sebagai portofolio untuk melamar kerja dan menarik klien freelance di Indonesia.

**Bukan** payment processor sungguhan — meski terhubung ke Midtrans, semuanya berjalan di mode **sandbox/testing resmi**, jadi tidak ada uang asli yang berpindah dan tidak menyentuh rekening bank sungguhan.

## 2. Latar Belakang

Di dunia nyata, merchant butuh cara menerima pembayaran digital tanpa membangun infrastruktur pembayaran sendiri, dan pengguna butuh dompet sederhana untuk menyimpan saldo serta membayar/transfer. PaySim mensimulasikan hubungan ini secara end-to-end: **Midtrans Sandbox → Wallet ↔ End User ↔ Merchant ↔ Notifikasi Webhook** — domain yang dipilih karena paling presisi mencerminkan kebutuhan riil di lowongan Golang Indonesia (fintech/banking mendominasi permintaan pasar).

## 3. Tujuan

**Tujuan produk** — sistem harus bisa: registrasi & autentikasi tiga role (user/merchant/admin), mengelola saldo wallet dengan aman (termasuk top-up lewat sandbox gateway sungguhan), memproses payment request & refund dari merchant, dan mengirim notifikasi webhook yang andal.

**Tujuan portofolio** — proyek ini harus membuktikan secara konkret:
- Penanganan race condition pada data finansial (saldo, termasuk saat refund)
- Pola Idempotency-Key untuk endpoint yang aman di-retry
- Worker pool + retry/backoff untuk pengiriman webhook asinkron
- Keamanan webhook lewat HMAC signing
- **Integrasi API pihak ketiga sungguhan** (Midtrans Sandbox) — membaca dokumentasi eksternal, memverifikasi webhook signature dari provider asli, menangani callback asinkron dari sistem di luar kendali sendiri
- RBAC di sisi frontend (melanjutkan pola yang sudah pernah dikerjakan di project RBAC sebelumnya)

## 4. Role Pengguna

| Role | Deskripsi |
|---|---|
| **End User** | Punya wallet, bisa top-up (via Midtrans Sandbox), transfer, bayar invoice merchant, lihat riwayat |
| **Merchant** | Bisnis yang menerima pembayaran lewat API, punya balance/ledger sendiri, API key & callback URL sendiri, bisa mengajukan refund |
| **Admin** | Operator platform — mengawasi semua transaksi, user, merchant, refund, dan status webhook |

Frontend dibangun sebagai **satu aplikasi React** dengan routing & tampilan berbeda per role (bukan tiga aplikasi terpisah) — pola yang sama seperti RBAC project sebelumnya, tinggal diterapkan ulang.

## 5. Ruang Lingkup

### 5.1 Termasuk (In Scope — MVP)

**Epic 1 — Autentikasi & Otorisasi**
- US1.1 — Sebagai calon pengguna, saya bisa mendaftar dengan email & password agar bisa mengakses wallet saya.
  *AC: password di-hash Argon2id; email unik; validasi format & kekuatan password.*
- US1.2 — Sebagai pengguna terdaftar, saya bisa login dan mendapat access + refresh token agar sesi saya aman.
  *AC: access token berumur pendek (±15 menit) dengan refresh token rotation; logout menghapus refresh token.*
- US1.3 — Sebagai bisnis, saya bisa mendaftar sebagai Merchant agar bisa memakai Payment API.
  *AC: merchant mendapat API key unik; role terpisah dari end-user.*
- US1.4 — Sebagai sistem, akses tiap endpoint dibatasi sesuai role agar tidak ada akses tidak sah.
  *AC: middleware RBAC menolak akses lintas-role dengan HTTP 403.*

**Epic 2 — Wallet & Saldo**
- US2.1 — Sebagai pengguna, saya bisa top-up saldo lewat **Midtrans Sandbox** agar dompet saya terisi lewat alur pembayaran yang realistis.
  *AC: PaySim membuat transaksi di Midtrans Sandbox (Snap API) saat user memilih top-up; saldo bertambah HANYA setelah PaySim menerima & memverifikasi webhook notifikasi asli dari Midtrans (bukan optimistic update di sisi client); penambahan saldo tetap atomik & tercatat sebagai transaksi credit.*
- US2.2 — Sebagai reviewer/demo user, saya bisa memakai jalur **"Top-up Simulasi Instan"** sebagai cadangan kalau sandbox Midtrans sedang tidak bisa diakses, supaya demo tidak terhambat.
  *AC: jalur ini diberi label jelas sebagai mode simulasi/demo (bukan default), tetap tercatat sebagai transaksi credit, tetap atomik.*
- US2.3 — Sebagai pengguna, saya bisa melihat saldo saya secara real-time.
- US2.4 — Sebagai pengguna, saya bisa transfer saldo ke pengguna lain.
  *AC: transfer gagal total (rollback) jika saldo tidak cukup; tidak ada race condition saat dua transfer dari akun sama terjadi bersamaan (dibuktikan lewat test konkuren eksplisit); debit pengirim + credit penerima dalam satu DB transaction.*
- US2.5 — Sebagai pengguna, saya bisa melihat riwayat transaksi saya (paginated, filter by tipe & tanggal).

**Epic 3 — Merchant Payment API**
- US3.1 — Sebagai merchant, saya bisa membuat payment request/invoice (jumlah, deskripsi, callback URL, durasi kedaluwarsa) lewat API.
  *AC: invoice punya status pending/paid/expired; TTL configurable oleh merchant (default 24 jam, lihat Bagian 9 poin 3 untuk rationale).*
- US3.2 — Sebagai pengguna, saya bisa membayar invoice merchant lewat halaman checkout sederhana memakai saldo wallet saya.
- US3.3 — Sebagai merchant, saya menerima notifikasi webhook ke callback URL saya saat pembayaran berhasil.
  *AC: payload ditandatangani HMAC-SHA256 dengan secret milik merchant; retry otomatis dengan exponential backoff (mis. maksimal 5 percobaan) jika endpoint merchant tidak merespons 2xx; saldo merchant bertambah sejumlah payment yang diterima.*
- US3.4 — Sebagai integrator API, saya bisa mengirim `Idempotency-Key` di endpoint create-payment, transfer, dan refund agar retry request saya tidak diproses dua kali.
  *AC: request kedua dengan idempotency-key & payload sama mengembalikan response identik tanpa efek samping tambahan.*

**Epic 4 — Refund**
- US4.1 — Sebagai merchant, saya bisa mengajukan refund untuk payment berstatus "paid" agar bisa membatalkan transaksi yang bermasalah.
  *AC: hanya payment "paid" yang eligible; refund tercatat dengan status baru "refunded"; operasi atomik — debit dari balance merchant, credit ke wallet user, dalam satu DB transaction; endpoint mendukung Idempotency-Key.*
- US4.2 — Sebagai user, saya menerima saldo kembali ke wallet saya secara otomatis saat merchant memproses refund atas pembayaran saya.
- US4.3 — Sebagai merchant, saya menerima webhook notifikasi status refund (`refund.succeeded` / `refund.failed`) di callback URL saya, dengan pola signing & retry yang sama seperti webhook pembayaran.

*Catatan scope: refund di sini adalah aksi sepihak dari merchant. Proses dispute/chargeback penuh (klaim dua arah, negosiasi, evidence submission) sengaja tidak termasuk — lihat Bagian 5.2.*

**Epic 5 — Admin & Merchant Panel**
- US5.1 — Sebagai admin, saya bisa melihat semua transaksi (filter by user/merchant/status/tanggal).
- US5.2 — Sebagai admin, saya bisa melihat status pengiriman webhook (delivered/retrying/failed) dan memicu retry manual.
- US5.3 — Sebagai merchant, saya bisa melihat daftar payment request saya sendiri, mengatur callback URL, dan melihat API key saya.
- US5.4 — Sebagai merchant, saya bisa melihat balance saya saat ini dan riwayat refund yang pernah saya proses.
- US5.5 — Sebagai admin, saya bisa mengelola (lihat/nonaktifkan) akun user & merchant.

**Entitas data utama** *(konseptual — skema detail menyusul di tahap Database Design)*: User, Wallet, Merchant (dengan balance/ledger sendiri), Transaction, PaymentRequest, Refund, WebhookLog.

### 5.2 Tidak Termasuk (Out of Scope / Non-Goals)

- Uang asli / integrasi ke rekening bank sungguhan di luar mode sandbox resmi Midtrans
- Multi-currency (satu mata uang simulasi saja)
- Sistem akuntansi/general ledger penuh (hanya pencatatan debit-kredit dasar)
- Aplikasi mobile (web only)
- Flow KYC/verifikasi identitas
- **Proses dispute/chargeback penuh** (klaim-negosiasi multi-pihak, evidence submission, arbitrase) — hanya refund merchant-initiated (Epic 4) yang masuk MVP

## 6. Non-Functional Requirements

- **Keamanan** — Argon2id untuk password; JWT access+refresh dengan rotation; HMAC-SHA256 untuk webhook signing (baik webhook dari Midtrans maupun webhook PaySim ke merchant); rate limiting di endpoint sensitif (login, transfer, create-payment, refund); validasi input di semua endpoint.
- **Konsistensi data** — semua operasi yang mengubah saldo (top-up, transfer, payment, refund) wajib dalam satu DB transaction dengan row-level locking (`SELECT ... FOR UPDATE`) atau optimistic locking; idempotency-key wajib di operasi yang bisa di-retry.
- **Keandalan** — webhook delivery pakai retry+backoff dengan status "failed" yang terlihat jelas di admin panel setelah semua percobaan habis; graceful shutdown agar request/job tidak terpotong saat deploy.
- **Resiliensi terhadap dependency eksternal** — sistem harus tetap bisa didemokan meski sandbox Midtrans sedang bermasalah, lewat jalur top-up simulasi cadangan (US2.2); kegagalan memanggil API Midtrans ditangani dengan timeout & error handling yang jelas, tidak boleh membuat aplikasi crash.
- **Observability** — structured logging (zap) dengan request ID; opsional mereplikasi stack Grafana Loki dari project RBAC sebelumnya.
- **Performa** — index di kolom yang sering di-query (user_id, merchant_id, status, created_at); connection pooling ke PostgreSQL & Redis. Catatan: target bukan skala masif — tujuannya menunjukkan pola yang benar, bukan menangani traffic tinggi.
- **Testability** — unit test untuk business logic (khususnya wallet/transfer/refund/idempotency); integration test dengan testcontainers-go; test konkurensi eksplisit (N goroutine transfer/refund bersamaan dari saldo yang sama, verifikasi saldo akhir konsisten dan tidak pernah negatif).

## 7. Asumsi & Batasan Teknis

Mengacu ke stack yang sudah ditentukan di riset sebelumnya: Go 1.27.x + Gin + PostgreSQL 18.x + Redis di backend; React 19.2.x + TypeScript + Vite + TanStack Query + Tailwind v4/shadcn di frontend. Tambahan dependency: Midtrans Sandbox (Snap API) untuk alur top-up — API key sandbox didapat gratis dari akun developer Midtrans. Detail arsitektur (pembagian layer, struktur folder, keputusan service-split) dibahas di tahap Arsitektur, bukan di dokumen ini.

## 8. Metrik Keberhasilan / Definition of Done

- Live di URL publik dan bisa didemokan langsung, termasuk jalur cadangan top-up kalau sandbox Midtrans bermasalah saat demo
- Test suite hijau di CI (lint + unit + integration)
- Ada hasil load/concurrency test terdokumentasi (mis. 50–100 concurrent transfer/refund request, saldo akhir terbukti konsisten)
- README lengkap: rationale keputusan arsitektur, cara menjalankan lokal, akun/alur demo
- Dokumentasi API (OpenAPI/Swagger via swaggo)

## 9. Keputusan yang Sudah Diambil

*(Menggantikan bagian "Risiko & Pertanyaan Terbuka" di draft sebelumnya — keempat poin sudah diputuskan.)*

1. **Integrasi payment gateway sandbox untuk top-up** — PaySim terintegrasi dengan Midtrans Sandbox (Snap API) sebagai jalur top-up utama, dengan verifikasi webhook notifikasi asli sebelum saldo bertambah. Jalur "Top-up Simulasi Instan" (US2.2) tetap disediakan sebagai cadangan demo agar tidak bergantung penuh pada uptime sandbox pihak ketiga saat presentasi/interview.
2. **Refund masuk MVP** — dibatasi ke refund merchant-initiated atas payment "paid" (Epic 4). Dispute/chargeback penuh tetap di luar scope. Konsekuensi: Merchant kini punya balance/ledger sendiri yang bertambah saat menerima payment dan berkurang saat memproses refund.
3. **TTL payment request: configurable per-merchant** — merchant menentukan durasi saat membuat invoice (default 24 jam, validasi bound 5 menit–7 hari). Dipilih karena paling mendekati praktik provider payment gateway sungguhan (Midtrans/Xendit/Stripe umumnya default ~24 jam dan bisa dikonfigurasi) tanpa menambah kompleksitas berarti dibanding TTL tetap.
4. **Top-up simulasi tetap ada** — sebagai jalur cadangan (US2.2), bukan jalur utama (lihat poin 1).

## 10. Fase Tingkat Tinggi

| Fase | Fokus |
|---|---|
| 0 | Scaffolding project, CI/CD, skeleton database |
| 1 | Auth + wallet inti (top-up via Midtrans Sandbox + jalur cadangan, saldo, transfer aman-konkurensi) |
| 2 | Merchant Payment API + webhook delivery + idempotency + refund |
| 3 | Frontend (wallet user, panel merchant, panel admin) |
| 4 | Hardening — testing, observability, deployment, dokumentasi |

*(Breakdown task per fase menyusul di dokumen Tasks.)*

## 11. Langkah Selanjutnya

1. Review keputusan di Bagian 9 — beri tahu kalau ada yang perlu disesuaikan
2. Tasks — breakdown pekerjaan per fase
3. Database design
4. Desain arsitektur
