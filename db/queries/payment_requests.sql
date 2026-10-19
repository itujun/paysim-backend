-- created_at/updated_at dari Go (domain.NewPaymentRequest): expires_at dihitung dari created_at
-- dan keduanya dikembalikan ke merchant di response create — harus sama persis dengan yang tersimpan.
-- name: CreatePaymentRequest :exec
INSERT INTO payment_requests (id, merchant_id, amount, description, callback_url, status, expires_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8);

-- name: GetPaymentRequest :one
SELECT * FROM payment_requests WHERE id = $1;

-- Scanner auto-expire (T2.3). Cermin domain.PaymentRequest.Expire: pending & expires_at <= now.
-- SKIP LOCKED: invoice yang sedang dikunci checkout dilewati (tidak menahan pembayaran); bila
-- checkout ternyata gagal, putaran berikutnya yang menandainya. Lock subquery dievaluasi ulang
-- terhadap versi baris terbaru (EvalPlanQual), jadi invoice yang baru saja paid tidak ikut.
-- FOR NO KEY UPDATE: konvensi lock baris (kolom key tidak diubah). Batch + ORDER BY expires_at
-- memakai index parsial idx_payment_requests_expires_at.
-- name: ExpireDuePaymentRequests :execrows
UPDATE payment_requests SET status = 'expired', updated_at = @now
WHERE status = 'pending' AND id IN (
    SELECT id FROM payment_requests
    WHERE status = 'pending' AND expires_at <= @now
    ORDER BY expires_at
    LIMIT @batch
    FOR NO KEY UPDATE SKIP LOCKED
);

-- Gerbang idempotensi alami checkout/refund: invoice dikunci PERTAMA, lalu wallet, lalu merchant
-- (urutan kanonik jalur invoice). FOR NO KEY UPDATE: tidak bentrok dengan FOR KEY SHARE milik
-- INSERT transactions yang merujuk invoice ini (FK payment_request_id) — konvensi lock baris.
-- name: LockPaymentRequestByID :one
SELECT * FROM payment_requests WHERE id = $1 FOR NO KEY UPDATE;

-- Nilai dari domain (MarkPaid/MarkRefunded); CHECK chk_payment_requests_paid jadi lapisan kedua.
-- name: UpdatePaymentRequestStatus :execrows
UPDATE payment_requests
SET status = $2, paid_by_user_id = $3, paid_at = $4, updated_at = $5
WHERE id = $1;

-- Dashboard merchant: invoice terbaru dulu (keyset (created_at, id), idx_payment_requests_merchant_id)
-- + event webhook terakhir per invoice (idx_webhook_logs_payment_request). COALESCE: tanpa event
-- → string kosong / 0 (sqlc tidak bisa menandai kolom LATERAL sebagai nullable).
-- name: ListMerchantPaymentRequests :many
SELECT sqlc.embed(p),
    COALESCE(wh.event_type, '')::text AS webhook_event,
    COALESCE(wh.status, '')::text AS webhook_status,
    COALESCE(wh.attempt_count, 0)::int AS webhook_attempts
FROM payment_requests p
LEFT JOIN LATERAL (
    SELECT w.event_type, w.status, w.attempt_count
    FROM webhook_logs w
    WHERE w.payment_request_id = p.id
    ORDER BY w.created_at DESC, w.id DESC
    LIMIT 1
) wh ON true
WHERE p.merchant_id = @merchant_id
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (p.created_at, p.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT @row_limit;
