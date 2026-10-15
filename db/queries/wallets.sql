-- name: CreateWallet :one
INSERT INTO wallets (user_id)
VALUES ($1)
RETURNING *;

-- name: GetWalletByUserID :one
SELECT * FROM wallets WHERE user_id = $1;

-- Mengunci beberapa wallet sekaligus. ORDER BY id membuat lock diambil berurutan ID naik
-- (LockRows berjalan di atas Sort), apa pun urutan input — dua transfer berlawanan arah
-- (A→B dan B→A) mengunci dalam urutan sama sehingga tidak bisa deadlock.
-- name: LockWalletsByIDs :many
SELECT * FROM wallets WHERE id = ANY(@ids::uuid[]) ORDER BY id FOR UPDATE;

-- Saldo absolut dihitung di Go dari baris yang sudah dikunci (aturan Debit/Credit di domain).
-- CHECK (balance >= 0) tetap jadi lapisan pertahanan kedua.
-- name: UpdateWalletBalance :execrows
UPDATE wallets SET balance = $2, updated_at = now() WHERE id = $1;
