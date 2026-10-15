# Progress: PaySim Backend

*Jembatan antar sesi. Baca di awal sesi, perbarui di commit yang sama dengan task yang diselesaikan. Ringkas: posisi, keputusan + alasan, isu terbuka. Detail perubahan ada di `git log --grep "T<id>"`.*

**Terakhir diperbarui:** 2026-10-15 · **Posisi:** Fase 1 — T1.2 selesai → berikutnya T1.3 (login)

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
| T1.2 | Register user & merchant (Argon2id) — `POST /api/auth/register`, `/register/merchant` | ✅ | — |
| T1.3 | Login (access + refresh token) | ⏳ | — |
| T1.4 | Refresh token rotation | ⏳ | — |
| T1.5 | Middleware JWT + RBAC | ⏳ | — |
| T1.6 | Logout | ⏳ | — |
| T1.7 | Unit test alur auth | ⏳ | — |

**Rencana auth yang disepakati:** access token JWT HS256 15 menit (`sub`, `role`, `iss`, `aud`, `jti`); refresh token opaque 32 byte acak, disimpan sebagai SHA-256, TTL 7 hari, rotasi dalam satu tx `FOR UPDATE`, reuse token ter-revoke → revoke seluruh family. Password Argon2id (m=19MiB, t=2, p=1, format PHC); API key merchant SHA-256 (perlu lookup via index UNIQUE). Register user/merchant atomik (users + wallets / users + merchants) di repository. Email duplikat → `409 EMAIL_ALREADY_EXISTS` (409 = konflik state, dibedakan lewat `error.code`). Refresh token dikirim via **cookie httpOnly** (`Secure; SameSite=Strict; Path=/api/auth`), access token di JSON body.

## Keputusan & Penyimpangan dari Dokumen

| Keputusan | Alasan |
|---|---|
| Tabel `wallets` ikut di T0.5 (task hanya sebut users + merchants) | Menjaga penomoran migrasi `000001`–`000003` sesuai urutan di database-design Bagian 7 |
| Semua route di bawah `/api/...`; health = `/api/health/live` & `/api/health/ready` | Caddy meneruskan `/api/*` tanpa strip prefix. `live` = proses hidup, `ready` = DB & Redis terjangkau (503 jika tidak) |
| Env var wajib ditambah per fase (sekarang hanya `DATABASE_URL`, `REDIS_URL`) | Tidak memaksa isi secret palsu sebelum fiturnya ada. Tambahkan `JWT_SECRET` di T1.3, Midtrans di T1.13, `WEBHOOK_HMAC_SECRET` di T2.6 — sekaligus ke `.env.example` |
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
| Callback URL merchant: http diizinkan kecuali production (`auth.Config.RequireHTTPSCallback`) | Dev/demo pakai `localhost`. Proteksi SSRF (blok IP privat) saat pengiriman webhook di Fase 2 |
| Timestamp di response JSON selalu UTC | pgx mengembalikan zona lokal mesin; output harus konsisten antar server |
| Helper error di `internal/handler/http/response` | Format `{ "error": { code, message } }` dipakai handler & middleware dari satu tempat |

## Isu Terbuka

- [ ] Proteksi SSRF callback URL merchant (blok IP privat/loopback) saat webhook dikirim — Fase 2 (T2.6)
- [ ] Rate limit `/auth/register` & `/auth/login` (T4.2) — 409 `EMAIL_ALREADY_EXISTS` membuka celah enumerasi email
- [ ] Repo frontend butuh CI (lint → typecheck → build) dan README sendiri
- [ ] Log internal go-redis masih lewat `log` bawaan Go, belum zap (Fase 4 / T4.4)
- [ ] Samakan versi Go antara `CLAUDE.md` (1.27.x) dan proyek (1.26.5)

## Cara Verifikasi Cepat

```bash
make infra-up && make migrate-up && make run
curl localhost:8080/api/health/ready   # {"status":"ok","checks":{"postgres":"up","redis":"up"}}
make test && make lint
```
