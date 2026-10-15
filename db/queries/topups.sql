-- created_at/updated_at dari Go (domain.NewTopup): created_at juga start_time masa berlaku
-- sesi pembayaran di gateway, jadi harus sama persis dengan yang dikirim ke Midtrans.
-- name: CreateTopup :exec
INSERT INTO topups (id, wallet_id, order_id, amount, status, source, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7);

-- Transisi bersyarat (status = 'pending') dalam satu statement: aman terhadap notifikasi
-- webhook yang mengubah status bersamaan, tanpa transaksi/lock eksplisit.
-- name: AttachTopupPayment :execrows
UPDATE topups SET snap_token = @snap_token::text, redirect_url = @redirect_url::text, updated_at = now()
WHERE id = @id AND status = 'pending';

-- name: MarkTopupFailed :execrows
UPDATE topups SET status = 'failed', updated_at = now()
WHERE id = $1 AND status = 'pending';

-- Gerbang idempotensi notifikasi: baris dikunci selama status diputuskan (dan saldo di-credit
-- di T1.15) dalam satu tx, sehingga notifikasi ganda untuk order yang sama diproses berurutan.
-- FOR NO KEY UPDATE: konvensi lock baris yang kolom key-nya tidak diubah (lihat LockWalletsByIDs).
-- name: LockTopupByOrderID :one
SELECT * FROM topups WHERE order_id = $1 FOR NO KEY UPDATE;

-- name: UpdateTopupStatus :execrows
UPDATE topups SET status = $2, settled_at = $3, updated_at = $4 WHERE id = $1;

-- Anti-IDOR: kepemilikan difilter di WHERE (bukan dicek setelah baca), sehingga top-up milik
-- orang lain dan ID yang tidak ada sama-sama 0 baris → respons identik.
-- name: GetTopupForUser :one
SELECT t.*
FROM topups t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.id = $1 AND w.user_id = $2;
