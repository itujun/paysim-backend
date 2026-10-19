DROP INDEX IF EXISTS uq_webhook_logs_payment_event;
CREATE UNIQUE INDEX uq_webhook_logs_payment_event
    ON webhook_logs(payment_request_id, event_type) WHERE payment_request_id IS NOT NULL;
DROP TABLE IF EXISTS refunds;
