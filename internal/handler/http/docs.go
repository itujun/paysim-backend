package http

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files/v2"

	"github.com/itujun/paysim-backend/internal/apidocs"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// docsCSP: Swagger UI hanya memuat aset dari origin sendiri dan hanya memanggil API sendiri
// ("Try it out"). Tanpa CDN, tanpa validator eksternal; inline style dibutuhkan swagger-ui.
const docsCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// docsIndex & docsInit menggantikan index.html/swagger-initializer.js bawaan swaggo/files
// (yang memuat spec petstore & layout dengan kolom URL bebas). BaseLayout tanpa topbar: UI
// hanya pernah membaca openapi.json milik server ini.
const docsIndex = `<!DOCTYPE html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>PaySim API</title>
<link rel="stylesheet" href="swagger-ui.css">
<link rel="icon" type="image/png" href="favicon-32x32.png" sizes="32x32">
</head>
<body>
<div id="swagger-ui"></div>
<script src="swagger-ui-bundle.js"></script>
<script src="swagger-initializer.js"></script>
</body>
</html>
`

const docsInit = `window.onload = function () {
  window.ui = SwaggerUIBundle({
    url: "openapi.json",
    dom_id: "#swagger-ui",
    deepLinking: true,
    validatorUrl: null,
    persistAuthorization: false,
    presets: [SwaggerUIBundle.presets.apis],
    layout: "BaseLayout",
  });
};
`

// newDocsHandler: GET /api/docs/*file — Swagger UI (aset swaggo/files, ter-embed) + spec.
// Hanya didaftarkan bila ENABLE_API_DOCS=true (mati → 404 natural, seperti top-up simulasi).
func newDocsHandler() gin.HandlerFunc {
	assets := http.FileServerFS(swaggerFiles.FS)
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Content-Security-Policy", docsCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")

		switch file := strings.TrimPrefix(c.Param("file"), "/"); file {
		case "", "index.html":
			h.Set("Cache-Control", "no-cache")
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(docsIndex))
		case "swagger-initializer.js":
			h.Set("Cache-Control", "no-cache")
			c.Data(http.StatusOK, "text/javascript; charset=utf-8", []byte(docsInit))
		case "openapi.json":
			h.Set("Cache-Control", "no-cache")
			c.Data(http.StatusOK, "application/json", apidocs.Spec)
		default:
			// oauth2-redirect.html tidak disajikan: PaySim tanpa OAuth, halaman itu hanya menambah permukaan.
			if _, err := fs.Stat(swaggerFiles.FS, file); err != nil || file == "oauth2-redirect.html" {
				response.Error(c, http.StatusNotFound, response.CodeNotFound, "Endpoint tidak ditemukan")
				return
			}
			// Aset vendor ter-embed: berubah hanya saat versi swaggo/files naik (binary baru).
			h.Set("Cache-Control", "public, max-age=86400")
			c.Request.URL.Path = "/" + file
			assets.ServeHTTP(c.Writer, c.Request)
		}
	}
}
