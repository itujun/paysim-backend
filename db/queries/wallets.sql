-- name: CreateWallet :one
INSERT INTO wallets (user_id)
VALUES ($1)
RETURNING *;

-- owner_active ikut dibaca agar domain.Wallet selalu lengkap (tidak ada field bernilai nol palsu).
-- name: GetWalletByUserID :one
SELECT sqlc.embed(w), u.is_active AS owner_active
FROM wallets w
JOIN users u ON u.id = w.user_id
WHERE w.user_id = $1;

-- Mengunci beberapa wallet sekaligus. ORDER BY id membuat lock diambil berurutan ID naik
-- (LockRows berjalan di atas Sort), apa pun urutan input — dua transfer berlawanan arah
-- (A→B dan B→A) mengunci dalam urutan sama sehingga tidak bisa deadlock.
-- FOR UPDATE OF w: yang dikunci hanya baris wallet; users hanya dibaca (status pemilik ikut
-- terbaca di snapshot yang sama, tanpa query terpisah di dalam tx).
-- name: LockWalletsByIDs :many
SELECT sqlc.embed(w), u.is_active AS owner_active
FROM wallets w
JOIN users u ON u.id = w.user_id
WHERE w.id = ANY(@ids::uuid[])
ORDER BY w.id
FOR UPDATE OF w;

-- Saldo absolut dihitung di Go dari baris yang sudah dikunci (aturan Debit/Credit di domain).
-- CHECK (balance >= 0) tetap jadi lapisan pertahanan kedua.
-- name: UpdateWalletBalance :execrows
UPDATE wallets SET balance = $2, updated_at = now() WHERE id = $1;
