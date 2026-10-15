# Progress: PaySim Backend

*Jembatan antar sesi. Baca di awal sesi, perbarui di commit yang sama dengan task yang diselesaikan. Ringkas: posisi, keputusan + alasan, isu terbuka. Detail perubahan ada di `git log --grep "T<id>"`.*

**Terakhir diperbarui:** 2026-10-15 · **Posisi:** Fase 0 backend selesai → berikutnya Fase 1 (T1.1)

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

Belum dimulai. Mulai dari T1.1 (domain `User` + `Merchant`).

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
| Helper error di `internal/handler/http/response` | Format `{ "error": { code, message } }` dipakai handler & middleware dari satu tempat |

## Isu Terbuka

- [ ] `sqlc.yaml` belum ada — buat di T1.1 bersama query pertama di `db/queries/`
- [ ] Repo frontend butuh CI (lint → typecheck → build) dan README sendiri
- [ ] Log internal go-redis masih lewat `log` bawaan Go, belum zap (Fase 4 / T4.4)
- [ ] Samakan versi Go antara `CLAUDE.md` (1.27.x) dan proyek (1.26.5)

## Cara Verifikasi Cepat

```bash
make infra-up && make migrate-up && make run
curl localhost:8080/api/health/ready   # {"status":"ok","checks":{"postgres":"up","redis":"up"}}
make test && make lint
```
