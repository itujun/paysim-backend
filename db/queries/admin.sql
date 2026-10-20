-- Panel admin US5.1: seluruh ledger terbaru dulu, keyset (created_at, id), + email pemilik.
-- name: AdminListTransactions :many
SELECT sqlc.embed(t), u.email AS owner_email
FROM transactions t
LEFT JOIN wallets w ON w.id = t.wallet_id
LEFT JOIN merchants m ON m.id = t.merchant_id
JOIN users u ON u.id = COALESCE(w.user_id, m.user_id)
WHERE (cardinality(@types::text[]) = 0 OR t.type = ANY(@types::text[]))
  AND (sqlc.narg(wallet_id)::uuid IS NULL OR t.wallet_id = sqlc.narg(wallet_id))
  AND (sqlc.narg(merchant_id)::uuid IS NULL OR t.merchant_id = sqlc.narg(merchant_id))
  AND (sqlc.narg(from_time)::timestamptz IS NULL OR t.created_at >= sqlc.narg(from_time))
  AND (sqlc.narg(to_time)::timestamptz IS NULL OR t.created_at < sqlc.narg(to_time))
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (t.created_at, t.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY t.created_at DESC, t.id DESC
LIMIT @row_limit;

-- Panel admin US5.2: event webhook terbaru dulu + nama merchant tujuan. payload tidak diambil
-- (bisa besar; detail cukup status & error).
-- name: AdminListWebhooks :many
SELECT w.id, w.merchant_id, w.payment_request_id, w.event_type, w.target_url, w.status, w.attempt_count,
    w.next_retry_at, w.last_attempted_at, w.response_status_code, w.last_error, w.delivered_at, w.created_at,
    m.business_name AS merchant_name
FROM webhook_logs w
JOIN merchants m ON m.id = w.merchant_id
WHERE (sqlc.narg(status)::text IS NULL OR w.status = sqlc.narg(status))
  AND (sqlc.narg(merchant_id)::uuid IS NULL OR w.merchant_id = sqlc.narg(merchant_id))
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (w.created_at, w.id) < (sqlc.narg(cursor_at), @cursor_id::uuid))
ORDER BY w.created_at DESC, w.id DESC
LIMIT @row_limit;

-- Retry manual US5.2: hanya event failed (tidak dipegang worker mana pun). Satu statement
-- bersyarat: tidak ada race dengan dispatcher. attempt_count dipertahankan (token lease
-- SaveWebhookResult — reset = ABA dengan worker basi). 0 baris → dibedakan NotFound/NotRetryable.
-- name: AdminRetryWebhook :one
UPDATE webhook_logs
SET status = 'retrying', next_retry_at = @now::timestamptz, updated_at = now()
WHERE id = @id AND status = 'failed'
RETURNING id, merchant_id, payment_request_id, event_type, target_url, status, attempt_count,
    next_retry_at, last_attempted_at, response_status_code, last_error, delivered_at, created_at;

-- name: AdminWebhookStatus :one
SELECT status FROM webhook_logs WHERE id = $1;
