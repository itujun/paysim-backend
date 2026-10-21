package observability

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

// routeUnmatched: label route untuk request tanpa route terdaftar (404/405). Path mentah TIDAK
// dipakai sebagai label — pemindai URL acak akan meledakkan jumlah seri (cardinality).
const routeUnmatched = "unmatched"

// HTTP: metrik RED (rate, errors, duration) per route. Dipasang PALING LUAR (sebelum Recovery)
// agar panic yang diubah Recovery menjadi 500 ikut tercatat sebagai 500.
func (m *Metrics) HTTP() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		m.httpInFlight.Inc()
		defer m.httpInFlight.Dec()

		c.Next()

		route := c.FullPath() // template route ("/api/payments/:id"), "" bila tidak cocok
		if route == "" {
			route = routeUnmatched
		}
		method := methodLabel(c.Request.Method)
		m.httpRequests.WithLabelValues(method, route, strconv.Itoa(c.Writer.Status())).Inc()
		m.httpDuration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
	}
}

// methodLabel: method standar apa adanya, selain itu "OTHER" — method buatan klien (mis. "FOO")
// tidak boleh menambah seri baru.
func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions:
		return m
	}
	return "OTHER"
}
