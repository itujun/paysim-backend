// Package wallet berisi logika bisnis wallet user: saldo, transfer P2P, riwayat.
package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// ErrWalletMissing: user ber-role user tanpa wallet. Register membuat keduanya atomik, jadi
// ini inkonsistensi data (bug/manipulasi manual) — dipetakan ke 500, BUKAN 404 ke klien.
// Sengaja tidak membungkus domain.ErrNotFound agar tidak ikut terpetakan sebagai not-found.
var ErrWalletMissing = errors.New("wallet: user tidak punya wallet (inkonsistensi data)")

type Deps struct {
	Wallets      domain.WalletReader
	Transactions domain.TransactionReader
	Tx           domain.TxManager
	Topups       domain.TopupRepository
	Gateway      domain.TopupGateway
	Now          func() time.Time // nil = time.Now; diganti di test
}

type Service struct {
	wallets      domain.WalletReader
	transactions domain.TransactionReader
	tx           domain.TxManager
	topups       domain.TopupRepository
	gateway      domain.TopupGateway
	now          func() time.Time
}

func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{wallets: d.Wallets, transactions: d.Transactions, tx: d.Tx, topups: d.Topups, gateway: d.Gateway, now: d.Now}
}

// GetBalance membaca saldo langsung dari DB (tanpa cache) agar selalu real-time setelah
// transfer/top-up. userID wajib berasal dari access token, bukan input klien (anti-IDOR).
func (s *Service) GetBalance(ctx context.Context, userID uuid.UUID) (domain.Wallet, error) {
	w, err := s.wallets.GetByUserID(ctx, userID)
	if errors.Is(err, domain.ErrWalletNotFound) {
		return domain.Wallet{}, fmt.Errorf("%w: user_id=%s", ErrWalletMissing, userID)
	}
	if err != nil {
		return domain.Wallet{}, err
	}
	return w, nil
}
