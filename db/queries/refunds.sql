-- Di dalam tx refund, setelah invoice & merchant dikunci (kunci induk sebelum INSERT anak ber-FK).
-- name: InsertRefund :exec
INSERT INTO refunds (id, payment_request_id, merchant_id, amount, status, reason, failure_code, reference_id, processed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- Backstop Idempotency-Key (UNIQUE reference_id).
-- name: GetRefundByReference :one
SELECT * FROM refunds WHERE reference_id = $1;
