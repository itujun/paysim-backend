-- name: CreateRefreshToken :one
INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Mengambil token beserta pemiliknya dalam SATU query di dalam tx rotasi, agar tidak ada
-- query DB yang bisa gagal setelah COMMIT (token lama sudah revoked tapi token baru belum
-- sampai ke klien → retry klien terbaca sebagai reuse → sesi sah ikut mati).
-- FOR UPDATE OF rt: hanya baris token yang dikunci (bukan users). Request kedua dengan token
-- yang sama menunggu di sini, lalu melihat revoked = true (sudah dirotasi request pertama).
-- name: GetRefreshTokenWithOwnerForUpdate :one
SELECT sqlc.embed(rt), sqlc.embed(u)
FROM refresh_tokens rt
JOIN users u ON u.id = rt.user_id
WHERE rt.token_hash = $1
FOR UPDATE OF rt;

-- name: RevokeRefreshToken :exec
UPDATE refresh_tokens SET revoked = true WHERE id = $1;

-- name: RevokeRefreshTokenFamily :exec
UPDATE refresh_tokens SET revoked = true WHERE family_id = $1 AND NOT revoked;
