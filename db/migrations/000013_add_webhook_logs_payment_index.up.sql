-- Dashboard merchant (T3.7): event webhook terbaru per invoice (LATERAL ... ORDER BY created_at
-- DESC, id DESC LIMIT 1). Index unik 000012 hanya mencakup payment.succeeded.
CREATE INDEX idx_webhook_logs_payment_request
    ON webhook_logs(payment_request_id, created_at DESC, id DESC) WHERE payment_request_id IS NOT NULL;
