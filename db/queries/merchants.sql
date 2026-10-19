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
