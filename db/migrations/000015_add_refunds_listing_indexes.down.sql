DROP INDEX IF EXISTS idx_refunds_processed;
DROP INDEX IF EXISTS idx_refunds_merchant_processed;
CREATE INDEX idx_refunds_merchant_id ON refunds(merchant_id, created_at DESC);
