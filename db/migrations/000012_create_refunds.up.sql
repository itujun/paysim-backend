-- Refund penuh merchant-initiated (T2.9–T2.11). Diproses SINKRON dalam satu transaksi (uang hanya
-- berpindah di ledger PaySim): status langsung succeeded/failed, tanpa pending. Prasyarat yang gagal
-- (invoice belum dibayar, sudah di-refund, bukan milik merchant) ditolak tanpa baris di sini.
CREATE TABLE refunds (
    id                 UUID PRIMARY KEY, -- dari Go
    payment_request_id UUID NOT NULL REFERENCES payment_requests(id),
    merchant_id        UUID NOT NULL REFERENCES merchants(id), -- denormalisasi: daftar refund per merchant
    amount             NUMERIC(19,2) NOT NULL CHECK (amount > 0), -- = amount invoice (refund penuh)
    -- Harus identik dengan domain.RefundStatus (dijaga test di repository/postgres).
    status             TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    reason             TEXT CHECK (char_length(reason) BETWEEN 1 AND 255),
    failure_code       TEXT CHECK (failure_code IN ('insufficient_merchant_balance', 'wallet_balance_limit')),
    -- UUIDv5 Idempotency-Key: backstop retry bila state Redis hilang setelah COMMIT.
    reference_id       UUID NOT NULL UNIQUE,
    processed_at       TIMESTAMPTZ NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_refunds_failure CHECK ((status = 'failed') = (failure_code IS NOT NULL))
);

-- Refund penuh hanya sekali: paling banyak satu refund sukses per invoice (lapis DB di bawah
-- status invoice 'refunded' & UNIQUE ledger (payment_request_id, type)). Refund gagal boleh berulang.
CREATE UNIQUE INDEX uq_refunds_succeeded ON refunds(payment_request_id) WHERE status = 'succeeded';
CREATE INDEX idx_refunds_merchant_id ON refunds(merchant_id, created_at DESC);
CREATE INDEX idx_refunds_payment_request_id ON refunds(payment_request_id);

-- Outbox: UNIQUE event per invoice kini hanya untuk payment.succeeded — refund.failed bisa terjadi
-- berkali-kali per invoice; refund.succeeded sudah dijamin sekali oleh uq_refunds_succeeded.
DROP INDEX uq_webhook_logs_payment_event;
CREATE UNIQUE INDEX uq_webhook_logs_payment_event
    ON webhook_logs(payment_request_id, event_type)
    WHERE payment_request_id IS NOT NULL AND event_type = 'payment.succeeded';
