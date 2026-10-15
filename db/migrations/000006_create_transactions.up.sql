-- Ledger utama (append-only): setiap perubahan saldo wallet/merchant = satu baris baru
-- dengan snapshot balance_after, sehingga audit tidak perlu me-replay seluruh riwayat.
CREATE TABLE transactions (
    id                 UUID PRIMARY KEY DEFAULT uuidv7(),
    wallet_id          UUID REFERENCES wallets(id),
    merchant_id        UUID REFERENCES merchants(id),
    -- FK ke payment_requests SENGAJA belum dipasang: tabelnya baru dibuat di Fase 2.
    -- Migrasi pembuat payment_requests (rencana 000008) wajib menambahkan:
    --   ALTER TABLE transactions ADD CONSTRAINT fk_transactions_payment_request
    --       FOREIGN KEY (payment_request_id) REFERENCES payment_requests(id);
    payment_request_id UUID,
    -- Harus identik dengan domain.TransactionType (dijaga test di repository/postgres).
    type               TEXT NOT NULL CHECK (type IN (
        'topup', 'topup_simulated', 'transfer_in', 'transfer_out',
        'payment_in', 'payment_out', 'refund_in', 'refund_out'
    )),
    amount             NUMERIC(19,2) NOT NULL CHECK (amount > 0), -- selalu positif, arah dari type
    balance_after      NUMERIC(19,2) NOT NULL,
    reference_id       UUID, -- mengaitkan baris-baris satu event (mis. dua sisi transfer); top-up → topups.id (000007)
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Exclusive arc: tepat satu pemilik per baris.
    CONSTRAINT chk_exactly_one_owner CHECK (
        (wallet_id IS NOT NULL AND merchant_id IS NULL) OR
        (wallet_id IS NULL AND merchant_id IS NOT NULL)
    )
);

CREATE INDEX idx_transactions_wallet_id ON transactions(wallet_id, created_at DESC);
CREATE INDEX idx_transactions_merchant_id ON transactions(merchant_id, created_at DESC);
CREATE INDEX idx_transactions_reference_id ON transactions(reference_id);
