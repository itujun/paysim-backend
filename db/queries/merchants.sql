-- name: CreateMerchant :one
INSERT INTO merchants (user_id, business_name, api_key_hash, callback_url)
VALUES ($1, $2, $3, $4)
RETURNING *;
