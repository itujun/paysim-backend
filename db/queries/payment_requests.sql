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
