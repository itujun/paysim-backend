package domain

import "context"

// Repos adalah repository yang terikat ke satu transaksi DB. Hanya didapat dari
// TxManager.WithinTx dan tidak boleh dipakai setelah fn selesai.
type Repos struct {
	Wallets      WalletRepository
	Transactions TransactionRepository
	Topups       TopupTxRepository
	Payments     PaymentRequestTxRepository
	Merchants    MerchantTxRepository
	Webhooks     WebhookTxRepository
	Refunds      RefundTxRepository
}

// TxManager menjalankan fn di dalam satu transaksi DB: COMMIT jika fn mengembalikan nil,
// ROLLBACK jika fn error atau panic (panic diteruskan). Usecase menyusun operasinya sendiri
// dari primitif (lock → Debit/Credit → UpdateBalance → Insert ledger).
//
// Aturan untuk fn:
//   - pakai ctx & r yang diberikan, bukan repository di luar transaksi;
//   - jangan memanggil I/O eksternal (Midtrans, webhook merchant) — lock baris tertahan
//     selama panggilan itu, dan hasilnya tidak ikut ter-rollback;
//   - jangan memanggil WithinTx bersarang.
type TxManager interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context, r Repos) error) error
}
