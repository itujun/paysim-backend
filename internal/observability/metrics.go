// Package observability: metrik Prometheus PaySim (T4.4). Satu-satunya package yang mengimpor
// Prometheus — repository, usecase, dan pkg lain hanya menyediakan hook (tracer pgx, hook
// go-redis, observer hasher, decorator port domain) yang dipasang saat wiring di main.
//
// Metrik disajikan di listener terpisah (METRICS_ADDR) yang tidak diteruskan reverse proxy:
// hanya Prometheus di network internal yang membacanya.
package observability

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "paysim"

// Bucket latensi (detik). Request: sampai HTTP_REQUEST_TIMEOUT (10 dtk). Langkah internal (query,
// antrean pool/lock, command Redis) jauh lebih pendek → bucket mulai sub-milidetik agar antrean
// kecil tetap terlihat di p99.
var (
	requestBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}
	stepBuckets    = []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}
)

// Metrics memegang registry sendiri (bukan prometheus.DefaultRegisterer global): test bisa
// membuat instance terisolasi, dan hanya metrik yang didaftarkan di sini yang tersaji.
type Metrics struct {
	reg *prometheus.Registry

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	httpInFlight prometheus.Gauge

	dbQueryDuration *prometheus.HistogramVec
	dbQueryErrors   *prometheus.CounterVec
	dbAcquireWait   prometheus.Histogram

	redisDuration *prometheus.HistogramVec
	redisErrors   *prometheus.CounterVec

	hashWait prometheus.Histogram

	workerRuns     *prometheus.CounterVec
	workerDuration *prometheus.HistogramVec

	webhookAttempts *prometheus.CounterVec
	webhookSend     *prometheus.HistogramVec
}

func New() *Metrics {
	reg := prometheus.NewRegistry()
	f := factory{reg}
	m := &Metrics{
		reg: reg,
		httpRequests: f.counterVec("http_requests_total",
			"Request HTTP selesai per route (template, mis. /api/payments/:id) dan status.", "method", "route", "status"),
		httpDuration: f.histogramVec("http_request_duration_seconds",
			"Durasi request HTTP dari masuk sampai response selesai ditulis.", requestBuckets, "method", "route"),
		httpInFlight: f.gauge("http_requests_in_flight", "Request HTTP yang sedang diproses."),

		dbQueryDuration: f.histogramVec("db_query_duration_seconds",
			"Durasi query per nama query sqlc. Untuk query Lock* sebagian besar = waktu menunggu row lock.", stepBuckets, "query"),
		dbQueryErrors: f.counterVec("db_query_errors_total", "Query yang gagal per nama query sqlc.", "query"),
		dbAcquireWait: f.histogram("db_pool_acquire_duration_seconds",
			"Waktu mendapatkan koneksi dari pool pgx (antre bila semua koneksi terpakai).", stepBuckets),

		redisDuration: f.histogramVec("redis_command_duration_seconds", "Durasi command Redis.", stepBuckets, "command"),
		redisErrors:   f.counterVec("redis_command_errors_total", "Command Redis yang gagal (redis.Nil bukan error).", "command"),

		hashWait: f.histogram("password_hash_wait_seconds",
			"Waktu menunggu slot semaphore Argon2id sebelum hashing/verifikasi dimulai.", stepBuckets),

		workerRuns: f.counterVec("worker_runs_total", "Putaran job latar belakang per hasil (ok/error).", "worker", "outcome"), // bukan "job": label target Prometheus
		workerDuration: f.histogramVec("worker_run_duration_seconds",
			"Durasi satu putaran job latar belakang.", requestBuckets, "worker"),

		webhookAttempts: f.counterVec("webhook_attempts_total",
			"Percobaan kirim webhook per status hasil (delivered, retrying, failed).", "event_type", "result"),
		webhookSend: f.histogramVec("webhook_send_duration_seconds",
			"Durasi HTTP kirim webhook ke merchant per kelas status (2xx, 4xx, 5xx, error).", requestBuckets, "class"),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return m
}

// Handler: endpoint /metrics untuk registry ini. Error saat mengumpulkan satu collector (mis.
// query backlog webhook gagal) tidak menggagalkan seluruh scrape.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{
		Registry:          m.reg, // metrik promhttp_metric_handler_errors_total
		ErrorHandling:     promhttp.ContinueOnError,
		Timeout:           10 * time.Second,
		EnableOpenMetrics: true,
	})
}

// Server: listener metrik terpisah dari API publik. addr wajib hanya terjangkau Prometheus
// (network internal compose, tanpa `ports:` / tidak diproxy Caddy).
func (m *Metrics) Server(addr string) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())
	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// Gatherer: akses baca registry (test di package lain membaca nilai metrik tanpa parsing teks).
func (m *Metrics) Gatherer() prometheus.Gatherer { return m.reg }

// Register mendaftarkan collector tambahan (pool DB, backlog webhook, gauge fungsi).
func (m *Metrics) Register(cs ...prometheus.Collector) { m.reg.MustRegister(cs...) }

// GaugeFunc: gauge yang nilainya dibaca saat scrape (mis. slot hasher terpakai, breaker).
func (m *Metrics) GaugeFunc(name, help string, fn func() float64) {
	m.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help}, fn))
}

// factory: konstruktor ber-namespace yang langsung mendaftarkan ke registry.
type factory struct{ reg *prometheus.Registry }

func (f factory) counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help}, labels)
	f.reg.MustRegister(c)
	return c
}

func (f factory) histogramVec(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets}, labels)
	f.reg.MustRegister(h)
	return h
}

func (f factory) histogram(name, help string, buckets []float64) prometheus.Histogram {
	h := prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets})
	f.reg.MustRegister(h)
	return h
}

func (f factory) gauge(name, help string) prometheus.Gauge {
	g := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help})
	f.reg.MustRegister(g)
	return g
}
