package domain

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Wallet adalah dompet milik User ber-role user (1:1). Saldo hanya boleh diubah lewat
// Debit/Credit di dalam TxManager.WithinTx, setelah baris wallet dikunci (LockByIDs).
type Wallet struct {
	ID      uuid.UUID
	UserID  uuid.UUID
	Balance Money
	// OwnerActive = users.is_active pemilik, dibaca di query yang sama dengan wallet (termasuk
	// LockByIDs), sehingga status akun & saldo berasal dari satu snapshot tanpa query tambahan.
	OwnerActive bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

var (
	ErrInvalidAmount       = errors.New("domain: nominal harus lebih dari 0")
	ErrInsufficientBalance = errors.New("domain: saldo tidak mencukupi")
	ErrMoneyOverflow       = errors.New("domain: saldo melebihi batas maksimum")
)

// Debit mengurangi saldo. Saldo tidak pernah negatif (CHECK balance >= 0 di DB jadi lapisan kedua).
func (w *Wallet) Debit(amount Money) error {
	b, err := debit(w.Balance, amount)
	if err != nil {
		return err
	}
	w.Balance = b
	return nil
}

// Credit menambah saldo, ditolak bila hasilnya melewati MaxMoney.
func (w *Wallet) Credit(amount Money) error {
	b, err := credit(w.Balance, amount)
	if err != nil {
		return err
	}
	w.Balance = b
	return nil
}

// debit & credit dipisah dari Wallet agar bisa dipakai ulang untuk saldo merchant (Fase 2).
// Asumsi: balance selalu di rentang [0, MaxMoney].
func debit(balance, amount Money) (Money, error) {
	switch {
	case amount <= 0:
		return 0, ErrInvalidAmount
	case amount > balance:
		return 0, ErrInsufficientBalance
	}
	return balance - amount, nil
}

func credit(balance, amount Money) (Money, error) {
	switch {
	case amount <= 0:
		return 0, ErrInvalidAmount
	case amount > MaxMoney-balance: // bentuk ini tidak bisa overflow int64, beda dengan balance+amount > MaxMoney
		return 0, ErrMoneyOverflow
	}
	return balance + amount, nil
}

// LockOrder mengembalikan ids tanpa duplikat, terurut naik. Ini urutan kanonik penguncian
// wallet: semua jalur yang mengunci >1 wallet memakai urutan yang sama sehingga tidak bisa
// deadlock (transfer A→B dan B→A sama-sama mengunci ID terkecil dulu).
// Perbandingan byte demi byte identik dengan ORDER BY uuid di Postgres (memcmp 16 byte).
func LockOrder(ids ...uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(out)
}

// WalletReader adalah operasi wallet yang aman di luar transaksi: hanya baca, tanpa lock.
type WalletReader interface {
	// GetByUserID mengembalikan ErrWalletNotFound jika user tidak punya wallet.
	GetByUserID(ctx context.Context, userID uuid.UUID) (Wallet, error)
}

// WalletRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx — di luar transaksi,
// lock langsung lepas dan update saldo tidak lagi terlindungi.
type WalletRepository interface {
	WalletReader
	// LockByIDs mengunci wallet (SELECT ... FOR NO KEY UPDATE) dalam urutan LockOrder(ids...):
	// input di-dedupe, hasil terurut sesuai ID. ErrWalletNotFound jika ada ID yang tidak ada.
	LockByIDs(ctx context.Context, ids ...uuid.UUID) ([]Wallet, error)
	// UpdateBalance menyimpan saldo absolut hasil Debit/Credit pada wallet yang sudah dikunci.
	// ErrWalletNotFound jika ID tidak ada.
	UpdateBalance(ctx context.Context, id uuid.UUID, newBalance Money) error
}
