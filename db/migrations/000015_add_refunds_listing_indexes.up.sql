-- Riwayat refund (US5.4 merchant + panel admin): terbaru dulu, keyset (processed_at, id).
-- processed_at (diisi Go, waktu refund diputuskan) yang ditampilkan & dipakai urutan — bukan
-- created_at (now() = waktu MULAI tx). Index lama (merchant_id, created_at) diganti.
DROP INDEX idx_refunds_merchant_id;
CREATE INDEX idx_refunds_merchant_processed ON refunds(merchant_id, processed_at DESC, id DESC);
CREATE INDEX idx_refunds_processed ON refunds(processed_at DESC, id DESC);
