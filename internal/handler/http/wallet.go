package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

// WalletService adalah kontrak usecase wallet yang dibutuhkan handler.
type WalletService interface {
	GetBalance(ctx context.Context, userID uuid.UUID) (domain.Wallet, error)
}

type WalletHandler struct {
	svc WalletService
}

func NewWalletHandler(svc WalletService) *WalletHandler {
	return &WalletHandler{svc: svc}
}

// currencyIDR: PaySim hanya satu mata uang (PRD: multi-currency di luar cakupan). Tetap
// dikirim agar client tidak meng-hardcode dan kontrak API siap bila kelak bertambah.
const currencyIDR = "IDR"

type balanceResponse struct {
	WalletID  uuid.UUID    `json:"wallet_id"`
	Balance   domain.Money `json:"balance"` // string desimal, lihat Money.MarshalJSON
	Currency  string       `json:"currency"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// Balance godoc: GET /api/wallet/balance — saldo wallet milik pemilik access token.
// Identitas hanya dari token (tanpa ID di path/query) sehingga tidak ada celah IDOR.
func (h *WalletHandler) Balance(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("WalletHandler.Balance dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	w, err := h.svc.GetBalance(c.Request.Context(), p.UserID)
	if err != nil {
		writeWalletError(c, err)
		return
	}
	// Data finansial: jangan disimpan cache browser/proxy (saldo basi / bocor di perangkat bersama).
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, balanceResponse{
		WalletID:  w.ID,
		Balance:   w.Balance,
		Currency:  currencyIDR,
		UpdatedAt: w.UpdatedAt.UTC(),
	})
}

// writeWalletError: termasuk wallet.ErrWalletMissing → 500 (dicatat ERROR lewat c.Error),
// detail tidak dibocorkan ke client.
func writeWalletError(c *gin.Context, err error) {
	if response.ContextError(c, err) {
		return
	}
	_ = c.Error(err)
	response.InternalError(c)
}
