// Package admin: logika panel admin — kelola akun (US5.5), transaksi (US5.1), webhook (US5.2).
package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/keyset"
)

// ErrUserNotFound → 404.
var ErrUserNotFound = errors.New("admin: user tidak ditemukan")

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
	maxSearchLen     = 254 // batas email
)

type Deps struct {
	Users    domain.UserRepository
	Accounts domain.AccountRepository
	Reader   domain.AdminReader
	Notifier Notifier         // nil = tanpa pembangun (dispatcher tetap polling)
	Now      func() time.Time // nil = time.Now
}

type Service struct {
	users    domain.UserRepository
	accounts domain.AccountRepository
	reader   domain.AdminReader
	notifier Notifier
	now      func() time.Time
}

type noopNotifier struct{}

func (noopNotifier) Notify() {}

func NewService(d Deps) *Service {
	s := &Service{users: d.Users, accounts: d.Accounts, reader: d.Reader, notifier: d.Notifier, now: d.Now}
	if s.notifier == nil {
		s.notifier = noopNotifier{}
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

type AccountsInput struct {
	Role   string // "" = semua
	Query  string // potongan email (case-insensitive)
	Limit  *int
	Cursor string
}

type AccountsResult struct {
	Items      []domain.Account
	NextCursor string
}

func (s *Service) ListAccounts(ctx context.Context, in AccountsInput) (AccountsResult, error) {
	f := domain.AccountFilter{Limit: DefaultListLimit, EmailContains: domain.NormalizeEmail(in.Query)}
	if in.Role != "" {
		r := domain.Role(in.Role)
		if !r.Valid() {
			return AccountsResult{}, domain.Invalid("role", "harus user, merchant, atau admin")
		}
		f.Role = &r
	}
	if utf8.RuneCountInString(f.EmailContains) > maxSearchLen {
		return AccountsResult{}, domain.Invalid("q", "maksimal %d karakter", maxSearchLen)
	}
	if err := applyPage(&f.Limit, &f.After, in.Limit, in.Cursor); err != nil {
		return AccountsResult{}, err
	}
	limit := f.Limit
	f.Limit++
	rows, err := s.accounts.ListAccounts(ctx, f)
	if err != nil {
		return AccountsResult{}, err
	}
	page, next := keyset.Page(rows, limit, func(a domain.Account) domain.Cursor {
		return domain.Cursor{CreatedAt: a.CreatedAt, ID: a.ID}
	})
	return AccountsResult{Items: page, NextCursor: next}, nil
}

// SetActive (de)aktivasi akun user/merchant. Menonaktifkan mencabut semua sesinya; akses dengan
// access token yang masih berlaku berakhir paling lambat 15 menit, dan semua mutasi uang sudah
// menolak akun nonaktif sejak saat itu (OwnerActive dibaca di query lock). Akun admin dilindungi.
func (s *Service) SetActive(ctx context.Context, userID uuid.UUID, active bool) (domain.User, error) {
	target, err := s.users.GetByID(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, err
	}
	if target.Role == domain.RoleAdmin { // role immutable: aman diperiksa sebelum tx
		return domain.User{}, domain.ErrAdminAccountProtected
	}
	u, err := s.accounts.SetActive(ctx, userID, active)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("admin: set active: %w", err)
	}
	return u, nil
}

// applyPage memvalidasi limit & cursor halaman (dipakai semua daftar admin).
func applyPage(limit *int, after **domain.Cursor, inLimit *int, cursor string) error {
	if inLimit != nil {
		if *inLimit < 1 || *inLimit > MaxListLimit {
			return domain.Invalid("limit", "harus antara 1 dan %d", MaxListLimit)
		}
		*limit = *inLimit
	}
	if cursor = strings.TrimSpace(cursor); cursor != "" {
		c, err := keyset.Decode(cursor)
		if err != nil {
			return err
		}
		*after = &c
	}
	return nil
}
