-- name: CreateRefreshToken :one
INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Serialisasi operasi sesi per user: Rotate, logout, dan logout-all mengunci baris users LEBIH
-- DULU (urutan lock selalu users → refresh_tokens), lalu statement berikutnya membaca snapshot
-- baru. Tanpa ini (READ COMMITTED) logout yang menunggu baris token yang sedang dirotasi hanya
-- memeriksa ulang baris itu — token pengganti yang di-INSERT Rotate tidak ada di snapshot-nya,
-- sehingga lolos dari pencabutan (terbukti TestLogoutVsRotate_Postgres).
-- FOR NO KEY UPDATE: tidak bentrok dengan FOR KEY SHARE milik INSERT refresh_tokens (login) dan
-- INSERT wallets/merchants (FK user_id).
-- name: LockUserByRefreshTokenHash :one
SELECT u.id FROM users u
WHERE u.id = (SELECT rt.user_id FROM refresh_tokens rt WHERE rt.token_hash = $1)
FOR NO KEY UPDATE;

-- name: LockUserByID :one
SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE;

-- Mengambil token beserta pemiliknya dalam SATU query di dalam tx rotasi, agar tidak ada
-- query DB yang bisa gagal setelah COMMIT (token lama sudah revoked tapi token baru belum
-- sampai ke klien → retry klien terbaca sebagai reuse → sesi sah ikut mati).
-- OF rt: baris token dikunci (users sudah dikunci LockUserByRefreshTokenHash). Request kedua
-- dengan token yang sama menunggu, lalu melihat revoked = true (sudah dirotasi request pertama).
-- Sejak lock users, lock ini lapisan kedua untuk jalur yang mengubah token tanpa lock users.
-- FOR NO KEY UPDATE: konvensi lock baris yang kolom key-nya tidak diubah (lihat LockWalletsByIDs).
-- name: GetRefreshTokenWithOwnerForUpdate :one
SELECT sqlc.embed(rt), sqlc.embed(u)
FROM refresh_tokens rt
JOIN users u ON u.id = rt.user_id
WHERE rt.token_hash = $1
FOR NO KEY UPDATE OF rt;

-- name: RevokeRefreshToken :exec
UPDATE refresh_tokens SET revoked = true WHERE id = $1;

-- name: RevokeRefreshTokenFamily :exec
UPDATE refresh_tokens SET revoked = true WHERE family_id = $1 AND NOT revoked;

-- Logout satu sesi: cari family dari hash token, cabut seluruh family-nya. Dijalankan setelah
-- LockUserByRefreshTokenHash di tx yang sama. Hash tak dikenal → subquery NULL → 0 baris.
-- name: RevokeRefreshTokenFamilyByHash :exec
UPDATE refresh_tokens AS rt SET revoked = true
WHERE rt.family_id = (SELECT src.family_id FROM refresh_tokens AS src WHERE src.token_hash = $1)
  AND NOT rt.revoked;

-- Logout dari semua perangkat: cabut setiap sesi milik user (setelah LockUserByID).
-- name: RevokeAllUserRefreshTokens :exec
UPDATE refresh_tokens SET revoked = true WHERE user_id = $1 AND NOT revoked;
