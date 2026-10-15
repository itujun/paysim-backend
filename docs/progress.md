# Progress: PaySim Backend

*Jembatan antar sesi. Baca di awal sesi, perbarui di commit yang sama dengan task yang diselesaikan. Ringkas: posisi, keputusan + alasan, isu terbuka. Detail perubahan ada di `git log --grep "T<id>"`.*

**Terakhir diperbarui:** 2026-10-16 · **Posisi:** Fase 1 — Auth & RBAC (T1.1–T1.7), fondasi wallet/ledger (T1.8), get balance (T1.9), transfer P2P (T1.10), test konkurensi transfer (T1.11), setup Midtrans (T1.12) selesai → berikutnya migrasi `000007_create_topups` + T1.13 (top-up)

## Status Task

### Fase 0 — Scaffolding (backend selesai, frontend belum)

| ID | Task | Status | Commit |
|---|---|---|---|
| T0.1 | Init repo | ✅ | — |
| T0.2 | Go module + struktur folder | ✅ | `5e5adc8` |
| T0.3 | Gin server + health check | ✅ | `3e5e868` |
| T0.4 | Koneksi PostgreSQL + Redis | ✅ | `a83fd85` |
| T0.5 | golang-migrate + migrasi awal | ✅ | `82f54f0` |
| T0.6 | Logging zap + request ID | ✅ | `2d21e8e` |
| T0.7 | Dockerfile + docker-compose | ✅ | `79ba686`, `3bfc990` |
| T0.8 | GitHub Actions CI | ✅ hijau di GitHub | `0a9689e` |
| T0.9 | Vite + React + TS + Tailwind + shadcn | ⏳ repo frontend | — |
| T0.10 | ESLint + Prettier | ⏳ repo frontend | — |
| T0.11 | README awal | ✅ backend · ⏳ frontend | `0f3355a` |

### Fase 1 — Auth + Wallet Inti

| ID | Task | Status | Commit |
|---|---|---|---|
| T1.1 | Domain `User` + `Merchant` (+ `RefreshToken`, `Money`), migrasi `000004`, sqlc | ✅ | `052a5e5` |
| T1.2 | Register user & merchant (Argon2id) — `POST /api/auth/register`, `/register/merchant` | ✅ | `b562294`, `7659829` |
| T1.3 | Login (access + refresh token) — `POST /api/auth/login` + middleware timeout request | ✅ | `6f48cfd` |
| T1.4 | Refresh token rotation — `POST /api/auth/refresh` | ✅ | `5d0d21a` |
| T1.5 | Middleware JWT + RBAC (`middleware.Auth`, `RequireRole`) + `GET /api/auth/me` | ✅ | `f9cc73b` |
| T1.6 | Logout — `POST /api/auth/logout` (sesi ini) + `POST /api/auth/logout-all` (semua perangkat) | ✅ | `8deb75b` |
| T1.7 | Test alur auth: alur lengkap via HTTPS + cookie jar, matriks RBAC, matriks cookie; coverage `usecase/auth` 100% | ✅ | `215b8bf` |
| T1.8 | Domain `Wallet` + `Transaction` (ledger), `TxManager`, migrasi `000006_create_transactions`, sqlc, contract test `repotest` | ✅ | `1ea514e` |
| T1.9 | Get balance — `GET /api/wallet/balance` (role `user`), `Money.MarshalJSON`, memory `UserRepository` memakai `Ledger` bersama, `make lint` dipin v2.14.0 | ✅ | `740c976`, `d69dc55`, `209b28c` |
| T1.10 | Transfer P2P — `POST /api/wallet/transfer` (role `user`), by `to_wallet_id`, `Money.UnmarshalJSON`, `Wallet.OwnerActive`, guard urutan lock di memory `Ledger` | ✅ | `b97279f` (refactor `ValidationError`), `e1c2cbe` |
| T1.11 | Test konkurensi transfer `wallettest.RunTransferConcurrency` (memory sekarang, Postgres di T1.18) | ✅ | `b108fef` |
| T1.12 | Setup Midtrans Sandbox: `config.MidtransConfig` (+ `.env.example`, compose), smoke test Snap API sandbox → 201 | ✅ | (commit ini) |

**Rencana auth yang disepakati:** access token JWT HS256 15 menit (`sub`, `role`, `iss`, `aud`, `jti`); refresh token opaque 32 byte acak, disimpan sebagai SHA-256, TTL 7 hari, rotasi dalam satu tx `FOR UPDATE`, reuse token ter-revoke → revoke seluruh family. Password Argon2id (m=19MiB, t=2, p=1, format PHC); API key merchant SHA-256 (perlu lookup via index UNIQUE). Register user/merchant atomik (users + wallets / users + merchants) di repository. Email duplikat → `409 EMAIL_ALREADY_EXISTS` (409 = konflik state, dibedakan lewat `error.code`). Refresh token dikirim via **cookie httpOnly** (`Secure; SameSite=Strict; Path=/api/auth`), access token di JSON body.

## Keputusan & Penyimpangan dari Dokumen

| Keputusan | Alasan |
|---|---|
| Tabel `wallets` ikut di T0.5 (task hanya sebut users + merchants) | Menjaga penomoran migrasi `000001`–`000003` sesuai urutan di database-design Bagian 7 |
| Semua route di bawah `/api/...`; health = `/api/health/live` & `/api/health/ready` | Caddy meneruskan `/api/*` tanpa strip prefix. `live` = proses hidup, `ready` = DB & Redis terjangkau (503 jika tidak) |
| Env var wajib ditambah per fase (sekarang `DATABASE_URL`, `REDIS_URL`, `JWT_SECRET`) | Tidak memaksa isi secret palsu sebelum fiturnya ada. `JWT_SECRET` ✅ T1.3 (compose gagal cepat via `${JWT_SECRET:?}`), Midtrans ✅ T1.12 (`MIDTRANS_SERVER_KEY` wajib; `CLIENT_KEY`, `ENV`, `NOTIFICATION_URL`, `TIMEOUT` opsional — `MIDTRANS_ENV` terpisah dari `APP_ENV`, `TIMEOUT` < `HTTP_REQUEST_TIMEOUT`, key `SB-` ditolak bila `MIDTRANS_ENV=production`), `WEBHOOK_HMAC_SECRET` di T2.6 — sekaligus ke `.env.example` |
| Go 1.26.5 (`go.mod`, Dockerfile `golang:1.26-alpine`, CI via `go-version-file`) | Versi yang terpasang lokal. `CLAUDE.md` menyebut 1.27.x — belum disamakan |
| Linter `misspell` dimatikan | Kamus bahasa Inggris, menandai komentar berbahasa Indonesia |
| zap `DisableStacktrace = true` | Stack trace otomatis di log 4xx hanya noise; panic tetap pakai `zap.Stack` di `middleware.Recovery` |
| `container_name: paysim-<service>` | Mudah untuk `docker exec`/`logs`. Konsekuensi: `--scale` tidak bisa dipakai (tidak dibutuhkan) |
| Volume PG18 di `/var/lib/postgresql` (bukan `.../data`) | Layout image postgres:18 yang baru |
| `domain` boleh impor `github.com/google/uuid` (pengecualian aturan CLAUDE.md) | Value type murni tanpa I/O; alternatif ID `string` kehilangan type-safety |
| Uang di domain = `domain.Money` (`int64` sen), bukan library desimal | Aritmetika eksak tanpa dependency; bagian bulat dibatasi 16 digit agar muat int64 (NUMERIC(19,2) aslinya 17 digit — tidak realistis untuk saldo) |
| `refresh_tokens.family_id` (tambahan dari database-design awal, dokumen sudah diperbarui) | Deteksi reuse refresh token: token lama dipakai ulang → seluruh sesi (family) dicabut |
| Kode sqlc di `internal/repository/postgres/sqlcgen` (di-commit), schema dibaca langsung dari `db/migrations` | Satu sumber kebenaran skema. Override nullable → pointer (`*uuid.UUID`, `*time.Time`); `NUMERIC` tidak di-override, dikonversi via `toMoney`/`fromMoney` (pgx mengembalikan 0 dengan `Exp=0`, jadi wajib normalisasi skala) |
| sqlc dipin sebagai `tool` di `go.mod` (`go tool sqlc`, v1.31.1); CI menjalankan `go tool sqlc diff` | Versi identik lokal/CI tanpa install global. `sqlc diff` (bukan `git diff`) juga menangkap file generate baru yang lupa di-commit. Konsekuensi: +~30 dep indirect di go.mod, 4 dep indirect aplikasi ikut naik minor/patch |
| Validasi isi field di usecase (`auth.ValidationError` → 400 `VALIDATION_ERROR`), handler hanya cek bentuk JSON (`bindJSON`, maks 64 KiB) | Satu sumber aturan — berlaku juga bila usecase dipanggil dari luar HTTP (seed/CLI). Pesan = error field pertama |
| Email dinormalisasi trim + lowercase sebelum simpan/cari | UNIQUE di DB case-sensitive; tanpa ini `Budi@x` dan `budi@x` jadi dua akun |
| API key `psk_sb_` + 32 byte base64url, disimpan SHA-256 (`pkg/randtoken`, dipakai ulang untuk refresh token) | Prefix memudahkan deteksi kebocoran; response register merchant `Cache-Control: no-store` |
| Callback URL merchant: http diizinkan kecuali production (`auth.Config.RequireHTTPSCallback`) | Dev/demo pakai `localhost`. Proteksi SSRF di level koneksi saat webhook dikirim (T2.7) — validasi saat register tidak cukup karena DNS bisa berubah |
| Timestamp di response JSON selalu UTC | pgx mengembalikan zona lokal mesin; output harus konsisten antar server |
| `409 EMAIL_ALREADY_EXISTS` dipertahankan (bukan respons generik anti-enumerasi) | Trade-off UX untuk portofolio: user langsung tahu email sudah dipakai. Mitigasi enumerasi lewat rate limit register/login (T4.2) |
| CHECK `email = lower(email)` di DB (migrasi `000005`), selain normalisasi di usecase | Defense in depth: UNIQUE case-sensitive jadi efektif case-insensitive untuk semua jalur insert (seed, SQL manual). Migrasi yang sudah applied tidak diedit → rencana nomor migrasi berikutnya bergeser +1 |
| Hashing Argon2id dibatasi semaphore (`password.NewHasher(params, n)`, default `GOMAXPROCS(0)`), dipakai bersama Hash & Verify | Tanpa batas, N request serentak = N × 19 MiB RAM (vektor DoS). `GOMAXPROCS` bukan `NumCPU` karena sejak Go 1.25 mengikuti limit CPU container |
| Error context → `499 CLIENT_CLOSED_REQUEST` (Canceled) / `503 SERVICE_UNAVAILABLE` + `Retry-After` (DeadlineExceeded) via `response.ContextError` | Bukan kesalahan server → tidak dicatat sebagai 500/ERROR di log |
| Refresh token di cookie `paysim_refresh` (`HttpOnly; SameSite=Strict; Path=/api/auth`), `Secure` aktif kecuali `APP_ENV=development` (`AppConfig.SecureCookies`) | Tidak terbaca JS (XSS), tidak ikut request lintas situs (CSRF), hanya terkirim ke endpoint auth. Dev lokal tanpa TLS. Tanpa prefix `__Host-` karena mewajibkan `Path=/` |
| Access token `pkg/accesstoken`: HS256 di-pin, klaim `sub/role/iss/aud(paysim-api)/iat/exp/jti`, leeway 30 dtk; body login berbentuk OAuth2 (`token_type`, `expires_in`) | Pin algoritma menolak `alg:none` & alg confusion; `aud` mencegah token dipakai lintas layanan; `jti` untuk audit/denylist kelak |
| Login: email tak terdaftar tetap menjalankan Argon2 terhadap `dummyHash` (dibuat saat startup dengan hasher yang sama) | Anti user-enumeration via timing. Terukur e2e: selisih median 0,7 ms (noise p10–p90 ≈ 13 ms) |
| Status `is_active` dicek SETELAH password benar | Orang tanpa password tidak bisa tahu akun mana yang dinonaktifkan |
| Middleware `Timeout` (`HTTP_REQUEST_TIMEOUT`, default 10s, wajib < `HTTP_WRITE_TIMEOUT`) hanya memasang deadline ctx, tidak menulis response | `WriteTimeout` tidak membatalkan ctx; tanpa deadline antrean semaphore & query DB tak berujung. Tidak menulis response sendiri → tidak ada race tulis ResponseWriter |
| Aturan refresh token sebagai method entitas: `CheckUsable(now, owner)` urutan reuse → expired → pemilik nonaktif, `RevokesSession` (reuse & nonaktif mencabut family), `Successor` (mewarisi user, family, expiry). Repository `Rotate` hanya menyediakan data + tx + lock | Aturan bisnis di domain, bukan di SQL/repo. Pencabutan family wajib di-COMMIT sebelum error dikembalikan (ditandai variabel, bukan error dari fn tx yang memicu rollback) |
| Umur sesi absolut: token hasil rotasi mewarisi `expires_at` (7 hari sejak login), tidak diperpanjang | Sesi — termasuk yang dicuri — tidak bisa hidup selamanya hanya dengan terus di-refresh. Konsekuensi: login ulang tiap 7 hari |
| **Invarian rotasi: tidak ada I/O setelah COMMIT.** Pemilik token diambil di query yang sama (`JOIN users ... FOR UPDATE OF rt`); setelah commit hanya sign JWT (CPU) | Jika query terpisah gagal setelah commit, token lama sudah revoked tapi token baru tak sampai ke klien → retry terbaca reuse → sesi sah mati (ditemukan saat review T1.4, ada test regresi + mutation test). Role/status terbaru berlaku paling lambat saat refresh berikutnya (≤ 15 menit) |
| Tanpa grace window untuk reuse (didokumentasikan di README) | Retry jaringan sah (respons refresh hilang) mematikan sesi; diterima demi deteksi pencurian yang ketat. Dua tab ditutup lewat single-flight frontend |
| Refresh gagal karena sesi mati (invalid/expired/reused/nonaktif) → cookie dihapus (`Max-Age=0`); gagal sementara (503/500) → cookie dipertahankan | Browser berhenti mengirim token mati, tapi sesi sah tidak hilang hanya karena server sibuk |
| `middleware.Auth` stateless (verifikasi JWT tanpa DB); 401 membedakan `ACCESS_TOKEN_EXPIRED` (client cukup refresh) vs `UNAUTHORIZED` (login ulang), plus header `WWW-Authenticate` (RFC 6750) | Frontend bisa auto-refresh hanya saat memang expired. Signature diverifikasi sebelum klaim → token palsu yang expired tetap `UNAUTHORIZED` (dikunci test) |
| `RequireRole` eksplisit per route — admin TIDAK otomatis boleh semua; tanpa `Auth` di depannya → 500 (fail closed); daftar role kosong → panic saat startup | Hak akses terlihat jelas di router; salah wiring tidak pernah meloloskan request |
| `Principal` disimpan dengan key tak diekspor, dibaca via `middleware.PrincipalFrom`; `user_id` & `role` ikut dicatat di log request | Type-safe & tidak bisa dipalsukan handler; jejak audit siapa melakukan apa |
| `GET /api/auth/me` membaca DB → akun yang dinonaktifkan langsung 403 walau access token masih sah; akun terhapus → 401 | Endpoint lain tetap stateless (jendela maks. 15 menit) |
| `logout` mencabut family sesi ini lewat satu statement SQL (subquery `family_id` dari hash), tanpa access token, idempoten (selalu 204) | Pengguna dengan access token kedaluwarsa tetap bisa keluar; logout tidak boleh gagal/memicu alarm reuse. CSRF ditutup SameSite=Strict |
| `logout-all` (tambahan di luar dokumen task) wajib access token, mencabut semua sesi milik user | Berdampak ke perangkat lain → butuh bukti identitas yang tidak bisa dipicu lintas situs (header Bearer) |
| Logout gagal di server (500/503) → cookie TIDAK dihapus | Sesi di server belum tercabut; menghapus cookie membuat klien tak bisa mengulang sementara salinan curian tetap hidup |
| Access token tetap berlaku ≤ 15 menit setelah logout/logout-all (terverifikasi e2e) | Konsekuensi JWT stateless. Denylist `jti` di Redis bila perlu pencabutan instan — belum dikerjakan |
| Package `internal/repository/memory`: implementasi in-memory interface domain (memakai aturan domain yang sama); fake di `usecase/auth` kini pembungkus tipis + hook error | Satu implementasi rotasi untuk semua test (sebelumnya terduplikasi), dipakai ulang untuk test handler wallet. Yang hanya terbukti di Postgres (lock, isolasi) tetap T1.18 |
| Test alur memakai `httptest.NewTLSServer` + `cookiejar` | Cookie diperlakukan seperti browser (Secure, Path, Max-Age=0), bukan sekadar header yang dicek |
| `routePolicy` di `rbac_test.go` = kontrak hak akses seluruh API; test membaca `gin.Engine.Routes()` dan gagal bila ada route tanpa kebijakan | Route baru yang lupa `Auth`/`RequireRole` ketahuan saat test (dibuktikan mutation test). **Setiap route baru wajib menambah entri** |
| **Pola transaksi `TxManager.WithinTx(ctx, fn(ctx, Repos))`**, bukan satu method repository per operasi. Usecase menyusun operasi dari primitif (`LockByIDs` → `Debit`/`Credit` → `UpdateBalance` → `Transactions.Insert`). `Rotate` (T1.4) tetap memakai pola lama, tidak dimigrasi | Transfer, top-up, payment, refund memakai primitif yang sama — tanpa ini repo membengkak satu method per kasus dan aturan bisnis bocor ke SQL. `Rotate` sudah teruji (mutation test) dan aturannya sudah di domain |
| `LockByIDs`, `UpdateBalance`, `Transactions.Insert` hanya ada di `Repos` dari `WithinTx`; di luar tx hanya `domain.WalletReader` (`GetByUserID`). Repo tx tidak diekspor (`walletTxRepo`, `transactionTxRepo`) | Lock di luar tx langsung lepas & entri ledger tanpa perubahan saldo tidak bermakna → salah pakai jadi error kompilasi, bukan bug runtime |
| Urutan lock kanonik `domain.LockOrder` (dedupe + urut byte) dipakai repo, SQL tetap `ORDER BY id FOR UPDATE` | Aturan anti-deadlock di domain; urutan byte Go identik dengan perbandingan `uuid` Postgres (memcmp), termasuk byte ≥ 0x80 (dikunci test) |
| `transactions.payment_request_id` nullable **tanpa FK** di `000006`; migrasi pembuat `payment_requests` (Fase 2) wajib `ADD CONSTRAINT ... FOREIGN KEY` (tertulis sebagai komentar SQL + database-design Bagian 7) | `payment_requests` baru ada di Fase 2, sedangkan ledger dibutuhkan sekarang untuk transfer/top-up. Konsekuensi: nomor rencana `payment_requests` bergeser (kini `000008`, lihat baris `topups`) |
| Aturan saldo di entitas: `Wallet.Debit/Credit` (`ErrInvalidAmount`, `ErrInsufficientBalance`, `ErrMoneyOverflow` di atas `MaxMoney` = batas `ParseMoney`); repo menyimpan saldo absolut hasil hitungan Go dari baris terkunci | Satu sumber aturan; `CHECK (balance >= 0)` tetap lapisan kedua. Cek overflow berbentuk `amount > MaxMoney - balance` agar tidak overflow int64 |
| `Transaction.Validate` mencerminkan CHECK DB + aturan pemilik per tipe (`payment_in`/`refund_out` hanya merchant, sisanya wallet); dipanggil constructor `NewWalletEntry`/`NewMerchantEntry` **dan** repo sebelum INSERT. `BalanceAfter` diambil dari entitas yang sudah di-Debit/Credit | Entri salah pemilik ditolak sebelum menyentuh DB; snapshot saldo tidak bisa diisi manual secara keliru |
| Konstanta `TransactionType` & `Role` dicocokkan dengan CHECK di file migrasi (`schema_test.go`) | Konstanta salah eja/hilang ketahuan saat test, bukan saat INSERT di produksi |
| Contract test `repotest.RunWalletRepoContract` (13 kasus: lock urut, dedupe, ID hilang, rollback error/panic, insert gagal di tengah, FK, ctx batal, Repos bocor, 20 debit serentak) dijalankan ke `memory.Ledger` | Memory & Postgres terbukti setara. Sudah dicoba manual ke Postgres lokal: 13/13 hijau; mutation test — tanpa `FOR UPDATE` 20/20 debit lolos (overdraft), tanpa rollback memory 3 kasus gagal |
| **Uang di JSON = string desimal 2 digit (`"150000.05"`) lewat `domain.Money.MarshalJSON`** — berlaku untuk semua endpoint (transfer, riwayat, top-up, merchant). DTO cukup memakai tipe `domain.Money`, handler tidak boleh memformat sendiri. **Input** nominal lewat `Money.UnmarshalJSON`: hanya string desimal, delegasi ke `ParseMoney` (number JSON, `null`, eksponen, >2 desimal, > `MaxMoney` ditolak → 400 `VALIDATION_ERROR` lewat `bindJSON`). Tanda/nol bukan urusan format — divalidasi usecase | Number JSON dibaca JS sebagai float64 — tidak eksak untuk sen & nilai > 2^53 (`MaxMoney` 18 digit). Satu titik format = tidak ada endpoint yang beda format |
| Response sukses endpoint resource memakai envelope `{ "data": ... }` (`response.Data`), mulai T1.9. Endpoint auth (T1.2–T1.6) tetap bentuk lama (OAuth2-like / objek user langsung), tidak diubah | Ruang untuk `meta` pagination (riwayat T1.x) tanpa mengubah bentuk. Auth tidak dimigrasi agar kontrak yang sudah teruji e2e tidak berubah — **frontend perlu tahu dua bentuk ini** |
| `GET /api/wallet/balance`: baca DB langsung (tanpa cache Redis), identitas hanya dari `Principal` (tanpa ID di path/query), `Cache-Control: no-store`, `currency: "IDR"` konstan, `updated_at` UTC | US2.3 real-time (cache bisa basi setelah transfer); anti-IDOR; data finansial tidak boleh di-cache browser/proxy; currency eksplisit agar client tidak hardcode |
| User ber-role `user` tanpa wallet → `wallet.ErrWalletMissing` → **500 + log ERROR**, bukan 404; error ini sengaja tidak membungkus `domain.ErrNotFound` | Register atomik, jadi kondisi ini = inkonsistensi data/bug — harus berbunyi di log, bukan disamarkan sebagai "tidak ditemukan" |
| DB mati saat baca saldo → 500 (bukan 503), sama dengan endpoint auth | Konsisten dengan pemetaan error yang ada; 503 hanya untuk deadline context |
| `memory.NewUserRepository(ledger)`: wallet hasil `CreateWithWallet` dibuat nyata di `memory.Ledger`; urutan lock `UserRepository.mu → Ledger.mu` (bukan satu mutex bersama) | Setara satu tabel `wallets` di Postgres; atomik karena `UserRepository.mu` dipegang sampai wallet ada. Dua mutex dengan urutan tetap lebih sederhana dari berbagi mutex dan tidak bisa deadlock (Ledger tak pernah menyentuh users) |
| `make lint` memasang golangci-lint **v2.14.0** ke `bin/golangci-lint-v2.14.0` (via `go install`, sekali), CI dipin ke versi yang sama (sebelumnya `latest`) | Reproducible lokal = CI tanpa binary global/cache `go run`. Ganti versi cukup di Makefile + ci.yml. Bukan `go tool` karena menambah ratusan dep indirect ke `go.mod` aplikasi |
| `ValidationError`/`ErrValidation` dipindah dari `usecase/auth` ke `domain` (`domain.Invalid`); handler memetakan lewat satu helper `writeValidationError` | Dipakai bersama usecase auth & wallet (dan payment/refund kelak) tanpa duplikasi tipe/pemetaan 400 |
| **Transfer by `to_wallet_id`**; request `{ to_wallet_id, amount }` (tanpa `description` — tabel `transactions` tidak punya kolomnya); response `201 { data: { reference_id, from_wallet_id, to_wallet_id, amount, balance_after, currency } }` + `no-store`. Saldo penerima tidak pernah dikembalikan | Anti-enumerasi email; pengirim selalu dari token (field asing di body diabaikan, dikunci test). `description` butuh migrasi — ditunda sampai ada kebutuhan UI |
| **Status pemilik dibaca di query lock yang sama**: `LockWalletsByIDs`/`GetWalletByUserID` JOIN `users`, `FOR UPDATE OF w` (hanya baris wallet terkunci) → `domain.Wallet.OwnerActive` | Tanpa query tambahan di dalam tx, tanpa jendela baca-lalu-lock, urutan lock tetap `ORDER BY w.id`. Field selalu terisi (tidak ada nilai nol palsu dari jalur baca lain) |
| Tujuan tidak ada **dan** tujuan nonaktif → satu sentinel `wallet.ErrRecipientNotFound` → `404 RECIPIENT_NOT_FOUND` (body identik byte demi byte, dikunci test unit + handler + e2e) | Respons tidak bisa dipakai menebak status akun orang lain |
| Pengirim nonaktif → `403 ACCOUNT_INACTIVE`, dicek di usecase (dari `OwnerActive` hasil lock), **sebelum** status penerima | `middleware.Auth` stateless: token sah ≤ 15 menit setelah akun dinonaktifkan. Untuk mutasi uang jendela itu ditutup; gratis karena datanya sudah terbaca di query lock |
| Alur `Transfer`: validasi (`amount > 0`, `to_wallet_id` terisi) → `GetByUserID` pengirim **di luar tx** → tolak ke diri sendiri → `WithinTx{ LockByIDs(from,to) → cek aktif → Debit/Credit → UpdateBalance ×2 → Insert transfer_out + transfer_in }`. Wallet hilang saat lock = tujuan (pengirim sudah terbukti ada) | ID wallet milik user immutable (1:1, tak pernah dihapus) → aman dibaca di luar tx; validasi & self-transfer ditolak tanpa membuka tx/lock |
| `reference_id` parameter usecase (wajib, kosong → 500 bukan 400); handler sementara `uuid.NewV7()` | T2.5 tinggal menurunkan reference dari Idempotency-Key tanpa mengubah usecase |
| Kode error transfer: `422 INSUFFICIENT_BALANCE`, `422 SELF_TRANSFER`, `422 BALANCE_LIMIT_EXCEEDED` (credit penerima > `MaxMoney`) | Aturan bisnis = 422 sesuai konvensi; overflow praktis tak terjadi (10^16 rupiah) tapi tetap rollback total |
| memory `Ledger` menolak `LockByIDs` yang mengunci wallet **baru** ber-ID ≤ yang sudah terkunci di tx sama (`errLockOrder`); re-lock baris sama boleh | Mutex global tidak bisa deadlock, jadi pelanggaran urutan lock tak akan ketahuan tanpa guard ini. Lebih ketat dari Postgres (yang diam-diam berpotensi deadlock). Terbukti menangkap mutasi "lock pengirim dulu" |
| Mutation test T1.10: lepas/longgarkan `RequireRole`, lock terpisah per wallet, `LockOrder` terbalik, hapus cek saldo, hapus cek penerima/pengirim nonaktif, pesan nonaktif dibedakan, hapus cek self-transfer, reference transfer_in berbeda → **semua tertangkap**. Cek tanda kutip di `Money.UnmarshalJSON` = equivalent mutant (number/`null` tetap gagal lewat `json.Unmarshal` ke string + `ParseMoney("")`), dipertahankan sebagai dokumentasi niat | Bukti test menjaga aturan kunci, bukan sekadar coverage |
| Suite konkurensi transfer di package `usecase/wallet/wallettest`, menerima `repotest.WalletFixture` yang sama dengan contract test; memakai usecase `Transfer` asli | T1.18 cukup memasang fixture Postgres — skenario identik tanpa ditulis ulang. Yang diuji gabungan aturan usecase (urutan lock, debit dari baris terkunci) + isolasi repository |
| Skenario T1.11: (1) N goroutine dari satu pengirim — 100/7, 50/9 sisa 5.00, 60/60: jumlah sukses = saldo/nominal, sisanya hanya `ErrInsufficientBalance`, saldo ≥ 0, total uang tetap, `balance_after` ledger membentuk deret `start − k·amt` (bukti serial); (2) A→B ∥ B→A dan cincin A→B→C→A, 40 per arah, nominal beda per arah — semua sukses, saldo akhir tepat; (3) saldo tipis dua arah — total tetap, 2 entri per sukses. Barrier `close(start)` untuk kontensi maksimal; batas 30 dtk → gagal "kemungkinan deadlock" alih-alih menggantung | Memenuhi AC US2.4 + NFR testability. Mutation test: debit dari saldo basi (≈ tanpa `FOR UPDATE`), `WithinTx` tanpa mutex, lock per wallet terpisah → semua tertangkap. Stabil 20× `-race` |
| Penerima transfer dikenali lewat **wallet ID yang ditampilkan di dashboard penerima** (copy/QR), bukan lookup email | Konsisten dengan anti-enumerasi; analogi nomor rekening. Dipakai di T3.3/T3.5 |
| **T2.5 (Idempotency-Key) dimajukan**: dikerjakan setelah T1.18, sebelum Fase 3 | Transfer belum aman di-retry; frontend tidak boleh dibangun di atas endpoint yang double-spend |
| Tabel `topups` = migrasi `000007`; `payment_requests` → `000008`, `refunds` → `000009`, `webhook_logs` → `000010` | Gerbang idempotensi webhook Midtrans. Komentar di `000006` & database-design Bagian 7 ikut diperbarui |
| T1.16 di balik env `ENABLE_SIMULATED_TOPUP` (default `false` di production) | Endpoint menambah saldo tanpa pembayaran; hanya cadangan demo. Wajib masuk `routePolicy` + rate limit |
| Smoke test T1.12: `POST app.sandbox.midtrans.com/snap/v1/transactions` (Basic Auth `ServerKey:`) → `201 {token, redirect_url}`. **Get Status API membalas HTTP 200 walau transaksi tidak ada** — status asli di body (`"status_code":"404"`) | Klien `external/midtrans` (T1.13) wajib memeriksa `status_code` di body, bukan hanya status HTTP |
| Top-up: alur **redirect** (`redirect_url`), klien HTTP tipis sendiri di `internal/external/midtrans` (bukan SDK `midtrans-go`), `order_id = topups.id` (UUIDv7, ≤ 50 karakter), nominal top-up wajib rupiah utuh (`gross_amount` IDR harus integer) | Satu endpoint Snap tidak sebanding dengan dependency baru; timeout/error terkendali & bisa diuji via `httptest`. Redirect → backend tak memakai Client Key |
| Helper error di `internal/handler/http/response` | Format `{ "error": { code, message } }` dipakai handler & middleware dari satu tempat |

## Isu Terbuka

- [ ] **T2.7** — Proteksi SSRF di level koneksi untuk HTTP client webhook: `net.Dialer.Control` menolak IP loopback/private/link-local/unspecified **setelah** DNS resolve (tahan DNS rebinding), dan `CheckRedirect` mengembalikan `http.ErrUseLastResponse` (redirect tidak diikuti)
- [ ] **T2.5 dimajukan — dikerjakan setelah T1.18, sebelum Fase 3** (urutan: T1.12–T1.18 → T2.5 → Fase 3). `reference_id` transfer diturunkan dari Idempotency-Key (sekarang `uuid.NewV7()` per request di handler, ditandai `TODO(T2.5)`); retry klien saat ini = transfer ganda
- [ ] **WAJIB sebelum deploy (T4.6):** rate limit `/auth/register` & `/auth/login` (T4.2) — juga `/wallet/transfer` (PRD NFR); tanpa itu `RECIPIENT_NOT_FOUND` bisa dipakai menebak wallet ID (UUIDv7 sulit ditebak, tapi tetap dibatasi) — 409 `EMAIL_ALREADY_EXISTS` membuka celah enumerasi email, dan login adalah target brute-force
- [ ] **Frontend wajib single-flight refresh**: dua `POST /api/auth/refresh` serentak dengan cookie sama → yang kedua dianggap reuse dan sesi dicabut (terverifikasi e2e: 20 serentak → 1 sukses, 19 × 401). Antrekan request lain selama refresh berlangsung
- [ ] Race logout/logout-all vs `Rotate` (READ COMMITTED): successor token yang di-INSERT konkuren bisa lolos pencabutan family (UPDATE logout menunggu lock baris lama, lalu hanya mengecek ulang baris itu — successor tidak ada di snapshot-nya). Dampak sempit: klien sah tetap menghapus cookie dari respons logout. Uji di T1.18; opsi fix: `FOR UPDATE` baris `users` di kedua jalur (serialisasi per user)
- [ ] Pembersihan berkala `refresh_tokens` yang expired/revoked (tabel terus bertambah tiap rotasi) — kandidat job di worker Fase 2
- [ ] **Fase 2 (migrasi `payment_requests`)** — wajib `ALTER TABLE transactions ADD CONSTRAINT fk_transactions_payment_request FOREIGN KEY (payment_request_id) REFERENCES payment_requests(id)`
- [ ] **Migrasi `000007_create_topups` (sebelum T1.13)** — gerbang idempotensi webhook Midtrans: notifikasi duplikat tidak boleh meng-credit dua kali; `transactions.reference_id` entri `topup` menunjuk `topups.id`. Skema (juga di database-design Bagian 3/4):
  ```sql
  CREATE TABLE topups (
      id UUID PRIMARY KEY DEFAULT uuidv7(),
      wallet_id UUID NOT NULL REFERENCES wallets(id),
      order_id TEXT NOT NULL UNIQUE, -- dikirim ke Midtrans Snap; kunci lookup notifikasi webhook
      amount NUMERIC(19,2) NOT NULL CHECK (amount > 0),
      status TEXT NOT NULL DEFAULT 'pending'
          CHECK (status IN ('pending', 'success', 'failed', 'expired')),
      snap_token TEXT,   -- nullable, diisi setelah Snap API sukses
      redirect_url TEXT, -- nullable, untuk melanjutkan pembayaran pending
      created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
      updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
      settled_at TIMESTAMPTZ -- terisi saat status pending → success (bersamaan dengan credit wallet)
  );
  CREATE INDEX idx_topups_wallet_id ON topups(wallet_id, created_at DESC);
  ```
  `snap_token`/`redirect_url` diisi setelah Snap API sukses (T1.13); I/O ke Midtrans di luar tx — baris `topups` dibuat dulu (`pending`), lalu di-UPDATE dengan hasil Snap.

  **Aturan webhook Midtrans (T1.14/T1.15):**
  - **Signature** = `SHA512(order_id + status_code + gross_amount + ServerKey)`, `gross_amount` dipakai sebagai **STRING mentah dari payload** (format `"10000.00"`, jangan lewat `domain.Money`); bandingkan dengan `subtle.ConstantTimeCompare`. Signature salah → tolak sebelum menyentuh DB.
  - Setelah signature valid, `gross_amount` di-parse lewat `ParseMoney` dan dicocokkan dengan `topups.amount` di DB. **Mismatch → jangan credit, log ERROR.**
  - `order_id` tidak dikenal → **404**.
  - Pemetaan `transaction_status`: `settlement`, atau `capture` dengan `fraud_status = "accept"` → credit (`success`); `pending` → tidak mengubah apa pun; `deny`/`cancel`/`failure` → `failed`; `expire` → `expired`.
  - Credit hanya pada transisi `pending → success` dalam SATU tx: `SELECT ... FOR UPDATE` baris `topups` (by `order_id`) → cek status & `amount` → `LockByIDs` wallet → `Credit` → `UpdateBalance` → insert ledger `topup` (`reference_id = topups.id`) → `UPDATE topups SET status='success', settled_at=now()`.
  - **Notifikasi duplikat atau status sudah bukan `pending` → no-op, tetap 200** (Midtrans berhenti retry).
  - `CHECK` status dicocokkan dengan konstanta domain lewat `schema_test.go`.
- [ ] **T1.18** — jalankan `repotest.RunWalletRepoContract` **dan** `wallettest.RunTransferConcurrency` ke `postgres.TxManager` + `WalletReader` (testcontainers); fixture butuh seed user+wallet, query ledger per wallet, dan `SetOwnerActive` (UPDATE `users.is_active`). Sudah dicoba manual di Postgres lokal T1.10: 50 transfer serentak dari saldo 70.000 @10.000 → 7×201 + 43×422, saldo 0; 100 transfer X↔Y bolak-balik → semua 201, tanpa deadlock
- [ ] Integration test `Rotate` + `FOR UPDATE` di Postgres asli (sekarang terverifikasi e2e manual + fake di unit test) — T1.18 testcontainers
- [ ] **Frontend — dua bentuk response dibungkus di SATU tempat** (`lib/api-client.ts`): `apiGet<T>` dkk. selalu unwrap `{ data, meta? }` untuk endpoint resource; `authPost<T>` terpisah tanpa unwrap, hanya dipakai `features/auth/api.ts`. `features/*/api.ts` lain tidak boleh tahu soal envelope. Single-flight refresh + penanganan 401 juga di `request()` yang sama. Uang selalu string desimal → tampilkan via `Intl.NumberFormat`, jangan `parseFloat` untuk aritmetika. **Input** uang juga wajib string (`"amount": "25000.50"`) — number JSON ditolak 400 (`POST /api/wallet/transfer` memakai `apiPost` yang ikut unwrap `{data}`)
- [ ] Repo frontend butuh CI (lint → typecheck → build) dan README sendiri
- [ ] Log internal go-redis masih lewat `log` bawaan Go, belum zap (Fase 4 / T4.4)
- [ ] Samakan versi Go antara `CLAUDE.md` (1.27.x) dan proyek (1.26.5)

## Cara Verifikasi Cepat

```bash
make infra-up && make migrate-up && make run
curl localhost:8080/api/health/ready   # {"status":"ok","checks":{"postgres":"up","redis":"up"}}
make test && make lint
```
