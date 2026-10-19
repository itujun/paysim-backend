-- created_at/updated_at dari Go (domain.NewPaymentRequest): expires_at dihitung dari created_at
-- dan keduanya dikembalikan ke merchant di response create — harus sama persis dengan yang tersimpan.
-- name: CreatePaymentRequest :exec
INSERT INTO payment_requests (id, merchant_id, amount, description, callback_url, status, expires_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8);

-- name: GetPaymentRequest :one
SELECT * FROM payment_requests WHERE id = $1;
