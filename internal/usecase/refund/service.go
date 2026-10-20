// Package refund berisi logika refund penuh atas invoice yang sudah dibayar (T2.10–T2.11):
// debit saldo merchant + credit wallet pembayar + invoice refunded + webhook, satu transaksi.
package refund

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	// ErrPaymentNotFound: invoice tidak ada ATAU milik merchant lain — sengaja satu error (anti-IDOR).
	ErrPaymentNotFound = errors.New("refund: payment request tidak ditemukan")
	// ErrMerchantMissing: principal merchant tanpa baris merchants (inkonsistensi data) → 500.
	ErrMerchantMissing = errors.New("refund: user merchant tidak punya profil merchant (inkonsistensi data)")
	// errMissingReference: wiring tanpa middleware Idempotency → 500.
	errMissingReference = errors.New("refund: reference_id kosong")
)

// Notifier: sinyal non-blocking ke dispatcher webhook setelah COMMIT (worker.Signal).
type Notifier interface{ Notify() }

type Deps struct {
	Merchants domain.MerchantReader
	Refunds   domain.RefundReader // riwayat refund (US5.4)
	Tx        domain.TxManager
	Notifier  Notifier         // nil = dispatcher hanya polling
	Now       func() time.Time // nil = time.Now
}

type Service struct {
	merchants domain.MerchantReader
	refunds   domain.RefundReader
	tx        domain.TxManager
	notifier  Notifier
	now       func() time.Time
}

func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{merchants: d.Merchants, refunds: d.Refunds, tx: d.Tx, notifier: d.Notifier, now: d.Now}
}

type CreateInput struct {
	MerchantUserID uuid.UUID // dari Principal (API key / JWT), bukan body
	PaymentID      uuid.UUID
	Reason         string    // di-trim; kosong = tanpa alasan
	ReferenceID    uuid.UUID // UUIDv5 Idempotency-Key (middleware)
}

// Create me-refund penuh invoice milik merchant pemanggil, SINKRON dalam satu transaksi.
//
// Prasyarat gagal → error tanpa baris refund: invoice tidak ada / milik merchant lain
// (ErrPaymentNotFound), sudah di-refund (domain.ErrPaymentAlreadyRefunded), belum dibayar
// (domain.ErrPaymentNotRefundable), akun merchant nonaktif. Eksekusi gagal (saldo merchant
// kurang, saldo wallet pembayar melewati batas) → refund berstatus failed TERSIMPAN + webhook
// refund.failed, dikembalikan tanpa error. Sukses → refund succeeded + ledger refund_out
// (merchant) & refund_in (wallet) + invoice refunded + webhook refund.succeeded.
//
// Urutan lock kanonik jalur invoice: payment_requests → wallets → merchants (sama dengan checkout).
func (s *Service) Create(ctx context.Context, in CreateInput) (domain.Refund, error) {
	in.Reason = strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(in.Reason) > domain.MaxRefundReasonLen {
		return domain.Refund{}, domain.Invalid("reason", "maksimal %d karakter", domain.MaxRefundReasonLen)
	}
	if in.ReferenceID == uuid.Nil {
		return domain.Refund{}, errMissingReference
	}
	m, err := s.merchants.GetByUserID(ctx, in.MerchantUserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Refund{}, fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, in.MerchantUserID)
	}
	if err != nil {
		return domain.Refund{}, err
	}
	if !m.OwnerActive { // auth stateless / API key tidak membawa status akun
		return domain.Refund{}, domain.ErrAccountInactive
	}

	var (
		res   domain.Refund
		fresh bool // refund baru (bukan rekonstruksi) → bangunkan dispatcher
	)
	err = s.tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		p, err := r.Payments.LockByID(ctx, in.PaymentID)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			return ErrPaymentNotFound
		case err != nil:
			return err
		case p.MerchantID != m.ID:
			return ErrPaymentNotFound // invoice merchant lain: tidak dibedakan dari tidak ada
		}
		// Backstop Idempotency-Key setelah invoice dikunci (retry serentak antre di lock ini dan
		// membaca commit yang pertama): refund dengan reference sama sudah ada → hasil yang sama.
		if prior, err := r.Refunds.FindByReference(ctx, in.ReferenceID); err == nil {
			if prior.PaymentRequestID != p.ID {
				return domain.ErrIdempotencyKeyReused
			}
			res = prior
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}

		refunded := p
		now := s.now()
		if err := refunded.MarkRefunded(now); err != nil {
			return err // ErrPaymentAlreadyRefunded (409) / ErrPaymentNotRefundable (422)
		}
		if p.PaidByUserID == nil { // CHECK chk_payment_requests_paid: paid ⇔ pembayar terisi
			return fmt.Errorf("refund: invoice %s paid tanpa pembayar", p.ID)
		}
		// Pembayar dibaca lewat Repos tx (tanpa lock), lalu dikunci dengan urutan kanonik.
		payer, err := r.Wallets.GetByUserID(ctx, *p.PaidByUserID)
		if err != nil {
			return fmt.Errorf("refund: wallet pembayar invoice %s: %w", p.ID, err)
		}
		ws, err := r.Wallets.LockByIDs(ctx, payer.ID)
		if err != nil {
			return err
		}
		w := ws[0]
		locked, err := r.Merchants.LockByID(ctx, m.ID)
		if err != nil {
			return err
		}
		// Pemilik wallet nonaktif TETAP menerima refund: uangnya memang milik pembayar.
		failure := move(&locked, &w, p.Amount)

		res, err = domain.NewRefund(p, in.Reason, in.ReferenceID, failure, now)
		if err != nil {
			return err
		}
		if failure == nil {
			if err := applyRefund(ctx, r, refunded, locked, w, in.ReferenceID); err != nil {
				return err
			}
		}
		if err := r.Refunds.Insert(ctx, res); err != nil {
			return err
		}
		event, err := domain.NewWebhookLog(m.ID, new(p.ID), webhookType(res), p.CallbackURL, refundData(res), now)
		if err != nil {
			return err
		}
		if err := r.Webhooks.Enqueue(ctx, event); err != nil {
			return err
		}
		fresh = true
		return nil
	})
	if err != nil {
		return domain.Refund{}, err
	}
	if fresh && s.notifier != nil {
		s.notifier.Notify()
	}
	return res, nil
}

// move memindahkan amount merchant → wallet pada salinan entitas yang terkunci. Gagal = kode
// alasan (tidak ada yang tersimpan); sukses = nil, saldo kedua entitas sudah berubah.
func move(m *domain.Merchant, w *domain.Wallet, amount domain.Money) *domain.RefundFailureCode {
	if err := m.Debit(amount); err != nil {
		return new(domain.RefundInsufficientMerchantBalance)
	}
	if err := w.Credit(amount); err != nil {
		return new(domain.RefundWalletBalanceLimit)
	}
	return nil
}

// applyRefund menyimpan perpindahan uang: saldo, dua entri ledger, status invoice.
func applyRefund(ctx context.Context, r domain.Repos, p domain.PaymentRequest, m domain.Merchant, w domain.Wallet, ref uuid.UUID) error {
	if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
		return err
	}
	if err := r.Merchants.UpdateBalance(ctx, m.ID, m.Balance); err != nil {
		return err
	}
	entryRef := domain.EntryRef{ReferenceID: new(ref), PaymentRequestID: new(p.ID)}
	out, err := domain.NewMerchantEntry(m, domain.TransactionRefundOut, p.Amount, entryRef)
	if err != nil {
		return err
	}
	in, err := domain.NewWalletEntry(w, domain.TransactionRefundIn, p.Amount, entryRef)
	if err != nil {
		return err
	}
	for _, e := range []domain.Transaction{out, in} {
		if err := r.Transactions.Insert(ctx, e); err != nil {
			return err
		}
	}
	return r.Payments.UpdateStatus(ctx, p)
}

func webhookType(f domain.Refund) domain.WebhookEventType {
	if f.Status == domain.RefundSucceeded {
		return domain.WebhookRefundSucceeded
	}
	return domain.WebhookRefundFailed
}

// refundData: isi "data" webhook refund.succeeded / refund.failed.
func refundData(f domain.Refund) any {
	return struct {
		RefundID    uuid.UUID                 `json:"refund_id"`
		PaymentID   uuid.UUID                 `json:"payment_id"`
		MerchantID  uuid.UUID                 `json:"merchant_id"`
		Amount      domain.Money              `json:"amount"`
		Currency    string                    `json:"currency"`
		Status      domain.RefundStatus       `json:"status"`
		FailureCode *domain.RefundFailureCode `json:"failure_code"`
		Reason      *string                   `json:"reason"`
		ProcessedAt time.Time                 `json:"processed_at"`
	}{f.ID, f.PaymentRequestID, f.MerchantID, f.Amount, "IDR", f.Status, f.FailureCode, f.Reason, f.ProcessedAt.UTC()}
}
