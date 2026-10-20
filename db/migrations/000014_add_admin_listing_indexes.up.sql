-- Panel admin (T3.10): daftar seluruh ledger & webhook terbaru dulu (keyset created_at, id) tanpa
-- filter pemilik. Filter wallet/merchant memakai index per pemilik yang sudah ada.
CREATE INDEX idx_transactions_created_at ON transactions(created_at DESC, id DESC);
CREATE INDEX idx_webhook_logs_created_at ON webhook_logs(created_at DESC, id DESC);
