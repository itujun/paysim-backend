package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	// ErrPaymentNotFound: invoice tidak ada (404). ID UUIDv7 tidak bisa ditebak, jadi halaman
	// checkout boleh dibuka siapa pun yang memegang tautannya — seperti invoice provider lain.
	ErrPaymentNotFound = errors.New("payment: payment request tidak ditemukan")
	// ErrWalletMissing: user ber-role user tanpa wallet = inkonsistensi data → 500.
	ErrWalletMissing = errors.New("payment: user tidak punya wallet (inkonsistensi data)")
	// errMissingReference: kesalahan wiring (handler tanpa middleware Idempotency) → 500.
	errMissingReference = errors.New("payment: reference_id kosong")
)

// CheckoutView: data halaman checkout. Status sudah "efektif": pending yang lewat batas
// ditampilkan expired walau scanner belum menandainya.
type CheckoutView struct {
	Payment      domain.PaymentRequest
	MerchantName string
	PaidByMe     bool // dibayar oleh pemanggil — halaman menampilkan "sudah kamu bayar"
}

// GetCheckout membaca invoice untuk halaman bayar. Tanpa transaksi/lock: hanya tampilan, keputusan
// bayar diambil ulang di Checkout pada baris yang terkunci.
func (s *Service) GetCheckout(ctx context.Context, userID, paymentID uuid.UUID) (CheckoutView, error) {
	p, err := s.payments.GetByID(ctx, paymentID)
	if errors.Is(err, domain.ErrNotFound) {
		return CheckoutView{}, ErrPaymentNotFound
	}
	if err != nil {
		return CheckoutView{}, err
	}
	m, err := s.merchants.GetByID(ctx, p.MerchantID)
	if err != nil { // FK: merchant pemilik invoice selalu ada
		return CheckoutView{}, fmt.Errorf("payment: merchant invoice %s: %w", p.ID, err)
	}
	if p.IsExpired(s.now()) {
		p.Status = domain.PaymentExpired
	}
	return CheckoutView{Payment: p, MerchantName: m.BusinessName, PaidByMe: p.PaidBy(userID)}, nil
}

type CheckoutInput struct {
	UserID    uuid.UUID // dari access token (anti-IDOR)
	PaymentID uuid.UUID
	// ReferenceID = UUIDv5 Idempotency-Key (middleware) → reference_id kedua entri ledger.
	ReferenceID uuid.UUID
}

type CheckoutResult struct {
	Payment      domain.PaymentRequest // status paid, PaidAt terisi
	ReferenceID  uuid.UUID
	WalletID     uuid.UUID
	BalanceAfter domain.Money // saldo wallet pembayar setelah bayar
	newPayment   bool         // false = rekonstruksi (tidak ada event baru)
}

// paymentSucceededData: isi "data" webhook payment.succeeded. Uang = string desimal (Money).
func paymentSucceededData(p domain.PaymentRequest, ref uuid.UUID) any {
	return struct {
		PaymentID   uuid.UUID            `json:"payment_id"`
		MerchantID  uuid.UUID            `json:"merchant_id"`
		Amount      domain.Money         `json:"amount"`
		Currency    string               `json:"currency"`
		Status      domain.PaymentStatus `json:"status"`
		Description *string              `json:"description"`
		PaidAt      *time.Time           `json:"paid_at"`
		ReferenceID uuid.UUID            `json:"reference_id"`
	}{p.ID, p.MerchantID, p.Amount, "IDR", p.Status, p.Description, utcPtr(p.PaidAt), ref}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

// Checkout membayar invoice dengan saldo wallet: debit wallet + credit merchant + entri ledger
// payment_out & payment_in + invoice → paid, dalam SATU transaksi.
//
// Idempotensi tiga lapis (keputusan T2.4): (1) Idempotency-Key di middleware; (2) status invoice
// sebagai gerbang alami — baris invoice dikunci PERTAMA, dan invoice yang sudah dibayar oleh user
// yang sama direkonstruksi dari ledger walau key berbeda (retry dari tab/reload lain tidak bayar
// dua kali, klien yang kehilangan respons tetap melihat sukses); (3) UNIQUE parsial
// (payment_request_id, type) di ledger.
//
// Urutan lock kanonik jalur invoice: payment_requests → wallets → merchants.
func (s *Service) Checkout(ctx context.Context, in CheckoutInput) (CheckoutResult, error) {
	if in.ReferenceID == uuid.Nil {
		return CheckoutResult{}, errMissingReference
	}
	// Di luar tx: wallet milik user immutable (1:1). Lock & saldo tetap diambil ulang di dalam tx.
	own, err := s.wallets.GetByUserID(ctx, in.UserID)
	if errors.Is(err, domain.ErrWalletNotFound) {
		return CheckoutResult{}, fmt.Errorf("%w: user_id=%s", ErrWalletMissing, in.UserID)
	}
	if err != nil {
		return CheckoutResult{}, err
	}

	var res CheckoutResult
	err = s.tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		p, err := r.Payments.LockByID(ctx, in.PaymentID)
		if errors.Is(err, domain.ErrNotFound) {
			return ErrPaymentNotFound
		}
		if err != nil {
			return err
		}
		// Lapis 2: sebelum cek akun/saldo — retry operasi yang sudah sukses selalu mendapat hasil
		// yang sama walau akun dinonaktifkan atau saldo habis sesudahnya.
		if p.PaidBy(in.UserID) {
			out, err := r.Transactions.FindByPaymentRequest(ctx, p.ID, domain.TransactionPaymentOut)
			if err != nil { // invoice paid tanpa entri ledger = inkonsistensi
				return fmt.Errorf("payment: rekonstruksi checkout %s: %w", p.ID, err)
			}
			res = checkoutResult(p, out)
			return nil
		}
		paid := p
		if err := paid.MarkPaid(in.UserID, s.now()); err != nil {
			return err // ErrPaymentAlreadyPaid (user lain / refunded) atau ErrPaymentExpired
		}

		ws, err := r.Wallets.LockByIDs(ctx, own.ID)
		if err != nil {
			return err
		}
		w := ws[0]
		if !w.OwnerActive { // Auth stateless: token sah ≤ 15 menit setelah akun dinonaktifkan
			return domain.ErrAccountInactive
		}
		m, err := r.Merchants.LockByID(ctx, p.MerchantID)
		if err != nil {
			return err
		}
		if !m.OwnerActive {
			return domain.ErrMerchantInactive
		}

		if err := w.Debit(p.Amount); err != nil {
			return err
		}
		if err := m.Credit(p.Amount); err != nil {
			return err
		}
		if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
			return err
		}
		if err := r.Merchants.UpdateBalance(ctx, m.ID, m.Balance); err != nil {
			return err
		}
		ref := domain.EntryRef{ReferenceID: new(in.ReferenceID), PaymentRequestID: new(p.ID)}
		out, err := domain.NewWalletEntry(w, domain.TransactionPaymentOut, p.Amount, ref)
		if err != nil {
			return err
		}
		inEntry, err := domain.NewMerchantEntry(m, domain.TransactionPaymentIn, p.Amount, ref)
		if err != nil {
			return err
		}
		for _, e := range []domain.Transaction{out, inEntry} {
			if err := r.Transactions.Insert(ctx, e); err != nil {
				return err
			}
		}
		if err := r.Payments.UpdateStatus(ctx, paid); err != nil {
			return err
		}
		// Outbox: event masuk di tx yang sama — commit bersama pembayaran, rollback bersamanya.
		// Target = callback invoice (default merchant atau override saat create).
		event, err := domain.NewWebhookLog(m.ID, new(p.ID), domain.WebhookPaymentSucceeded, p.CallbackURL,
			paymentSucceededData(paid, in.ReferenceID), s.now())
		if err != nil {
			return err
		}
		if err := r.Webhooks.Enqueue(ctx, event); err != nil {
			return err
		}
		res = checkoutResult(paid, out)
		res.newPayment = true
		return nil
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	if res.newPayment && s.notifier != nil {
		s.notifier.Notify() // non-blocking; bukan I/O yang bisa gagal setelah COMMIT
	}
	return res, nil
}

// checkoutResult disusun dari invoice + entri payment_out — sumber yang sama untuk pembayaran
// baru maupun rekonstruksi, sehingga respons keduanya identik.
func checkoutResult(p domain.PaymentRequest, out domain.Transaction) CheckoutResult {
	res := CheckoutResult{Payment: p, BalanceAfter: out.BalanceAfter}
	if out.ReferenceID != nil {
		res.ReferenceID = *out.ReferenceID
	}
	if out.WalletID != nil {
		res.WalletID = *out.WalletID
	}
	return res
}
