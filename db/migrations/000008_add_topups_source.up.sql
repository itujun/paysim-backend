-- Asal top-up: 'midtrans' (Snap + webhook) atau 'simulated' (top-up simulasi instan, jalur
-- cadangan demo US2.2, di balik ENABLE_SIMULATED_TOPUP). Baris lama otomatis 'midtrans'.
-- Harus identik dengan domain.TopupSource (dijaga test di repository/postgres).
ALTER TABLE topups
    ADD COLUMN source TEXT NOT NULL DEFAULT 'midtrans' CHECK (source IN ('midtrans', 'simulated'));
