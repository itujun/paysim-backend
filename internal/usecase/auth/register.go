package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/webhooksecret"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// apiKeyPrefix menandai API key sandbox PaySim — mudah dikenali bila bocor di log/repo.
const apiKeyPrefix = "psk_sb_"

type RegisterUserInput struct {
	Email    string
	Password string
}

type RegisterMerchantInput struct {
	Email        string
	Password     string
	BusinessName string
	CallbackURL  string
}

type RegisterMerchantResult struct {
	User     *domain.User
	Merchant *domain.Merchant
	APIKey   string // plaintext — hanya ada di response register, tidak pernah disimpan
	// WebhookSecret plaintext — hanya di response register; tersimpan terenkripsi (bisa di-rotate).
	WebhookSecret string
}

// RegisterUser membuat akun end-user beserta wallet bersaldo 0 (atomik di repository).
func (s *Service) RegisterUser(ctx context.Context, in RegisterUserInput) (*domain.User, error) {
	email := domain.NormalizeEmail(in.Email)
	if err := firstError(validateEmail(email), validatePassword(in.Password)); err != nil {
		return nil, err
	}

	hash, err := s.hasher.Hash(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	u := &domain.User{Email: email, PasswordHash: hash, Role: domain.RoleUser}
	if err := s.users.CreateWithWallet(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

// RegisterMerchant membuat akun merchant + profil bisnis + API key.
// Yang disimpan hanya hash API key; plaintext dikembalikan sekali ke pemanggil.
func (s *Service) RegisterMerchant(ctx context.Context, in RegisterMerchantInput) (*RegisterMerchantResult, error) {
	email := domain.NormalizeEmail(in.Email)
	name := strings.TrimSpace(in.BusinessName)
	callback := strings.TrimSpace(in.CallbackURL)
	if err := firstError(
		validateEmail(email),
		validatePassword(in.Password),
		validateBusinessName(name),
		s.validateCallbackURL(callback),
	); err != nil {
		return nil, err
	}

	hash, err := s.hasher.Hash(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	apiKey := randtoken.New(apiKeyPrefix)
	secret, enc, err := webhooksecret.New(s.secrets)
	if err != nil {
		return nil, err
	}
	u := &domain.User{Email: email, PasswordHash: hash, Role: domain.RoleMerchant}
	m := &domain.Merchant{BusinessName: name, APIKeyHash: randtoken.Hash(apiKey), CallbackURL: callback, WebhookSecretEnc: enc}
	if err := s.users.CreateWithMerchant(ctx, u, m); err != nil {
		return nil, err
	}
	return &RegisterMerchantResult{User: u, Merchant: m, APIKey: apiKey, WebhookSecret: secret}, nil
}

// RegisterAdmin membuat akun admin (dipanggil CLI cmd/admin, tidak ada route HTTP). Aturan
// email & password sama dengan register biasa; password di-hash Argon2id.
func (s *Service) RegisterAdmin(ctx context.Context, email, password string) (*domain.User, error) {
	if s.admins == nil {
		return nil, errors.New("auth: AccountRepository tidak dipasang")
	}
	email = domain.NormalizeEmail(email)
	if err := firstError(validateEmail(email), validatePassword(password)); err != nil {
		return nil, err
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return nil, err
	}
	u := &domain.User{Email: email, PasswordHash: hash, Role: domain.RoleAdmin}
	if err := s.admins.CreateAdmin(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}
