package wallet

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	// ErrRecipientNotFound dipakai untuk wallet tujuan yang TIDAK ADA maupun yang pemiliknya
	// NONAKTIF — sengaja satu error agar respons tidak bisa dipakai menebak status akun orang lain.
	ErrRecipientNotFound = errors.New("wallet: wallet tujuan tidak ditemukan")
	ErrSelfTransfer      = errors.New("wallet: tidak bisa transfer ke wallet sendiri")
	// errMissingReference: kesalahan pemanggil (handler/idempotency), bukan input klien → 500.
	errMissingReference = errors.New("wallet: reference_id kosong")
)

type TransferInput struct {
	FromUserID uuid.UUID // dari access token, bukan body request (anti-IDOR)
	ToWalletID uuid.UUID
	Amount     domain.Money
	// ReferenceID menyatukan dua entri ledger transfer. Dari handler = UUIDv5 Idempotency-Key
	// (domain.IdempotencyScope.Reference): retry dengan key sama → reference sama → backstop.
	ReferenceID uuid.UUID
}

type TransferResult struct {
	ReferenceID  uuid.UUID
	FromWalletID uuid.UUID
	ToWalletID   uuid.UUID
	Amount       domain.Money
	BalanceAfter domain.Money // saldo pengirim; saldo penerima tidak pernah dikembalikan
}

// Transfer memindahkan saldo antar wallet user secara atomik: debit pengirim + credit penerima
// + dua entri ledger (transfer_out & transfer_in, reference_id sama) dalam SATU transaksi.
// Kedua wallet dikunci sekaligus lewat LockByIDs (urutan kanonik ID naik) — transfer A→B dan
// B→A yang bersamaan tidak bisa deadlock. Gagal di langkah mana pun = rollback total.
//
// Backstop Idempotency-Key: bila transfer dengan ReferenceID yang sama sudah ter-COMMIT (Redis
// kehilangan state setelah COMMIT), hasil lama dikembalikan tanpa debit baru; ReferenceID sama
// dengan nominal/tujuan berbeda → domain.ErrIdempotencyKeyReused.
func (s *Service) Transfer(ctx context.Context, in TransferInput) (TransferResult, error) {
	if err := validateTransfer(in); err != nil {
		return TransferResult{}, err
	}
	// Di luar tx: ID wallet milik user tidak pernah berubah (1:1, tidak dihapus), dan validasi
	// ke diri sendiri bisa ditolak sebelum ada lock yang diambil.
	from, err := s.GetBalance(ctx, in.FromUserID)
	if err != nil {
		return TransferResult{}, err
	}
	if from.ID == in.ToWalletID {
		return TransferResult{}, ErrSelfTransfer
	}

	res := TransferResult{ReferenceID: in.ReferenceID, FromWalletID: from.ID, ToWalletID: in.ToWalletID, Amount: in.Amount}
	err = s.tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		ws, err := r.Wallets.LockByIDs(ctx, from.ID, in.ToWalletID)
		if errors.Is(err, domain.ErrWalletNotFound) {
			return ErrRecipientNotFound // wallet pengirim sudah terbukti ada, jadi yang hilang tujuan
		}
		if err != nil {
			return err
		}
		sender, recipient := walletByID(ws, from.ID), walletByID(ws, in.ToWalletID)
		switch {
		case sender == nil || recipient == nil:
			return errors.New("wallet: LockByIDs tidak mengembalikan wallet yang diminta")
		}
		// Dicek setelah lock (retry serentak antre di sini dan membaca commit yang pertama) dan
		// sebelum cek status akun: retry operasi yang sudah sukses tetap mendapat hasil yang sama.
		prior, err := priorTransfer(ctx, r, in, sender.ID)
		if err != nil {
			return err
		}
		if prior != nil {
			res.BalanceAfter = prior.BalanceAfter
			return nil
		}
		switch {
		case !sender.OwnerActive: // Auth stateless: token sah ≤ 15 menit setelah akun dinonaktifkan
			return domain.ErrAccountInactive
		case !recipient.OwnerActive:
			return ErrRecipientNotFound
		}

		if err := sender.Debit(in.Amount); err != nil {
			return err
		}
		if err := recipient.Credit(in.Amount); err != nil {
			return err
		}
		ref := domain.EntryRef{ReferenceID: new(in.ReferenceID)}
		for _, leg := range []struct {
			w   *domain.Wallet
			typ domain.TransactionType
		}{{sender, domain.TransactionTransferOut}, {recipient, domain.TransactionTransferIn}} {
			if err := r.Wallets.UpdateBalance(ctx, leg.w.ID, leg.w.Balance); err != nil {
				return err
			}
			entry, err := domain.NewWalletEntry(*leg.w, leg.typ, in.Amount, ref)
			if err != nil {
				return err
			}
			if err := r.Transactions.Insert(ctx, entry); err != nil {
				return err
			}
		}
		res.BalanceAfter = sender.Balance
		return nil
	})
	if err != nil {
		return TransferResult{}, err
	}
	return res, nil // tidak ada I/O setelah COMMIT
}

// priorTransfer mencari transfer yang sudah ter-COMMIT dengan reference yang sama. nil = belum ada.
func priorTransfer(ctx context.Context, r domain.Repos, in TransferInput, fromWalletID uuid.UUID) (*domain.Transaction, error) {
	out, err := r.Transactions.FindByReference(ctx, fromWalletID, domain.TransactionTransferOut, in.ReferenceID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = r.Transactions.FindByReference(ctx, in.ToWalletID, domain.TransactionTransferIn, in.ReferenceID)
	switch {
	case errors.Is(err, domain.ErrNotFound): // reference sama, tujuan berbeda
		return nil, domain.ErrIdempotencyKeyReused
	case err != nil:
		return nil, err
	case out.Amount != in.Amount:
		return nil, domain.ErrIdempotencyKeyReused
	}
	return &out, nil
}

func validateTransfer(in TransferInput) error {
	switch {
	case in.ToWalletID == uuid.Nil:
		return domain.Invalid("to_wallet_id", "wajib diisi")
	case in.Amount <= 0:
		return domain.Invalid("amount", "harus lebih dari 0")
	case in.ReferenceID == uuid.Nil:
		return errMissingReference
	}
	return nil
}

func walletByID(ws []domain.Wallet, id uuid.UUID) *domain.Wallet {
	for i := range ws {
		if ws[i].ID == id {
			return &ws[i]
		}
	}
	return nil
}
