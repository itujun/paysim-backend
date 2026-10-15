-- name: InsertTransaction :exec
INSERT INTO transactions (wallet_id, merchant_id, payment_request_id, type, amount, balance_after, reference_id)
VALUES ($1, $2, $3, $4, $5, $6, $7);
