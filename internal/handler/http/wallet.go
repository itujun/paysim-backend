package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// WalletService adalah kontrak usecase wallet yang dibutuhkan handler.
type WalletService interface {
	GetBalance(ctx context.Context, userID uuid.UUID) (domain.Wallet, error)
	Transfer(ctx context.Context, in wallet.TransferInput) (wallet.TransferResult, error)
	CreateTopup(ctx context.Context, in wallet.TopupInput) (wallet.TopupResult, error)
	GetTopup(ctx context.Context, userID, topupID uuid.UUID) (wallet.TopupResult, error)
	SimulateTopup(ctx context.Context, in wallet.SimulateTopupInput) (wallet.TopupResult, error)
	ListTransactions(ctx context.Context, in wallet.HistoryInput) (wallet.HistoryResult, error)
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

// transferRequest hanya memeriksa BENTUK: UUID valid & amount string desimal (Money.UnmarshalJSON).
// Aturan isi (amount > 0, tujuan terisi, bukan diri sendiri) ada di usecase. Pengirim tidak ada
// di body — selalu pemilik access token.
type transferRequest struct {
	ToWalletID uuid.UUID    `json:"to_wallet_id"`
	Amount     domain.Money `json:"amount"`
}

type transferResponse struct {
	ReferenceID  uuid.UUID    `json:"reference_id"`
	FromWalletID uuid.UUID    `json:"from_wallet_id"`
	ToWalletID   uuid.UUID    `json:"to_wallet_id"`
	Amount       domain.Money `json:"amount"`
	BalanceAfter domain.Money `json:"balance_after"` // saldo pengirim; saldo penerima tidak dibocorkan
	Currency     string       `json:"currency"`
}

// Transfer godoc: POST /api/wallet/transfer — transfer saldo ke wallet user lain (by wallet ID).
// Header Idempotency-Key wajib (middleware.Idempotency); reference_id = UUIDv5 dari key itu.
func (h *WalletHandler) Transfer(c *gin.Context) {
	p, ref, ok := principalAndReference(c, "Transfer")
	if !ok {
		return
	}
	var req transferRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.Transfer(c.Request.Context(), wallet.TransferInput{
		FromUserID: p.UserID, ToWalletID: req.ToWalletID, Amount: req.Amount, ReferenceID: ref,
	})
	if err != nil {
		writeWalletError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, transferResponse{
		ReferenceID:  res.ReferenceID,
		FromWalletID: res.FromWalletID,
		ToWalletID:   res.ToWalletID,
		Amount:       res.Amount,
		BalanceAfter: res.BalanceAfter,
		Currency:     currencyIDR,
	})
}

// topupRequest: hanya nominal (string desimal). Wallet tujuan selalu milik pemilik token.
type topupRequest struct {
	Amount domain.Money `json:"amount"`
}

type topupResponse struct {
	TopupID     uuid.UUID          `json:"topup_id"`
	OrderID     string             `json:"order_id"`
	Amount      domain.Money       `json:"amount"`
	Status      domain.TopupStatus `json:"status"`
	SnapToken   string             `json:"snap_token"`   // untuk popup snap.js
	RedirectURL string             `json:"redirect_url"` // halaman pembayaran Midtrans
	ExpiresAt   time.Time          `json:"expires_at"`
	Currency    string             `json:"currency"`
}

// Topup godoc: POST /api/wallet/topup — membuat top-up via Midtrans Snap. Saldo BELUM bertambah:
// client diarahkan ke redirect_url, wallet di-credit setelah webhook Midtrans terverifikasi.
func (h *WalletHandler) Topup(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("WalletHandler.Topup dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	var req topupRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.CreateTopup(c.Request.Context(), wallet.TopupInput{UserID: p.UserID, Amount: req.Amount})
	if err != nil {
		writeWalletError(c, err)
		return
	}
	t := res.Topup
	if t.SnapToken == nil || t.RedirectURL == nil {
		_ = c.Error(errors.New("CreateTopup sukses tanpa sesi pembayaran"))
		response.InternalError(c)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, topupResponse{
		TopupID:     t.ID,
		OrderID:     t.OrderID,
		Amount:      t.Amount,
		Status:      t.Status,
		SnapToken:   *t.SnapToken,
		RedirectURL: *t.RedirectURL,
		ExpiresAt:   res.ExpiresAt.UTC(),
		Currency:    currencyIDR,
	})
}

// topupStatusResponse dipakai GET /topups/:id dan POST /topup/simulated. Sengaja tanpa
// snap_token/redirect_url: untuk memantau status, bukan mengambil ulang sesi pembayaran.
type topupStatusResponse struct {
	TopupID   uuid.UUID          `json:"topup_id"`
	Amount    domain.Money       `json:"amount"`
	Status    domain.TopupStatus `json:"status"`
	Source    domain.TopupSource `json:"source"` // "simulated" → frontend menampilkan label "Mode Simulasi"
	ExpiresAt time.Time          `json:"expires_at"`
	SettledAt *time.Time         `json:"settled_at"` // null sampai success
	Currency  string             `json:"currency"`
}

func newTopupStatusResponse(res wallet.TopupResult) topupStatusResponse {
	t := res.Topup
	var settled *time.Time
	if t.SettledAt != nil {
		settled = new(t.SettledAt.UTC())
	}
	return topupStatusResponse{
		TopupID:   t.ID,
		Amount:    t.Amount,
		Status:    t.Status,
		Source:    t.Source,
		ExpiresAt: res.ExpiresAt.UTC(),
		SettledAt: settled,
		Currency:  currencyIDR,
	}
}

// GetTopup godoc: GET /api/wallet/topups/:id — status top-up milik pemilik access token.
// Frontend mem-polling endpoint ini di halaman hasil sampai status bukan pending.
func (h *WalletHandler) GetTopup(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("WalletHandler.GetTopup dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "id: harus UUID")
		return
	}
	res, err := h.svc.GetTopup(c.Request.Context(), p.UserID, id)
	if err != nil {
		writeWalletError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, newTopupStatusResponse(res))
}

// SimulateTopup godoc: POST /api/wallet/topup/simulated — top-up instan TANPA pembayaran (jalur
// cadangan demo). Route hanya didaftarkan bila ENABLE_SIMULATED_TOPUP=true. Header
// Idempotency-Key wajib: retry dengan key sama tidak meng-credit dua kali.
func (h *WalletHandler) SimulateTopup(c *gin.Context) {
	p, ref, ok := principalAndReference(c, "SimulateTopup")
	if !ok {
		return
	}
	var req topupRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.SimulateTopup(c.Request.Context(), wallet.SimulateTopupInput{UserID: p.UserID, Amount: req.Amount, ReferenceID: ref})
	if err != nil {
		writeWalletError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, newTopupStatusResponse(res))
}

type transactionResponse struct {
	ID           uuid.UUID              `json:"id"`
	Type         domain.TransactionType `json:"type"`
	Direction    domain.Direction       `json:"direction"` // credit/debit: frontend tidak perlu memetakan tipe sendiri
	Amount       domain.Money           `json:"amount"`
	BalanceAfter domain.Money           `json:"balance_after"`
	ReferenceID  *uuid.UUID             `json:"reference_id"` // transfer: sama di kedua sisi; top-up: topup_id
	// CounterpartyWalletID: wallet lawan untuk transfer_in/out ("Transfer ke/dari …"), selain itu null.
	CounterpartyWalletID *uuid.UUID `json:"counterparty_wallet_id"`
	CreatedAt            time.Time  `json:"created_at"`
}

type cursorMeta struct {
	NextCursor *string `json:"next_cursor"` // null = halaman terakhir
}

// ListTransactions godoc: GET /api/wallet/transactions — riwayat wallet pemilik access token,
// terbaru dulu. Query: limit, cursor, type (boleh berulang), from (inklusif) & to (eksklusif)
// dalam RFC3339 dengan offset. Handler hanya mem-parse BENTUK; aturan isi di usecase.
func (h *WalletHandler) ListTransactions(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("WalletHandler.ListTransactions dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	in := wallet.HistoryInput{UserID: p.UserID, Cursor: c.Query("cursor")}
	if v, ok := c.GetQuery("limit"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			response.Error(c, http.StatusBadRequest, response.CodeValidation, "limit: harus bilangan bulat")
			return
		}
		in.Limit = &n
	}
	for _, t := range c.QueryArray("type") {
		in.Types = append(in.Types, domain.TransactionType(t))
	}
	for _, q := range []struct {
		name string
		dst  **time.Time
	}{{"from", &in.From}, {"to", &in.To}} {
		if v, ok := c.GetQuery(q.name); ok {
			ts, err := time.Parse(time.RFC3339, v)
			if err != nil {
				response.Error(c, http.StatusBadRequest, response.CodeValidation,
					q.name+": harus RFC3339 dengan zona waktu, mis. 2026-10-01T00:00:00+07:00")
				return
			}
			*q.dst = &ts
		}
	}

	res, err := h.svc.ListTransactions(c.Request.Context(), in)
	if err != nil {
		writeWalletError(c, err)
		return
	}
	items := make([]transactionResponse, len(res.Items)) // [] bukan null saat kosong
	for i, t := range res.Items {
		items[i] = transactionResponse{
			ID:                   t.ID,
			Type:                 t.Type,
			Direction:            t.Type.Direction(),
			Amount:               t.Amount,
			BalanceAfter:         t.BalanceAfter,
			ReferenceID:          t.ReferenceID,
			CounterpartyWalletID: t.CounterpartyWalletID,
			CreatedAt:            t.CreatedAt.UTC(),
		}
	}
	var meta cursorMeta
	if res.NextCursor != "" {
		meta.NextCursor = &res.NextCursor
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, meta)
}

// principalAndReference: identitas (middleware.Auth) + reference_id (middleware.Idempotency).
// Salah satunya hilang = bug wiring router → 500 + log, fail closed.
func principalAndReference(c *gin.Context, handler string) (middleware.Principal, uuid.UUID, bool) {
	p, okP := middleware.PrincipalFrom(c)
	ref, okR := middleware.IdempotencyReference(c)
	if !okP || !okR {
		_ = c.Error(fmt.Errorf("WalletHandler.%s dipasang tanpa middleware.Auth/Idempotency", handler))
		response.InternalError(c)
		return middleware.Principal{}, uuid.Nil, false
	}
	return p, ref, true
}

// writeWalletError memetakan error usecase wallet ke HTTP. wallet.ErrWalletMissing & error tak
// dikenal → 500 (dicatat ERROR lewat c.Error), detail tidak dibocorkan ke client.
func writeWalletError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, wallet.ErrTopupNotFound):
		response.Error(c, http.StatusNotFound, response.CodeTopupNotFound, "Top-up tidak ditemukan")
	case errors.Is(err, wallet.ErrRecipientNotFound):
		response.Error(c, http.StatusNotFound, response.CodeRecipientNotFound, "Wallet tujuan tidak ditemukan")
	case errors.Is(err, wallet.ErrSelfTransfer):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeSelfTransfer, "Tidak bisa transfer ke wallet sendiri")
	case errors.Is(err, domain.ErrInsufficientBalance):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeInsufficientBalance, "Saldo tidak mencukupi")
	case errors.Is(err, domain.ErrIdempotencyKeyReused): // backstop DB, setara 422 dari middleware
		response.Error(c, http.StatusUnprocessableEntity, response.CodeIdempotencyKeyReused,
			"Idempotency-Key sudah dipakai untuk request dengan isi berbeda")
	case errors.Is(err, domain.ErrMoneyOverflow):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeBalanceLimitExceeded, "Nominal melebihi batas maksimum saldo wallet")
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case errors.Is(err, domain.ErrGatewayUnavailable):
		_ = c.Error(err) // detail Midtrans hanya di log, tidak dibocorkan ke client
		response.Error(c, http.StatusBadGateway, response.CodePaymentGatewayError,
			"Layanan pembayaran sedang bermasalah, coba lagi beberapa saat lagi")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
