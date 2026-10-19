-- Secret webhook per merchant (T2.6): HMAC-SHA256 payload PaySim → merchant butuh nilai mentah,
-- jadi disimpan TERENKRIPSI (AES-256-GCM, kunci env WEBHOOK_SECRET_KEY — pkg/secretbox), bukan
-- di-hash. Nullable: merchant yang terdaftar sebelum T2.6 belum punya secret sampai di-rotate
-- (webhook ke merchant tanpa secret ditandai gagal dengan alasan jelas, bukan dikirim tanpa tanda tangan).
ALTER TABLE merchants ADD COLUMN webhook_secret_enc BYTEA;
