-- created_at = clock_timestamp() (bukan default now() = waktu MULAI tx): INSERT ledger selalu
-- terjadi setelah wallet terkunci, jadi urutan created_at per wallet = urutan lock = urutan
-- balance_after. Dengan now(), tx yang mulai lebih dulu tetapi mendapat lock belakangan
-- tercatat "lebih lama" padahal saldonya lebih baru — riwayat terbaru-dulu jadi tidak konsisten.
-- name: InsertTransaction :exec
INSERT INTO transactions (wallet_id, merchant_id, payment_request_id, type, amount, balance_after, reference_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, clock_timestamp());

-- Backstop Idempotency-Key: entri dengan reference_id deterministik (UUIDv5 dari key) yang sudah
-- ter-COMMIT. Dipanggil setelah wallet dikunci (READ COMMITTED: statement ini membaca commit tx
-- yang lebih dulu memegang lock). Memakai idx_transactions_reference_id.
-- name: GetWalletTransactionByReference :one
SELECT * FROM transactions
WHERE reference_id = @reference_id AND wallet_id = @wallet_id AND type = @type
LIMIT 1;

-- Riwayat wallet, terbaru dulu, keyset pagination (created_at, id) — memakai index
-- idx_transactions_wallet_id (wallet_id, created_at DESC); id hanya pemecah seri.
-- Filter opsional: types kosong = semua; [from_time, to_time); cursor_at NULL = halaman pertama.
-- Lawan transaksi transfer = wallet di baris pasangan (reference_id sama, wallet lain);
-- LATERAL ... LIMIT 1 menjamin satu baris per entri walau data pasangan tidak wajar.
-- name: ListWalletTransactions :many
SELECT sqlc.embed(t), cp.wallet_id AS counterparty_wallet_id
FROM transactions t
LEFT JOIN LATERAL (
    SELECT p.wallet_id
    FROM transactions p
    WHERE t.type IN ('transfer_in', 'transfer_out')
      AND p.reference_id = t.reference_id
      AND p.type IN ('transfer_in', 'transfer_out')
      AND p.wallet_id <> t.wallet_id
    LIMIT 1
) cp ON true
WHERE t.wallet_id = @wallet_id
  AND (cardinality(@types::text[]) = 0 OR t.type = ANY(@types::text[]))
  AND (sqlc.narg(from_time)::timestamptz IS NULL OR t.created_at >= sqlc.narg(from_time))
  AND (sqlc.narg(to_time)::timestamptz IS NULL OR t.created_at < sqlc.narg(to_time))
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (t.created_at, t.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY t.created_at DESC, t.id DESC
LIMIT @row_limit;

-- Rekonstruksi checkout/refund yang sudah ter-COMMIT (invoice sudah dikunci pemanggil). Paling
-- banyak satu baris: UNIQUE parsial uq_transactions_payment_request_type (sekaligus index-nya).
-- name: GetTransactionByPaymentRequest :one
SELECT * FROM transactions WHERE payment_request_id = $1 AND type = $2;
