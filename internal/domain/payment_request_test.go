package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var payNow = time.Date(2026, 10, 19, 10, 0, 0, 123_456_789, time.UTC)

func validPaymentParams() NewPaymentRequestParams {
	return NewPaymentRequestParams{
		MerchantID:  uuid.Must(uuid.NewV7()),
		Amount:      150_000_50,
		Description: "Order #42",
		CallbackURL: "https://toko.test/webhook",
	}
}

func newPending(t *testing.T) PaymentRequest {
	t.Helper()
	p, err := NewPaymentRequest(validPaymentParams(), payNow)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewPaymentRequest(t *testing.T) {
	in := validPaymentParams()
	p, err := NewPaymentRequest(in, payNow)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID.Version() != 7 || p.MerchantID != in.MerchantID || p.Amount != in.Amount ||
		p.CallbackURL != in.CallbackURL || p.Status != PaymentPending {
		t.Errorf("field tidak sesuai: %+v", p)
	}
	if p.Description == nil || *p.Description != "Order #42" {
		t.Errorf("Description = %v", p.Description)
	}
	if p.PaidAt != nil || p.PaidByUserID != nil {
		t.Errorf("invoice baru sudah terisi pembayar: %+v", p)
	}
	// Presisi TIMESTAMPTZ: nilai di response create = nilai tersimpan.
	created := payNow.Truncate(time.Microsecond)
	if !p.CreatedAt.Equal(created) || !p.UpdatedAt.Equal(created) {
		t.Errorf("CreatedAt = %v; want %v", p.CreatedAt, created)
	}
	if want := created.Add(DefaultPaymentTTL); !p.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v; want default 24 jam %v", p.ExpiresAt, want)
	}

	t.Run("tanpa deskripsi → nil", func(t *testing.T) {
		in := validPaymentParams()
		in.Description = ""
		p, err := NewPaymentRequest(in, payNow)
		if err != nil || p.Description != nil {
			t.Fatalf("Description = %v, err = %v", p.Description, err)
		}
	})

	t.Run("TTL batas inklusif", func(t *testing.T) {
		for _, ttl := range []time.Duration{MinPaymentTTL, MaxPaymentTTL} {
			in := validPaymentParams()
			in.TTL = ttl
			p, err := NewPaymentRequest(in, payNow)
			if err != nil {
				t.Fatalf("TTL %v: %v", ttl, err)
			}
			if got := p.ExpiresAt.Sub(p.CreatedAt); got != ttl {
				t.Errorf("TTL %v: ExpiresAt-CreatedAt = %v", ttl, got)
			}
		}
	})

	t.Run("deskripsi tepat 255 rune multi-byte", func(t *testing.T) {
		in := validPaymentParams()
		in.Description = strings.Repeat("é", MaxPaymentDescriptionLen)
		if _, err := NewPaymentRequest(in, payNow); err != nil {
			t.Fatal(err)
		}
	})

	invalid := []struct {
		name string
		mod  func(*NewPaymentRequestParams)
		want error
	}{
		{"amount nol", func(p *NewPaymentRequestParams) { p.Amount = 0 }, ErrInvalidAmount},
		{"amount negatif", func(p *NewPaymentRequestParams) { p.Amount = -1 }, ErrInvalidAmount},
		{"TTL < 5 menit", func(p *NewPaymentRequestParams) { p.TTL = MinPaymentTTL - time.Second }, ErrPaymentTTLOutOfRange},
		{"TTL > 7 hari", func(p *NewPaymentRequestParams) { p.TTL = MaxPaymentTTL + time.Second }, ErrPaymentTTLOutOfRange},
		{"TTL negatif", func(p *NewPaymentRequestParams) { p.TTL = -time.Hour }, ErrPaymentTTLOutOfRange},
		{"deskripsi 256 rune", func(p *NewPaymentRequestParams) {
			p.Description = strings.Repeat("a", MaxPaymentDescriptionLen+1)
		}, ErrPaymentDescriptionTooLong},
		{"tanpa merchant", func(p *NewPaymentRequestParams) { p.MerchantID = uuid.Nil }, errPaymentRequestMissingField},
		{"tanpa callback", func(p *NewPaymentRequestParams) { p.CallbackURL = "" }, errPaymentRequestMissingField},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			in := validPaymentParams()
			tc.mod(&in)
			if _, err := NewPaymentRequest(in, payNow); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestPaymentRequest_IsExpired(t *testing.T) {
	p := newPending(t)
	cases := []struct {
		name   string
		status PaymentStatus
		at     time.Time
		want   bool
	}{
		{"pending sebelum batas", PaymentPending, p.ExpiresAt.Add(-time.Microsecond), false},
		{"pending tepat di batas (eksklusif)", PaymentPending, p.ExpiresAt, true},
		{"pending lewat batas (scanner belum jalan)", PaymentPending, p.ExpiresAt.Add(time.Hour), true},
		{"expired", PaymentExpired, p.CreatedAt, true},
		{"paid lewat batas", PaymentPaid, p.ExpiresAt.Add(time.Hour), false},
		{"refunded lewat batas", PaymentRefunded, p.ExpiresAt.Add(time.Hour), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := p
			q.Status = tc.status
			if got := q.IsExpired(tc.at); got != tc.want {
				t.Fatalf("IsExpired = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestPaymentRequest_MarkPaid(t *testing.T) {
	user := uuid.Must(uuid.NewV7())

	t.Run("pending → paid", func(t *testing.T) {
		p := newPending(t)
		at := p.CreatedAt.Add(time.Minute + 999)
		if err := p.MarkPaid(user, at); err != nil {
			t.Fatal(err)
		}
		want := at.Truncate(time.Microsecond)
		if p.Status != PaymentPaid || p.PaidByUserID == nil || *p.PaidByUserID != user ||
			p.PaidAt == nil || !p.PaidAt.Equal(want) || !p.UpdatedAt.Equal(want) {
			t.Fatalf("hasil MarkPaid salah: %+v", p)
		}
		if !p.PaidBy(user) || p.PaidBy(uuid.Must(uuid.NewV7())) {
			t.Error("PaidBy harus benar hanya untuk pembayar")
		}
	})

	cases := []struct {
		name   string
		status PaymentStatus
		at     func(PaymentRequest) time.Time
		user   uuid.UUID
		want   error
	}{
		{"sudah paid", PaymentPaid, func(p PaymentRequest) time.Time { return p.CreatedAt }, user, ErrPaymentAlreadyPaid},
		{"sudah refunded", PaymentRefunded, func(p PaymentRequest) time.Time { return p.CreatedAt }, user, ErrPaymentAlreadyPaid},
		{"expired", PaymentExpired, func(p PaymentRequest) time.Time { return p.CreatedAt }, user, ErrPaymentExpired},
		{"pending tepat di batas", PaymentPending, func(p PaymentRequest) time.Time { return p.ExpiresAt }, user, ErrPaymentExpired},
		{"paid dan lewat batas → sudah dibayar, bukan expired", PaymentPaid,
			func(p PaymentRequest) time.Time { return p.ExpiresAt.Add(time.Hour) }, user, ErrPaymentAlreadyPaid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPending(t)
			p.Status = tc.status
			before := p
			if err := p.MarkPaid(tc.user, tc.at(p)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
			if p.Status != before.Status || p.PaidAt != nil || p.PaidByUserID != nil || !p.UpdatedAt.Equal(before.UpdatedAt) {
				t.Errorf("MarkPaid gagal tetapi mengubah entitas: %+v", p)
			}
		})
	}

	t.Run("pembayar kosong", func(t *testing.T) {
		p := newPending(t)
		if err := p.MarkPaid(uuid.Nil, p.CreatedAt); err == nil || p.Status != PaymentPending {
			t.Fatalf("err = %v, status = %s", err, p.Status)
		}
	})

	t.Run("PaidBy false untuk status selain paid", func(t *testing.T) {
		p := newPending(t)
		p.PaidByUserID = new(user)
		for _, s := range []PaymentStatus{PaymentPending, PaymentExpired, PaymentRefunded} {
			p.Status = s
			if p.PaidBy(user) {
				t.Errorf("PaidBy true untuk status %s", s)
			}
		}
	})
}

func TestPaymentRequest_Expire(t *testing.T) {
	cases := []struct {
		name        string
		status      PaymentStatus
		offset      time.Duration // relatif ExpiresAt
		wantChanged bool
		wantStatus  PaymentStatus
	}{
		{"pending lewat batas", PaymentPending, time.Second, true, PaymentExpired},
		{"pending tepat di batas", PaymentPending, 0, true, PaymentExpired},
		{"pending belum lewat", PaymentPending, -time.Microsecond, false, PaymentPending},
		{"paid tidak di-expire", PaymentPaid, time.Hour, false, PaymentPaid},
		{"sudah expired (idempoten)", PaymentExpired, time.Hour, false, PaymentExpired},
		{"refunded tidak di-expire", PaymentRefunded, time.Hour, false, PaymentRefunded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPending(t)
			p.Status = tc.status
			at := p.ExpiresAt.Add(tc.offset)
			if got := p.Expire(at); got != tc.wantChanged || p.Status != tc.wantStatus {
				t.Fatalf("changed = %v, status = %s; want %v, %s", got, p.Status, tc.wantChanged, tc.wantStatus)
			}
			if tc.wantChanged && !p.UpdatedAt.Equal(at.Truncate(time.Microsecond)) {
				t.Errorf("UpdatedAt = %v", p.UpdatedAt)
			}
		})
	}
}

func TestPaymentRequest_MarkRefunded(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	p := newPending(t)
	if err := p.MarkPaid(user, p.CreatedAt); err != nil {
		t.Fatal(err)
	}
	paidAt := *p.PaidAt
	if err := p.MarkRefunded(p.CreatedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p.Status != PaymentRefunded || p.PaidAt == nil || !p.PaidAt.Equal(paidAt) || *p.PaidByUserID != user {
		t.Fatalf("refund harus mempertahankan pembayar & waktu bayar: %+v", p)
	}
	// Refund penuh hanya sekali; invoice yang belum dibayar tidak bisa di-refund.
	q := p
	if err := q.MarkRefunded(payNow); !errors.Is(err, ErrPaymentAlreadyRefunded) || q.Status != PaymentRefunded {
		t.Errorf("refund kedua: err = %v", err)
	}
	for _, s := range []PaymentStatus{PaymentPending, PaymentExpired} {
		q := p
		q.Status = s
		if err := q.MarkRefunded(payNow); !errors.Is(err, ErrPaymentNotRefundable) || q.Status != s {
			t.Errorf("status %s: err = %v, status jadi %s", s, err, q.Status)
		}
	}
}
