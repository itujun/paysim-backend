-- Di dalam tx refund, setelah invoice & merchant dikunci (kunci induk sebelum INSERT anak ber-FK).
-- name: InsertRefund :exec
INSERT INTO refunds (id, payment_request_id, merchant_id, amount, status, reason, failure_code, reference_id, processed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- Backstop Idempotency-Key (UNIQUE reference_id).
-- name: GetRefundByReference :one
SELECT * FROM refunds WHERE reference_id = $1;

-- Riwayat refund (US5.4 + admin), terbaru dulu. merchant_id NULL = semua (admin).
-- name: ListRefunds :many
SELECT sqlc.embed(r), m.business_name AS merchant_name, p.description AS payment_description
FROM refunds r
JOIN merchants m ON m.id = r.merchant_id
JOIN payment_requests p ON p.id = r.payment_request_id
WHERE (sqlc.narg(merchant_id)::uuid IS NULL OR r.merchant_id = sqlc.narg(merchant_id))
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status))
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (r.processed_at, r.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY r.processed_at DESC, r.id DESC
LIMIT @row_limit;
