package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// featuresResponse: fitur opsional yang menyala di deployment ini. Frontend memakainya untuk
// menampilkan/menyembunyikan UI (mis. tombol top-up simulasi) tanpa menebak dari 404.
type featuresResponse struct {
	SimulatedTopup bool `json:"simulated_topup"`
	APIDocs        bool `json:"api_docs"` // Swagger UI di /api/docs/
}

type configResponse struct {
	Features featuresResponse `json:"features"`
}

// configHandler melayani GET /api/config. Body dihitung sekali dari RouterDeps — nilai yang
// SAMA dengan yang menentukan route didaftarkan, jadi sinyal tidak bisa berbeda dari kenyataan.
type configHandler struct {
	body configResponse
}

func newConfigHandler(d RouterDeps) *configHandler {
	return &configHandler{body: configResponse{Features: featuresResponse{SimulatedTopup: d.SimulatedTopup, APIDocs: d.APIDocs}}}
}

// Get: publik & tanpa DB. Boleh di-cache singkat (bukan data pengguna); flag hanya berubah
// saat restart, jadi max-age 60 dtk = jeda maksimal UI melihat perubahan konfigurasi.
//
//	@Summary		Fitur opsional yang menyala
//	@Description	Publik, tanpa DB, `Cache-Control: public, max-age=60`.
//	@Tags			Config
//	@Produce		json
//	@Success		200	{object}	response.DataEnvelope{data=configResponse}
//	@Router			/config [get]
func (h *configHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=60")
	response.Data(c, http.StatusOK, h.body)
}
