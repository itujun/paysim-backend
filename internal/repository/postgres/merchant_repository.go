package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// MerchantRepository membaca merchant beserta status pemiliknya (JOIN users) di luar tx saldo.
type MerchantRepository struct {
	q *sqlcgen.Queries
}

var _ domain.MerchantReader = MerchantRepository{}

func NewMerchantRepository(pool *pgxpool.Pool) MerchantRepository {
	return MerchantRepository{q: sqlcgen.New(pool)}
}

func (r MerchantRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (domain.Merchant, error) {
	row, err := r.q.GetMerchantByUserID(ctx, userID)
	if err != nil {
		return domain.Merchant{}, fmt.Errorf("postgres: get merchant by user %s: %w", userID, notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

func (r MerchantRepository) GetByAPIKeyHash(ctx context.Context, hash string) (domain.Merchant, error) {
	row, err := r.q.GetMerchantByAPIKeyHash(ctx, hash)
	if err != nil {
		// Hash tidak ikut pesan error: walau bukan API key mentah, tidak perlu ada di log.
		return domain.Merchant{}, fmt.Errorf("postgres: get merchant by api key: %w", notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

func merchantWithOwner(row sqlcgen.Merchant, active bool) (domain.Merchant, error) {
	m, err := toDomainMerchant(row)
	m.OwnerActive = active
	return m, err
}

func (r MerchantRepository) GetByID(ctx context.Context, id uuid.UUID) (domain.Merchant, error) {
	row, err := r.q.GetMerchantByID(ctx, id)
	if err != nil {
		return domain.Merchant{}, fmt.Errorf("postgres: get merchant %s: %w", id, notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

// merchantTxRepo sengaja tidak diekspor: hanya dibuat TxManager dengan q yang terikat ke tx,
// sehingga lock & update saldo merchant tidak bisa dipanggil di luar transaksi.
type merchantTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.MerchantTxRepository = merchantTxRepo{}

func (r merchantTxRepo) LockByID(ctx context.Context, id uuid.UUID) (domain.Merchant, error) {
	row, err := r.q.LockMerchantByID(ctx, id)
	if err != nil {
		return domain.Merchant{}, fmt.Errorf("postgres: lock merchant %s: %w", id, notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

func (r merchantTxRepo) UpdateBalance(ctx context.Context, id uuid.UUID, newBalance domain.Money) error {
	n, err := r.q.UpdateMerchantBalance(ctx, sqlcgen.UpdateMerchantBalanceParams{ID: id, Balance: fromMoney(newBalance)})
	if err != nil {
		return fmt.Errorf("postgres: update merchant balance: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: update merchant balance %s: %w", id, domain.ErrNotFound)
	}
	return nil
}

var _ domain.MerchantSettingsRepository = MerchantRepository{}

func (r MerchantRepository) SetWebhookSecret(ctx context.Context, merchantID uuid.UUID, enc []byte) error {
	n, err := r.q.UpdateMerchantWebhookSecret(ctx, sqlcgen.UpdateMerchantWebhookSecretParams{ID: merchantID, WebhookSecretEnc: enc})
	return updatedOne("set webhook secret", merchantID, n, err)
}

func (r MerchantRepository) SetAPIKeyHash(ctx context.Context, merchantID uuid.UUID, hash string) error {
	n, err := r.q.UpdateMerchantAPIKeyHash(ctx, sqlcgen.UpdateMerchantAPIKeyHashParams{ID: merchantID, ApiKeyHash: hash})
	return updatedOne("set api key", merchantID, n, err)
}

func (r MerchantRepository) SetCallbackURL(ctx context.Context, merchantID uuid.UUID, url string) error {
	n, err := r.q.UpdateMerchantCallbackURL(ctx, sqlcgen.UpdateMerchantCallbackURLParams{ID: merchantID, CallbackUrl: url})
	return updatedOne("set callback url", merchantID, n, err)
}

// updatedOne: hasil UPDATE satu baris merchant — 0 baris = ErrNotFound.
func updatedOne(op string, merchantID uuid.UUID, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("postgres: %s: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: %s merchant %s: %w", op, merchantID, domain.ErrNotFound)
	}
	return nil
}
