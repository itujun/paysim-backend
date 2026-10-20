package repotest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// AdminFixture: AdminReader + jalur tulis asli (TxManager, outbox, pengiriman) dari satu implementasi.
type AdminFixture struct {
	Webhook WebhookFixture
	Admin   domain.AdminReader
}

// RunAdminRepoContract. Data admin bersifat global: setiap subtest memfilter dengan wallet /
// merchant miliknya sendiri. Webhook memakai epoch 1990 (paling awal di antara contract lain) dan
// tidak meninggalkan event yang masih bisa diklaim.
func RunAdminRepoContract(t *testing.T, factory func(t *testing.T) AdminFixture) {
	ctx := context.Background()

	t.Run("ListTransactions: lintas pemilik + email, filter tipe/pemilik/waktu, keyset", func(t *testing.T) {
		f := factory(t)
		pf := f.Webhook.Payment
		u := domain.User{Email: "adm-" + uuid.NewString()[:8] + "@mail.com", PasswordHash: "x", Role: domain.RoleUser}
		if err := pf.Users.CreateWithWallet(ctx, &u); err != nil {
			t.Fatal(err)
		}
		m, _ := pf.SeedMerchant(t)
		p := pf.SeedPayment(t, m, time.Now(), time.Hour)

		var walletID uuid.UUID
		credit := func(typ domain.TransactionType, amount domain.Money) {
			t.Helper()
			err := f.Webhook.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
				w, err := lockWalletOf(ctx, r, u.ID)
				if err != nil {
					return err
				}
				walletID = w.ID
				if err := w.Credit(amount); err != nil {
					return err
				}
				if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
					return err
				}
				e, err := domain.NewWalletEntry(w, typ, amount, domain.EntryRef{ReferenceID: new(uuid.New())})
				if err != nil {
					return err
				}
				return r.Transactions.Insert(ctx, e)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		credit(domain.TransactionTopupSimulated, 100_00)
		credit(domain.TransactionTopupSimulated, 200_00)
		credit(domain.TransactionTopup, 300_00)
		err := f.Webhook.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			if _, err := r.Payments.LockByID(ctx, p.ID); err != nil { // urutan checkout: invoice → merchant
				return err
			}
			mm, err := r.Merchants.LockByID(ctx, m.ID)
			if err != nil {
				return err
			}
			if err := mm.Credit(50_00); err != nil {
				return err
			}
			if err := r.Merchants.UpdateBalance(ctx, mm.ID, mm.Balance); err != nil {
				return err
			}
			e, err := domain.NewMerchantEntry(mm, domain.TransactionPaymentIn, 50_00, domain.EntryRef{PaymentRequestID: new(p.ID), ReferenceID: new(uuid.New())})
			if err != nil {
				return err
			}
			return r.Transactions.Insert(ctx, e)
		})
		if err != nil {
			t.Fatal(err)
		}

		all, err := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{WalletID: &walletID, Limit: 10})
		if err != nil || len(all) != 3 {
			t.Fatalf("wallet: %d %v", len(all), err)
		}
		if all[0].Type != domain.TransactionTopup || all[0].Amount != 300_00 || all[0].OwnerEmail != u.Email || all[2].Amount != 100_00 {
			t.Errorf("urutan/email: %+v", all[0])
		}
		mine, _ := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{MerchantID: &m.ID, Limit: 10})
		if len(mine) != 1 || mine[0].Type != domain.TransactionPaymentIn || mine[0].MerchantID == nil {
			t.Fatalf("merchant: %+v", mine)
		}
		mu, _ := pf.Users.GetByID(ctx, m.UserID)
		if mine[0].OwnerEmail != mu.Email {
			t.Errorf("email pemilik merchant = %q; want %q", mine[0].OwnerEmail, mu.Email)
		}
		sim, _ := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{WalletID: &walletID, Types: []domain.TransactionType{domain.TransactionTopupSimulated}, Limit: 10})
		if len(sim) != 2 {
			t.Errorf("filter tipe = %d", len(sim))
		}
		// from inklusif, to eksklusif — batas tepat di created_at entri tengah.
		mid := all[1].CreatedAt
		from, _ := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{WalletID: &walletID, From: &mid, Limit: 10})
		to, _ := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{WalletID: &walletID, To: &mid, Limit: 10})
		if len(from) != 2 || len(to) != 1 || to[0].ID != all[2].ID {
			t.Errorf("from = %d (want 2), to = %d (want 1)", len(from), len(to))
		}
		page2, _ := f.Admin.ListTransactions(ctx, domain.AdminTransactionFilter{WalletID: &walletID, Limit: 10, After: &domain.Cursor{CreatedAt: all[0].CreatedAt, ID: all[0].ID}})
		if len(page2) != 2 || page2[0].ID != all[1].ID {
			t.Errorf("keyset = %d", len(page2))
		}
	})

	t.Run("ListWebhooks + RetryWebhook: hanya failed, attempt_count dipertahankan, bisa diklaim lagi", func(t *testing.T) {
		f := factory(t)
		wf := f.Webhook
		m, _ := wf.Payment.SeedMerchant(t)
		epoch := time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)
		failed := wf.Enqueue(t, m, epoch.Add(-2*time.Minute))
		done := wf.Enqueue(t, m, epoch.Add(-time.Minute))
		claimed, err := wf.Delivery.ClaimDue(ctx, epoch, time.Minute, 100)
		if err != nil || len(claimed) != 2 {
			t.Fatalf("klaim: %d %v", len(claimed), err)
		}
		for _, c := range claimed {
			w := c.Log
			w.Status, w.NextRetryAt, w.LastError, w.ResponseStatusCode = domain.WebhookFailed, nil, new("HTTP 500"), new(500)
			if w.ID == done.ID {
				w.Status, w.LastError, w.DeliveredAt, w.ResponseStatusCode = domain.WebhookDelivered, nil, new(epoch), new(200)
			}
			if err := wf.Delivery.SaveResult(ctx, w); err != nil {
				t.Fatal(err)
			}
		}

		st := domain.WebhookFailed
		list, err := f.Admin.ListWebhooks(ctx, domain.AdminWebhookFilter{MerchantID: &m.ID, Limit: 10})
		if err != nil || len(list) != 2 || list[0].ID != done.ID || list[0].MerchantName != m.BusinessName {
			t.Fatalf("daftar: %+v %v", list, err)
		}
		if c := list[0].ResponseStatusCode; c == nil || *c != 200 {
			t.Errorf("kode HTTP delivered = %v; want 200", c)
		}
		if c := list[1].ResponseStatusCode; c == nil || *c != 500 {
			t.Errorf("kode HTTP failed = %v; want 500", c)
		}
		onlyFailed, _ := f.Admin.ListWebhooks(ctx, domain.AdminWebhookFilter{MerchantID: &m.ID, Status: &st, Limit: 10})
		if len(onlyFailed) != 1 || onlyFailed[0].ID != failed.ID || onlyFailed[0].LastError == nil || *onlyFailed[0].LastError != "HTTP 500" || onlyFailed[0].AttemptCount != 1 {
			t.Fatalf("filter failed: %+v", onlyFailed)
		}
		page2, _ := f.Admin.ListWebhooks(ctx, domain.AdminWebhookFilter{MerchantID: &m.ID, Limit: 10, After: &domain.Cursor{CreatedAt: list[0].CreatedAt, ID: list[0].ID}})
		if len(page2) != 1 || page2[0].ID != failed.ID {
			t.Errorf("keyset = %d", len(page2))
		}

		if _, err := f.Admin.RetryWebhook(ctx, done.ID, epoch); !errors.Is(err, domain.ErrWebhookNotRetryable) {
			t.Errorf("retry delivered: %v", err)
		}
		if _, err := f.Admin.RetryWebhook(ctx, uuid.Must(uuid.NewV7()), epoch); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("retry tidak ada: %v", err)
		}
		got, err := f.Admin.RetryWebhook(ctx, failed.ID, epoch)
		if err != nil || got.Status != domain.WebhookRetrying || got.AttemptCount != 1 || got.NextRetryAt == nil || !got.NextRetryAt.Equal(epoch) {
			t.Fatalf("retry: %+v %v", got, err)
		}
		if _, err := f.Admin.RetryWebhook(ctx, failed.ID, epoch); !errors.Is(err, domain.ErrWebhookNotRetryable) {
			t.Errorf("retry kedua (sudah retrying): %v", err)
		}
		again, err := wf.Delivery.ClaimDue(ctx, epoch, time.Minute, 100)
		if err != nil || len(again) != 1 || again[0].Log.ID != failed.ID || again[0].Log.AttemptCount != 2 {
			t.Fatalf("klaim ulang: %+v %v", again, err)
		}
		w := again[0].Log
		w.Status, w.NextRetryAt, w.DeliveredAt = domain.WebhookDelivered, nil, new(epoch)
		if err := wf.Delivery.SaveResult(ctx, w); err != nil {
			t.Fatal(err)
		}
	})
}

// lockWalletOf: wallet milik user dikunci di dalam tx (ID dibaca lewat Repos.Wallets).
func lockWalletOf(ctx context.Context, r domain.Repos, userID uuid.UUID) (domain.Wallet, error) {
	w, err := r.Wallets.GetByUserID(ctx, userID)
	if err != nil {
		return domain.Wallet{}, err
	}
	ws, err := r.Wallets.LockByIDs(ctx, w.ID)
	if err != nil {
		return domain.Wallet{}, err
	}
	return ws[0], nil
}
