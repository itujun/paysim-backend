-- Payment request (invoice) merchant. Status = gerbang idempotensi alami checkout (T2.4): baris
-- ini dikunci (FOR NO KEY UPDATE) sebelum wallet/merchant, lalu pending → paid sekali saja.
CREATE TABLE payment_requests (
    id              UUID PRIMARY KEY DEFAULT uuidv7(),
    merchant_id     UUID NOT NULL REFERENCES merchants(id),
    amount          NUMERIC(19,2) NOT NULL CHECK (amount > 0),
    -- NULL = tanpa deskripsi (string kosong tidak disimpan). Batas = domain.MaxPaymentDescriptionLen.
    description     TEXT CHECK (char_length(description) BETWEEN 1 AND 255),
    -- Callback default merchant atau override per invoice; diselesaikan usecase saat create.
    callback_url    TEXT NOT NULL CHECK (callback_url <> ''),
    -- Harus identik dengan domain.PaymentStatus (dijaga test di repository/postgres).
    status          TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'paid', 'expired', 'refunded')),
    paid_by_user_id UUID REFERENCES users(id),
    expires_at      TIMESTAMPTZ NOT NULL,
    paid_at         TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_payment_requests_expiry CHECK (expires_at > created_at),
    -- Pembayar & waktu bayar terisi bersamaan, tepat untuk status yang pernah dibayar
    -- (refunded = pernah paid, refund hanya penuh).
    CONSTRAINT chk_payment_requests_paid CHECK (
        (paid_at IS NULL) = (paid_by_user_id IS NULL) AND
        (status IN ('paid', 'refunded')) = (paid_at IS NOT NULL)
    )
);

-- Daftar invoice merchant terbaru dulu (keyset created_at, id) — dashboard merchant (T3.7).
CREATE INDEX idx_payment_requests_merchant_id ON payment_requests(merchant_id, created_at DESC);
-- Scanner auto-expire (T2.3) hanya membaca invoice pending yang sudah lewat batas.
CREATE INDEX idx_payment_requests_expires_at ON payment_requests(expires_at) WHERE status = 'pending';

-- FK yang ditunda sejak 000006 (tabel payment_requests belum ada saat itu).
ALTER TABLE transactions ADD CONSTRAINT fk_transactions_payment_request
    FOREIGN KEY (payment_request_id) REFERENCES payment_requests(id);

-- Entri payment/refund wajib menunjuk invoice-nya; tipe lain tidak boleh. Dicerminkan
-- domain.Transaction.Validate.
ALTER TABLE transactions ADD CONSTRAINT chk_transactions_payment_request CHECK (
    (type IN ('payment_in', 'payment_out', 'refund_in', 'refund_out')) = (payment_request_id IS NOT NULL)
);

-- Lapis terakhir idempotensi checkout/refund: paling banyak satu entri per (invoice, tipe) —
-- satu invoice tidak bisa dibayar atau di-refund dua kali walau ada bug kode / SQL manual.
-- Sekaligus index lookup rekonstruksi respons checkout dari ledger.
CREATE UNIQUE INDEX uq_transactions_payment_request_type
    ON transactions(payment_request_id, type) WHERE payment_request_id IS NOT NULL;
