-- Outbox webhook PaySim → merchant (T2.7–T2.8). Baris di-INSERT di transaksi yang sama dengan
-- perubahan pemicunya (checkout, refund), lalu dikirim worker dengan lease + retry backoff.
CREATE TABLE webhook_logs (
    id                   UUID PRIMARY KEY, -- dari Go: sekaligus id event di payload & header PaySim-Event-Id
    merchant_id          UUID NOT NULL REFERENCES merchants(id),
    payment_request_id   UUID REFERENCES payment_requests(id),
    -- Harus identik dengan domain.WebhookEventType / WebhookStatus (dijaga test di repository/postgres).
    event_type           TEXT NOT NULL CHECK (event_type IN ('payment.succeeded', 'refund.succeeded', 'refund.failed')),
    payload              JSONB NOT NULL,
    target_url           TEXT NOT NULL CHECK (target_url <> ''),
    status               TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'delivered', 'retrying', 'failed')),
    attempt_count        INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    -- pending/retrying: kapan boleh diklaim worker (juga batas lease saat sedang dikirim); final: NULL.
    next_retry_at        TIMESTAMPTZ,
    last_attempted_at    TIMESTAMPTZ,
    response_status_code INT,
    last_error           TEXT,
    delivered_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_webhook_logs_schedule CHECK ((status IN ('pending', 'retrying')) = (next_retry_at IS NOT NULL)),
    CONSTRAINT chk_webhook_logs_delivered CHECK ((status = 'delivered') = (delivered_at IS NOT NULL))
);

-- Klaim worker: event jatuh tempo paling lama dulu.
CREATE INDEX idx_webhook_logs_due ON webhook_logs(next_retry_at) WHERE status IN ('pending', 'retrying');
-- Daftar per merchant / admin (US5.2), terbaru dulu.
CREATE INDEX idx_webhook_logs_merchant_id ON webhook_logs(merchant_id, created_at DESC);
-- Outbox idempoten: paling banyak satu event per tipe per invoice (mis. satu payment.succeeded).
CREATE UNIQUE INDEX uq_webhook_logs_payment_event
    ON webhook_logs(payment_request_id, event_type) WHERE payment_request_id IS NOT NULL;
