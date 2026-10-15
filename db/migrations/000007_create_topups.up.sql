-- Top-up via Midtrans Snap. Gerbang idempotensi webhook: wallet hanya di-credit pada transisi
-- pending → success, di tx yang sama dengan FOR UPDATE baris ini + lock wallet + insert ledger.
-- Entri ledger 'topup' menunjuk baris ini lewat transactions.reference_id.
CREATE TABLE topups (
    id           UUID PRIMARY KEY DEFAULT uuidv7(),
    wallet_id    UUID NOT NULL REFERENCES wallets(id),
    -- Dikirim ke Snap API; kunci lookup notifikasi webhook. Batas Midtrans: maks. 50 karakter.
    order_id     TEXT NOT NULL UNIQUE CHECK (char_length(order_id) BETWEEN 1 AND 50),
    -- gross_amount IDR di Midtrans wajib bilangan bulat → hanya rupiah utuh.
    amount       NUMERIC(19,2) NOT NULL CHECK (amount > 0 AND amount = trunc(amount)),
    -- Harus identik dengan domain.TopupStatus (dijaga test di repository/postgres).
    status       TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'success', 'failed', 'expired')),
    snap_token   TEXT, -- diisi setelah Snap API sukses (I/O ke Midtrans di luar tx)
    redirect_url TEXT, -- untuk melanjutkan pembayaran yang masih pending
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at   TIMESTAMPTZ, -- terisi tepat saat pending → success (bersamaan dengan credit wallet)
    -- settled_at terisi ⇔ status success: tidak ada top-up "success" tanpa waktu settle atau sebaliknya.
    CONSTRAINT chk_topups_settled_at CHECK ((status = 'success') = (settled_at IS NOT NULL))
);

CREATE INDEX idx_topups_wallet_id ON topups(wallet_id, created_at DESC);
