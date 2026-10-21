package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/usecase/admin"
	"github.com/itujun/paysim-backend/internal/usecase/refund"
)

type AdminService interface {
	ListAccounts(ctx context.Context, in admin.AccountsInput) (admin.AccountsResult, error)
	SetActive(ctx context.Context, userID uuid.UUID, active bool) (domain.User, error)
	ListTransactions(ctx context.Context, in admin.TransactionsInput) (admin.TransactionsResult, error)
	ListWebhooks(ctx context.Context, in admin.WebhooksInput) (admin.WebhooksResult, error)
	RetryWebhook(ctx context.Context, id uuid.UUID) (domain.WebhookLog, error)
	ListRefunds(ctx context.Context, merchantID *uuid.UUID, in refund.QueryInput) (refund.ListResult, error)
}

type AdminHandler struct {
	svc AdminService
	log *zap.Logger
}

func NewAdminHandler(svc AdminService, log *zap.Logger) *AdminHandler {
	return &AdminHandler{svc: svc, log: log}
}

type accountResponse struct {
	ID        uuid.UUID                `json:"id"`
	Email     string                   `json:"email"`
	Role      domain.Role              `json:"role"`
	IsActive  bool                     `json:"is_active"`
	CreatedAt time.Time                `json:"created_at"`
	Wallet    *accountWalletResponse   `json:"wallet"`   // role user; selain itu null
	Merchant  *accountMerchantResponse `json:"merchant"` // role merchant; selain itu null
}

type accountWalletResponse struct {
	ID      uuid.UUID    `json:"id"`
	Balance domain.Money `json:"balance"`
}

type accountMerchantResponse struct {
	ID           uuid.UUID    `json:"id"`
	BusinessName string       `json:"business_name"`
	Balance      domain.Money `json:"balance"`
}

func toAccountResponse(a domain.Account) accountResponse {
	r := accountResponse{ID: a.ID, Email: a.Email, Role: a.Role, IsActive: a.IsActive, CreatedAt: a.CreatedAt.UTC()}
	if a.Wallet != nil {
		r.Wallet = &accountWalletResponse{ID: a.Wallet.ID, Balance: a.Wallet.Balance}
	}
	if a.Merchant != nil {
		r.Merchant = &accountMerchantResponse{ID: a.Merchant.ID, BusinessName: a.Merchant.BusinessName, Balance: a.Merchant.Balance}
	}
	return r
}

// parseLimit: query `limit` → *int (bukan angka → 400 lewat ok=false).
func parseLimit(c *gin.Context) (*int, bool) {
	v, ok := c.GetQuery("limit")
	if !ok {
		return nil, true
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "limit: harus bilangan bulat")
		return nil, false
	}
	return &n, true
}

// parseTimeRange: query `from` & `to` → RFC3339 wajib dengan offset (zona ditentukan klien).
func parseTimeRange(c *gin.Context, from, to **time.Time) bool {
	for _, q := range []struct {
		name string
		dst  **time.Time
	}{{"from", from}, {"to", to}} {
		if v, ok := c.GetQuery(q.name); ok {
			ts, err := time.Parse(time.RFC3339, v)
			if err != nil {
				response.Error(c, http.StatusBadRequest, response.CodeValidation,
					q.name+": harus RFC3339 dengan zona waktu, mis. 2026-10-01T00:00:00+07:00")
				return false
			}
			*q.dst = &ts
		}
	}
	return true
}

func queryTypes(c *gin.Context) []domain.TransactionType {
	var out []domain.TransactionType
	for _, t := range c.QueryArray("type") {
		out = append(out, domain.TransactionType(t))
	}
	return out
}

func listMeta(next string) cursorMeta {
	if next == "" {
		return cursorMeta{}
	}
	return cursorMeta{NextCursor: &next}
}

// ListAccounts godoc: GET /api/admin/users?role=&q=&limit=&cursor= — semua akun (US5.5).
//
//	@Summary	Daftar akun
//	@Tags		Admin
//	@Produce	json
//	@Security	BearerAuth
//	@Param		role	query		string	false	"Filter role"	Enums(user, merchant, admin)
//	@Param		q		query		string	false	"Potongan email"
//	@Param		limit	query		int		false	"1–100, default 20"
//	@Param		cursor	query		string	false	"next_cursor halaman sebelumnya (opaque)"
//	@Success	200		{object}	response.DataEnvelope{data=[]accountResponse,meta=cursorMeta}
//	@Failure	400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure	401		{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure	403		{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure	500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router		/admin/users [get]
func (h *AdminHandler) ListAccounts(c *gin.Context) {
	limit, ok := parseLimit(c)
	if !ok {
		return
	}
	res, err := h.svc.ListAccounts(c.Request.Context(), admin.AccountsInput{
		Role: c.Query("role"), Query: c.Query("q"), Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		writeAdminError(c, err)
		return
	}
	items := make([]accountResponse, len(res.Items))
	for i, a := range res.Items {
		items[i] = toAccountResponse(a)
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, listMeta(res.NextCursor))
}

type userStatusResponse struct {
	ID       uuid.UUID   `json:"id"`
	Email    string      `json:"email"`
	Role     domain.Role `json:"role"`
	IsActive bool        `json:"is_active"`
}

type setStatusRequest struct {
	IsActive *bool `json:"is_active"` // wajib (pointer: false ≠ tidak dikirim)
}

// SetUserStatus godoc: PATCH /api/admin/users/:id/status { is_active } — (de)aktivasi akun user /
// merchant (US5.5). Menonaktifkan mencabut semua sesi akun tersebut.
//
//	@Summary		Aktifkan / nonaktifkan akun
//	@Description	Menonaktifkan mencabut semua sesi akun. Akun admin dilindungi.
//	@Tags			Admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string				true	"ID user (UUID)"	format(uuid)
//	@Param			body	body		setStatusRequest	true	"Status baru"
//	@Success		200		{object}	response.DataEnvelope{data=userStatusResponse}
//	@Failure		400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401		{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403		{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure		404		{object}	response.ErrorEnvelope	"USER_NOT_FOUND"
//	@Failure		422		{object}	response.ErrorEnvelope	"ADMIN_ACCOUNT_PROTECTED"
//	@Failure		429		{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429		{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/admin/users/{id}/status [patch]
func (h *AdminHandler) SetUserStatus(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("AdminHandler.SetUserStatus dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "id: harus UUID")
		return
	}
	var req setStatusRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.IsActive == nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "is_active: wajib diisi (true/false)")
		return
	}
	u, err := h.svc.SetActive(c.Request.Context(), id, *req.IsActive)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	// Jejak audit: siapa mengubah status akun siapa.
	h.log.Info("admin mengubah status akun",
		zap.String("admin_id", p.UserID.String()), zap.String("target_id", u.ID.String()), zap.Bool("is_active", u.IsActive))
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, userStatusResponse{ID: u.ID, Email: u.Email, Role: u.Role, IsActive: u.IsActive})
}

func writeAdminError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, admin.ErrUserNotFound):
		response.Error(c, http.StatusNotFound, response.CodeUserNotFound, "User tidak ditemukan")
	case errors.Is(err, admin.ErrWebhookNotFound):
		response.Error(c, http.StatusNotFound, response.CodeWebhookNotFound, "Webhook tidak ditemukan")
	case errors.Is(err, domain.ErrWebhookNotRetryable):
		response.Error(c, http.StatusConflict, response.CodeWebhookNotRetryable, "Hanya webhook berstatus failed yang bisa dikirim ulang")
	case errors.Is(err, domain.ErrAdminAccountProtected):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeAdminAccountProtected, "Akun admin tidak bisa diubah lewat panel")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}

// queryUUID: query opsional berformat UUID (salah → 400).
func queryUUID(c *gin.Context, name string) (*uuid.UUID, bool) {
	v, ok := c.GetQuery(name)
	if !ok || v == "" {
		return nil, true
	}
	id, err := uuid.Parse(v)
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, name+": harus UUID")
		return nil, false
	}
	return &id, true
}

type ledgerOwner struct {
	Kind  string    `json:"kind"` // wallet | merchant
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
}

type adminTransactionResponse struct {
	ID               uuid.UUID              `json:"id"`
	Type             domain.TransactionType `json:"type"`
	Direction        domain.Direction       `json:"direction"`
	Amount           domain.Money           `json:"amount"`
	BalanceAfter     domain.Money           `json:"balance_after"`
	ReferenceID      *uuid.UUID             `json:"reference_id"`
	PaymentRequestID *uuid.UUID             `json:"payment_id"`
	Owner            ledgerOwner            `json:"owner"`
	CreatedAt        time.Time              `json:"created_at"`
}

// ListTransactions godoc: GET /api/admin/transactions?type=&wallet_id=&merchant_id=&from=&to=&limit=&cursor=
// — seluruh ledger, terbaru dulu (US5.1).
//
//	@Summary		Seluruh ledger
//	@Description	`wallet_id` dan `merchant_id` tidak boleh sekaligus.
//	@Tags			Admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			type		query		[]string	false	"Tipe ledger (boleh berulang = OR)"	collectionFormat(multi)	Enums(topup, topup_simulated, transfer_in, transfer_out, payment_out, payment_in, refund_in, refund_out)
//	@Param			wallet_id	query		string		false	"Filter wallet (UUID)"				format(uuid)
//	@Param			merchant_id	query		string		false	"Filter merchant (UUID)"			format(uuid)
//	@Param			from		query		string		false	"RFC3339 dengan offset, inklusif"	format(date-time)
//	@Param			to			query		string		false	"RFC3339 dengan offset, eksklusif"	format(date-time)
//	@Param			limit		query		int			false	"1–100, default 20"
//	@Param			cursor		query		string		false	"next_cursor halaman sebelumnya (opaque)"
//	@Success		200			{object}	response.DataEnvelope{data=[]adminTransactionResponse,meta=cursorMeta}
//	@Failure		400			{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401			{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403			{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure		500			{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/admin/transactions [get]
func (h *AdminHandler) ListTransactions(c *gin.Context) {
	in := admin.TransactionsInput{Types: queryTypes(c), Cursor: c.Query("cursor")}
	var ok bool
	if in.Limit, ok = parseLimit(c); !ok || !parseTimeRange(c, &in.From, &in.To) {
		return
	}
	if in.WalletID, ok = queryUUID(c, "wallet_id"); !ok {
		return
	}
	if in.MerchantID, ok = queryUUID(c, "merchant_id"); !ok {
		return
	}
	res, err := h.svc.ListTransactions(c.Request.Context(), in)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	items := make([]adminTransactionResponse, len(res.Items))
	for i, t := range res.Items {
		owner := ledgerOwner{Kind: "wallet", Email: t.OwnerEmail}
		if t.WalletID != nil {
			owner.ID = *t.WalletID
		} else if t.MerchantID != nil {
			owner.Kind, owner.ID = "merchant", *t.MerchantID
		}
		items[i] = adminTransactionResponse{
			ID: t.ID, Type: t.Type, Direction: t.Type.Direction(), Amount: t.Amount, BalanceAfter: t.BalanceAfter,
			ReferenceID: t.ReferenceID, PaymentRequestID: t.PaymentRequestID, Owner: owner, CreatedAt: t.CreatedAt.UTC(),
		}
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, listMeta(res.NextCursor))
}

type adminWebhookResponse struct {
	ID                 uuid.UUID               `json:"id"`
	MerchantID         uuid.UUID               `json:"merchant_id"`
	MerchantName       string                  `json:"merchant_name,omitempty"`
	PaymentID          *uuid.UUID              `json:"payment_id"`
	EventType          domain.WebhookEventType `json:"event_type"`
	TargetURL          string                  `json:"target_url"`
	Status             domain.WebhookStatus    `json:"status"`
	AttemptCount       int                     `json:"attempt_count"`
	NextRetryAt        *time.Time              `json:"next_retry_at"`
	LastAttemptedAt    *time.Time              `json:"last_attempted_at"`
	ResponseStatusCode *int                    `json:"response_status_code"`
	LastError          *string                 `json:"last_error"`
	DeliveredAt        *time.Time              `json:"delivered_at"`
	CreatedAt          time.Time               `json:"created_at"`
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

func toAdminWebhookResponse(w domain.WebhookLog, merchantName string) adminWebhookResponse {
	return adminWebhookResponse{
		ID: w.ID, MerchantID: w.MerchantID, MerchantName: merchantName, PaymentID: w.PaymentRequestID,
		EventType: w.EventType, TargetURL: w.TargetURL, Status: w.Status, AttemptCount: w.AttemptCount,
		NextRetryAt: utcPtr(w.NextRetryAt), LastAttemptedAt: utcPtr(w.LastAttemptedAt),
		ResponseStatusCode: w.ResponseStatusCode, LastError: w.LastError, DeliveredAt: utcPtr(w.DeliveredAt),
		CreatedAt: w.CreatedAt.UTC(),
	}
}

// ListWebhooks godoc: GET /api/admin/webhooks?status=&merchant_id=&limit=&cursor= — status
// pengiriman webhook semua merchant (US5.2). Payload tidak disertakan.
//
//	@Summary		Status pengiriman webhook
//	@Description	Payload tidak disertakan.
//	@Tags			Admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			status		query		string	false	"Filter status"				Enums(pending, retrying, delivered, failed)
//	@Param			merchant_id	query		string	false	"Filter merchant (UUID)"	format(uuid)
//	@Param			limit		query		int		false	"1–100, default 20"
//	@Param			cursor		query		string	false	"next_cursor halaman sebelumnya (opaque)"
//	@Success		200			{object}	response.DataEnvelope{data=[]adminWebhookResponse,meta=cursorMeta}
//	@Failure		400			{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401			{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403			{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure		500			{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/admin/webhooks [get]
func (h *AdminHandler) ListWebhooks(c *gin.Context) {
	in := admin.WebhooksInput{Status: c.Query("status"), Cursor: c.Query("cursor")}
	var ok bool
	if in.Limit, ok = parseLimit(c); !ok {
		return
	}
	if in.MerchantID, ok = queryUUID(c, "merchant_id"); !ok {
		return
	}
	res, err := h.svc.ListWebhooks(c.Request.Context(), in)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	items := make([]adminWebhookResponse, len(res.Items))
	for i, w := range res.Items {
		items[i] = toAdminWebhookResponse(w.WebhookLog, w.MerchantName)
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, listMeta(res.NextCursor))
}

// RetryWebhook godoc: POST /api/admin/webhooks/:id/retry — event failed dijadwalkan ulang
// sekarang (satu percobaan tambahan lewat worker). Bukan failed → 409 WEBHOOK_NOT_RETRYABLE.
//
//	@Summary		Kirim ulang webhook gagal
//	@Description	Hanya status `failed`: dijadwalkan ulang sekarang (satu percobaan tambahan lewat worker).
//	@Tags			Admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"ID webhook (UUID)"	format(uuid)
//	@Success		200	{object}	response.DataEnvelope{data=adminWebhookResponse}
//	@Failure		400	{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401	{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403	{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure		409	{object}	response.ErrorEnvelope	"WEBHOOK_NOT_RETRYABLE"
//	@Failure		429	{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429	{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/admin/webhooks/{id}/retry [post]
func (h *AdminHandler) RetryWebhook(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("AdminHandler.RetryWebhook dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "id: harus UUID")
		return
	}
	w, err := h.svc.RetryWebhook(c.Request.Context(), id)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	h.log.Info("admin mengirim ulang webhook",
		zap.String("admin_id", p.UserID.String()), zap.String("webhook_id", w.ID.String()), zap.Int("attempt_count", w.AttemptCount))
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, toAdminWebhookResponse(w, ""))
}

// ListRefunds godoc: GET /api/admin/refunds?status=&merchant_id=&limit=&cursor= — semua refund
// (termasuk gagal) lintas merchant.
//
//	@Summary	Seluruh refund lintas merchant
//	@Tags		Admin
//	@Produce	json
//	@Security	BearerAuth
//	@Param		status		query		string	false	"Filter status"				Enums(succeeded, failed)
//	@Param		merchant_id	query		string	false	"Filter merchant (UUID)"	format(uuid)
//	@Param		limit		query		int		false	"1–100, default 20"
//	@Param		cursor		query		string	false	"next_cursor halaman sebelumnya (opaque)"
//	@Success	200			{object}	response.DataEnvelope{data=[]refundListItemResponse,meta=cursorMeta}
//	@Failure	400			{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure	401			{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure	403			{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure	500			{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router		/admin/refunds [get]
func (h *AdminHandler) ListRefunds(c *gin.Context) {
	limit, ok := parseLimit(c)
	if !ok {
		return
	}
	merchantID, ok := queryUUID(c, "merchant_id")
	if !ok {
		return
	}
	res, err := h.svc.ListRefunds(c.Request.Context(), merchantID, refund.QueryInput{
		Status: c.Query("status"), Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		writeAdminError(c, err)
		return
	}
	writeRefundList(c, res)
}
