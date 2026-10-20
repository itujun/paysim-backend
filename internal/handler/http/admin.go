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
)

type AdminService interface {
	ListAccounts(ctx context.Context, in admin.AccountsInput) (admin.AccountsResult, error)
	SetActive(ctx context.Context, userID uuid.UUID, active bool) (domain.User, error)
}

type AdminHandler struct {
	svc AdminService
	log *zap.Logger
}

func NewAdminHandler(svc AdminService, log *zap.Logger) *AdminHandler {
	return &AdminHandler{svc: svc, log: log}
}

type accountResponse struct {
	ID        uuid.UUID   `json:"id"`
	Email     string      `json:"email"`
	Role      domain.Role `json:"role"`
	IsActive  bool        `json:"is_active"`
	CreatedAt time.Time   `json:"created_at"`
	Wallet    *struct {
		ID      uuid.UUID    `json:"id"`
		Balance domain.Money `json:"balance"`
	} `json:"wallet"`
	Merchant *struct {
		ID           uuid.UUID    `json:"id"`
		BusinessName string       `json:"business_name"`
		Balance      domain.Money `json:"balance"`
	} `json:"merchant"`
}

func toAccountResponse(a domain.Account) accountResponse {
	r := accountResponse{ID: a.ID, Email: a.Email, Role: a.Role, IsActive: a.IsActive, CreatedAt: a.CreatedAt.UTC()}
	if a.Wallet != nil {
		r.Wallet = &struct {
			ID      uuid.UUID    `json:"id"`
			Balance domain.Money `json:"balance"`
		}{a.Wallet.ID, a.Wallet.Balance}
	}
	if a.Merchant != nil {
		r.Merchant = &struct {
			ID           uuid.UUID    `json:"id"`
			BusinessName string       `json:"business_name"`
			Balance      domain.Money `json:"balance"`
		}{a.Merchant.ID, a.Merchant.BusinessName, a.Merchant.Balance}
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

func listMeta(next string) cursorMeta {
	if next == "" {
		return cursorMeta{}
	}
	return cursorMeta{NextCursor: &next}
}

// ListAccounts godoc: GET /api/admin/users?role=&q=&limit=&cursor= — semua akun (US5.5).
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

type setStatusRequest struct {
	IsActive *bool `json:"is_active"` // wajib (pointer: false ≠ tidak dikirim)
}

// SetUserStatus godoc: PATCH /api/admin/users/:id/status { is_active } — (de)aktivasi akun user /
// merchant (US5.5). Menonaktifkan mencabut semua sesi akun tersebut.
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
	response.Data(c, http.StatusOK, gin.H{"id": u.ID, "email": u.Email, "role": u.Role, "is_active": u.IsActive})
}

func writeAdminError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, admin.ErrUserNotFound):
		response.Error(c, http.StatusNotFound, response.CodeUserNotFound, "User tidak ditemukan")
	case errors.Is(err, domain.ErrAdminAccountProtected):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeAdminAccountProtected, "Akun admin tidak bisa diubah lewat panel")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
