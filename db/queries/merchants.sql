-- name: CreateMerchant :one
INSERT INTO merchants (user_id, business_name, api_key_hash, callback_url)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Status pemilik dibaca di query yang sama (JOIN users) — sama dengan query wallet, sehingga
-- akun nonaktif ditolak usecase tanpa query kedua.
-- name: GetMerchantByUserID :one
SELECT sqlc.embed(m), u.is_active AS owner_active
FROM merchants m JOIN users u ON u.id = m.user_id
WHERE m.user_id = $1;

-- Lookup Payment API lewat index UNIQUE api_key_hash (SHA-256 hex dari API key).
-- name: GetMerchantByAPIKeyHash :one
SELECT sqlc.embed(m), u.is_active AS owner_active
FROM merchants m JOIN users u ON u.id = m.user_id
WHERE m.api_key_hash = $1;

-- name: GetMerchantByID :one
SELECT sqlc.embed(m), u.is_active AS owner_active
FROM merchants m JOIN users u ON u.id = m.user_id
WHERE m.id = $1;

-- Saldo merchant dimutasi checkout (credit) & refund (debit). OF m: hanya baris merchant yang
-- dikunci, status pemilik ikut terbaca di snapshot yang sama. FOR NO KEY UPDATE: konvensi lock
-- baris (INSERT transactions ber-FK merchant_id mengambil KEY SHARE yang tidak bentrok).
-- name: LockMerchantByID :one
SELECT sqlc.embed(m), u.is_active AS owner_active
FROM merchants m JOIN users u ON u.id = m.user_id
WHERE m.id = $1
FOR NO KEY UPDATE OF m;

-- name: UpdateMerchantBalance :execrows
UPDATE merchants SET balance = $2, updated_at = now() WHERE id = $1;
