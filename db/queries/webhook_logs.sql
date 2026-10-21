-- Outbox: dipanggil di dalam tx pemicu (checkout/refund) setelah merchant dikunci (kunci induk
-- sebelum INSERT anak ber-FK).
-- name: InsertWebhookLog :exec
INSERT INTO webhook_logs (id, merchant_id, payment_request_id, event_type, payload, target_url, status, next_retry_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9);

-- Klaim + lease dalam satu statement: event yang diklaim tidak terlihat worker lain sampai
-- next_retry_at (= now + lease). SKIP LOCKED: tidak menunggu baris yang sedang diklaim/di-INSERT
-- tx lain. attempt_count naik saat klaim = token percobaan untuk SaveWebhookResult.
-- payload::text = byte yang ditandatangani & dikirim apa adanya.
-- name: ClaimDueWebhooks :many
UPDATE webhook_logs w
SET attempt_count = w.attempt_count + 1, last_attempted_at = @now::timestamptz,
    next_retry_at = @lease_until::timestamptz, updated_at = @now::timestamptz
FROM merchants m
WHERE m.id = w.merchant_id AND w.id IN (
    SELECT id FROM webhook_logs
    WHERE status IN ('pending', 'retrying') AND next_retry_at <= @now::timestamptz
    ORDER BY next_retry_at
    LIMIT @batch
    FOR NO KEY UPDATE SKIP LOCKED
)
RETURNING w.id, w.merchant_id, w.payment_request_id, w.event_type, w.payload::text AS payload, w.target_url,
    w.status, w.attempt_count, w.next_retry_at, w.last_attempted_at, w.response_status_code, w.last_error,
    w.delivered_at, w.created_at, m.webhook_secret_enc;

-- Hasil percobaan hanya disimpan bila event masih pada percobaan yang sama (attempt_count):
-- worker yang lease-nya habis tidak menimpa hasil percobaan yang lebih baru.
-- name: SaveWebhookResult :execrows
UPDATE webhook_logs
SET status = @status, next_retry_at = @next_retry_at, last_attempted_at = @last_attempted_at,
    response_status_code = @response_status_code, last_error = @last_error, delivered_at = @delivered_at,
    updated_at = now()
WHERE id = @id AND attempt_count = @attempt_count;

-- Backlog outbox untuk metrik (dibaca tiap scrape): memakai index parsial idx_webhook_logs_due.
-- due = jatuh tempo tetapi belum diklaim (antrean dispatcher), scheduled = menunggu retry atau
-- sedang dikirim (lease). oldest_due_age_seconds = umur event jatuh tempo tertua (0 bila tidak ada):
-- naik terus = dispatcher macet.
-- name: WebhookBacklog :one
SELECT count(*) FILTER (WHERE next_retry_at <= sqlc.arg(now)::timestamptz) AS due,
    count(*) FILTER (WHERE next_retry_at > sqlc.arg(now)::timestamptz) AS scheduled,
    COALESCE(EXTRACT(EPOCH FROM sqlc.arg(now)::timestamptz - min(next_retry_at) FILTER (WHERE next_retry_at <= sqlc.arg(now)::timestamptz)), 0)::float8
        AS oldest_due_age_seconds
FROM webhook_logs
WHERE status IN ('pending', 'retrying');
