package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestLedger_WalletContract(t *testing.T) {
	repotest.RunWalletRepoContract(t, func(*testing.T) repotest.WalletFixture {
		l := memory.NewLedger()
		return repotest.WalletFixture{
			Tx:      l,
			Wallets: l,
			Topups:  l.Topups(),
			SeedWallet: func(_ *testing.T, balance domain.Money) domain.Wallet {
				return l.AddWallet(uuid.Must(uuid.NewV7()), balance)
			},
			LedgerOf: func(_ *testing.T, walletID uuid.UUID) []domain.Transaction {
				return l.EntriesOf(walletID)
			},
			SetOwnerActive: func(_ *testing.T, w domain.Wallet, active bool) {
				l.SetOwnerActive(w.UserID, active)
			},
		}
	})
}

// Guard khusus memory (Postgres tidak menolak, tapi bisa deadlock): mengunci wallet baru ber-ID
// lebih kecil setelah wallet lain terkunci di tx yang sama melanggar urutan kanonik.
func TestLedger_RejectsOutOfOrderLocking(t *testing.T) {
	l := memory.NewLedger()
	ws := domain.LockOrder(l.AddWallet(uuid.Must(uuid.NewV7()), 1).ID, l.AddWallet(uuid.Must(uuid.NewV7()), 1).ID)
	small, big := ws[0], ws[1]
	ctx := context.Background()

	lockSeq := func(seq ...uuid.UUID) error {
		return l.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			for _, id := range seq {
				if _, err := r.Wallets.LockByIDs(ctx, id); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := lockSeq(big, small); err == nil {
		t.Fatal("lock besar → kecil diterima; want error urutan lock")
	}
	for _, seq := range [][]uuid.UUID{{small, big}, {small, small, big, big}, {big, big}} {
		if err := lockSeq(seq...); err != nil {
			t.Errorf("lock %v: %v; want nil (urutan naik / re-lock baris sama sah)", seq, err)
		}
	}
	// Satu panggilan dengan input terbalik tetap sah: LockByIDs mengurutkan sendiri.
	err := l.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		_, err := r.Wallets.LockByIDs(ctx, big, small)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLedger_PaymentContract(t *testing.T) {
	repotest.RunPaymentRepoContract(t, func(*testing.T) repotest.PaymentFixture {
		l := memory.NewLedger()
		users := memory.NewUserRepository(l)
		return repotest.PaymentFixture{
			Users: users, Merchants: l.Merchants(), Payments: l.PaymentRequests(), Settings: l.Merchants(),
			SetOwnerActive: func(_ *testing.T, userID uuid.UUID, active bool) { l.SetOwnerActive(userID, active) },
			SetPaid: func(t *testing.T, p domain.PaymentRequest, userID uuid.UUID, at time.Time) {
				t.Helper()
				if err := p.MarkPaid(userID, at); err != nil {
					t.Fatal(err)
				}
				l.PaymentRequests().Put(p)
			},
		}
	})
}

func TestLedger_WebhookContract(t *testing.T) {
	repotest.RunWebhookRepoContract(t, func(*testing.T) repotest.WebhookFixture {
		l := memory.NewLedger()
		return repotest.WebhookFixture{
			Tx:       l,
			Delivery: l.Webhooks(),
			Payment: repotest.PaymentFixture{
				Users: memory.NewUserRepository(l), Merchants: l.Merchants(), Payments: l.PaymentRequests(), Settings: l.Merchants(),
			},
		}
	})
}

func TestUserRepository_AccountContract(t *testing.T) {
	repotest.RunAccountRepoContract(t, func(*testing.T) repotest.AccountFixture {
		users := memory.NewUserRepository(memory.NewLedger())
		return repotest.AccountFixture{Users: users, Accounts: users, RefreshTokens: memory.NewRefreshTokenRepository(users)}
	})
}

func TestUserRepository_AdminContract(t *testing.T) {
	repotest.RunAdminRepoContract(t, func(*testing.T) repotest.AdminFixture {
		l := memory.NewLedger()
		users := memory.NewUserRepository(l)
		return repotest.AdminFixture{Admin: users, Webhook: repotest.WebhookFixture{
			Tx: l, Delivery: l.Webhooks(),
			Payment: repotest.PaymentFixture{Users: users, Merchants: l.Merchants(), Payments: l.PaymentRequests(), Settings: l.Merchants()},
		}}
	})
}

func TestLedger_RefundListContract(t *testing.T) {
	repotest.RunRefundListContract(t, func(*testing.T) repotest.RefundListFixture {
		l := memory.NewLedger()
		return repotest.RefundListFixture{Tx: l, Refunds: l.Refunds(), Payment: repotest.PaymentFixture{
			Users: memory.NewUserRepository(l), Merchants: l.Merchants(), Payments: l.PaymentRequests(), Settings: l.Merchants(),
		}}
	})
}
