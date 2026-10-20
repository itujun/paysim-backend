-- name: CreateUser :one
INSERT INTO users (email, password_hash, role)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;

-- Panel admin (US5.5): akun + pasangan 1:1 (wallet / merchant), terbaru dulu, keyset (created_at, id).
-- email_pattern = pola LIKE yang sudah di-escape usecase/repository ('' = tanpa filter).
-- name: ListAccounts :many
SELECT u.id, u.email, u.role, u.is_active, u.created_at, u.updated_at,
    w.id AS wallet_id, w.balance AS wallet_balance,
    m.id AS merchant_id, m.business_name AS merchant_business_name, m.balance AS merchant_balance
FROM users u
LEFT JOIN wallets w ON w.user_id = u.id
LEFT JOIN merchants m ON m.user_id = u.id
WHERE (sqlc.narg(role)::text IS NULL OR u.role = sqlc.narg(role))
  AND (@email_pattern::text = '' OR u.email LIKE @email_pattern ESCAPE '\')
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (u.created_at, u.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY u.created_at DESC, u.id DESC
LIMIT @row_limit;

-- Dipanggil setelah LockUserByID di tx yang sama (users → refresh_tokens).
-- name: SetUserActive :one
UPDATE users SET is_active = $2, updated_at = now() WHERE id = $1 RETURNING *;
