package observability

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/worker"
)

// HashWaitObserver: untuk password.WithWaitObserver — antrean semaphore Argon2id.
func (m *Metrics) HashWaitObserver() func(time.Duration) {
	return func(d time.Duration) { m.hashWait.Observe(d.Seconds()) }
}

// Semaphore: slot terpakai & kapasitas (password.Hasher).
type Semaphore interface {
	InUse() int
	Capacity() int
}

func (m *Metrics) RegisterHasher(s Semaphore) {
	m.GaugeFunc("password_hash_in_use", "Slot Argon2id yang sedang menghitung hash.", func() float64 { return float64(s.InUse()) })
	m.GaugeFunc("password_hash_capacity", "Jumlah slot Argon2id (semaphore hasher).", func() float64 { return float64(s.Capacity()) })
}

// RegisterRateLimiter: 1 selama Redis rate limit terganggu dan limit memakai limiter lokal per
// proses (circuit breaker terbuka) — batas jadi per instance, bukan global.
func (m *Metrics) RegisterRateLimiter(degraded func() bool) {
	m.GaugeFunc("ratelimit_store_degraded", "1 = Redis rate limit terganggu, memakai limiter lokal.", func() float64 {
		if degraded() {
			return 1
		}
		return 0
	})
}

// InstrumentJob membungkus Run job worker: durasi & hasil per putaran. Shutdown di tengah putaran
// (ctx batal) tidak dihitung error — sama dengan aturan log worker.Run.
func (m *Metrics) InstrumentJob(j worker.Job) worker.Job {
	run := j.Run
	j.Run = func(ctx context.Context) error {
		start := time.Now()
		err := run(ctx)
		if err != nil && ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return err
		}
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		m.workerRuns.WithLabelValues(j.Name, outcome).Inc()
		m.workerDuration.WithLabelValues(j.Name).Observe(time.Since(start).Seconds())
		return err
	}
	return j
}

// WebhookRepo: decorator port domain — mencatat hasil setiap percobaan yang TERSIMPAN (status
// setelah Record: delivered/retrying/failed). Percobaan yang lease-nya hilang tidak dihitung
// (hasil percobaan lain yang berlaku).
func (m *Metrics) WebhookRepo(next domain.WebhookDeliveryRepository) domain.WebhookDeliveryRepository {
	return webhookRepo{WebhookDeliveryRepository: next, m: m}
}

type webhookRepo struct {
	domain.WebhookDeliveryRepository
	m *Metrics
}

func (r webhookRepo) SaveResult(ctx context.Context, w domain.WebhookLog) error {
	err := r.WebhookDeliveryRepository.SaveResult(ctx, w)
	if err == nil {
		r.m.webhookAttempts.WithLabelValues(string(w.EventType), string(w.Status)).Inc()
	}
	return err
}

// WebhookSender: decorator port domain — durasi HTTP kirim ke merchant per kelas status.
func (m *Metrics) WebhookSender(next domain.WebhookSender) domain.WebhookSender {
	return webhookSender{next: next, m: m}
}

type webhookSender struct {
	next domain.WebhookSender
	m    *Metrics
}

func (s webhookSender) Send(ctx context.Context, url string, headers map[string]string, body []byte) (int, error) {
	start := time.Now()
	status, err := s.next.Send(ctx, url, headers, body)
	s.m.webhookSend.WithLabelValues(statusClass(status, err)).Observe(time.Since(start).Seconds())
	return status, err
}

// statusClass: "2xx".."5xx", atau "error" bila tidak ada respons HTTP (timeout, koneksi, SSRF).
func statusClass(status int, err error) string {
	if err != nil || status < 100 || status > 599 {
		return "error"
	}
	return strconv.Itoa(status/100) + "xx"
}

// WebhookBacklog: ukuran antrean outbox (identik dengan postgres.WebhookBacklog — konversi tipe
// langsung saat wiring).
type WebhookBacklog struct {
	Due          int64
	Scheduled    int64
	OldestDueAge time.Duration
}

// BacklogFunc dipanggil setiap scrape (dengan batas waktu sendiri).
type BacklogFunc func(ctx context.Context) (WebhookBacklog, error)

func (m *Metrics) RegisterWebhookBacklog(fn BacklogFunc) { m.Register(backlogCollector{fn}) }

const backlogTimeout = 2 * time.Second

var (
	backlogDesc = prometheus.NewDesc(namespace+"_webhook_backlog",
		"Event outbox yang belum selesai: due = jatuh tempo menunggu dispatcher, scheduled = menunggu retry/sedang dikirim.",
		[]string{"state"}, nil)
	oldestDueDesc = prometheus.NewDesc(namespace+"_webhook_oldest_due_age_seconds",
		"Umur event jatuh tempo tertua yang belum diklaim (naik terus = dispatcher macet).", nil, nil)
)

type backlogCollector struct{ fn BacklogFunc }

func (backlogCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- backlogDesc
	ch <- oldestDueDesc
}

func (c backlogCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), backlogTimeout)
	defer cancel()
	b, err := c.fn(ctx)
	if err != nil {
		// Scrape tetap berhasil untuk metrik lain; error tercatat di promhttp_metric_handler_errors_total.
		ch <- prometheus.NewInvalidMetric(backlogDesc, err)
		return
	}
	ch <- prometheus.MustNewConstMetric(backlogDesc, prometheus.GaugeValue, float64(b.Due), "due")
	ch <- prometheus.MustNewConstMetric(backlogDesc, prometheus.GaugeValue, float64(b.Scheduled), "scheduled")
	ch <- prometheus.MustNewConstMetric(oldestDueDesc, prometheus.GaugeValue, b.OldestDueAge.Seconds())
}
