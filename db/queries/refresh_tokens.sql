-- name: CreateRefreshToken :one
INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Mengambil token beserta pemiliknya dalam SATU query di dalam tx rotasi, agar tidak ada
-- query DB yang bisa gagal setelah COMMIT (token lama sudah revoked tapi token baru belum
-- sampai ke klien → retry klien terbaca sebagai reuse → sesi sah ikut mati).
-- OF rt: hanya baris token yang dikunci (bukan users). Request kedua dengan token yang sama
-- menunggu di sini, lalu melihat revoked = true (sudah dirotasi request pertama).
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

-- Logout satu sesi: cari family dari hash token, cabut seluruh family-nya dalam SATU statement
-- (atomik tanpa transaksi eksplisit). Hash tak dikenal → subquery NULL → 0 baris, bukan error.
-- name: RevokeRefreshTokenFamilyByHash :exec
UPDATE refresh_tokens AS rt SET revoked = true
WHERE rt.family_id = (SELECT src.family_id FROM refresh_tokens AS src WHERE src.token_hash = $1)
  AND NOT rt.revoked;

-- Logout dari semua perangkat: cabut setiap sesi milik user.
-- name: RevokeAllUserRefreshTokens :exec
UPDATE refresh_tokens SET revoked = true WHERE user_id = $1 AND NOT revoked;
