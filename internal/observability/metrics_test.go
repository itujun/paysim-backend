package observability

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/worker"
)

func init() { gin.SetMode(gin.TestMode) }

// scrape: isi /metrics registry ini (format teks Prometheus).
func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("scrape status %d: %s", res.StatusCode, b)
	}
	return string(b)
}

func histCount(t *testing.T, m *Metrics, name string, labels ...string) uint64 {
	t.Helper()
	out := scrape(t, m)
	prefix := "paysim_" + name + "_count"
	for line := range strings.Lines(out) {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		ok := true
		for _, l := range labels {
			ok = ok && strings.Contains(line, l)
		}
		if ok {
			var n uint64
			fields := strings.Fields(line)
			if _, err := fmt.Sscan(fields[len(fields)-1], &n); err != nil {
				t.Fatalf("parse %q: %v", line, err)
			}
			return n
		}
	}
	return 0
}

func TestHTTP_LabelsRouteTemplateStatusAndUnmatched(t *testing.T) {
	m := New()
	r := gin.New()
	r.Use(m.HTTP(), middleware.Recovery(zap.NewNop()))
	r.GET("/api/payments/:id", func(c *gin.Context) { c.Status(http.StatusCreated) })
	r.GET("/api/boom", func(*gin.Context) { panic("x") })

	for _, req := range []struct{ method, path string }{
		{"GET", "/api/payments/01a1"}, {"GET", "/api/payments/01b2"}, // satu seri, bukan per id
		{"GET", "/random/scan/" + strings.Repeat("a", 50)}, {"FOO", "/api/payments/x"},
		{"GET", "/api/boom"},
	} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(req.method, req.path, nil))
	}

	reqs := m.httpRequests
	if got := testutil.ToFloat64(reqs.WithLabelValues("GET", "/api/payments/:id", "201")); got != 2 {
		t.Errorf("route template = %v; want 2 (id tidak boleh jadi label)", got)
	}
	if got := testutil.ToFloat64(reqs.WithLabelValues("GET", routeUnmatched, "404")); got != 1 {
		t.Errorf("unmatched = %v; want 1", got)
	}
	if got := testutil.ToFloat64(reqs.WithLabelValues("OTHER", routeUnmatched, "404")); got != 1 {
		t.Errorf("method buatan klien = %v; want label OTHER", got)
	}
	if got := testutil.ToFloat64(reqs.WithLabelValues("GET", "/api/boom", "500")); got != 1 {
		t.Errorf("panic = %v; want tercatat 500 (middleware metrik di luar Recovery)", got)
	}
	if n := testutil.CollectAndCount(reqs); n != 4 {
		t.Errorf("jumlah seri = %d; want 4", n)
	}
	if got := histCount(t, m, "http_request_duration_seconds", `route="/api/payments/:id"`); got != 2 {
		t.Errorf("histogram count = %d; want 2", got)
	}
	if got := testutil.ToFloat64(m.httpInFlight); got != 0 {
		t.Errorf("in-flight setelah selesai = %v", got)
	}
}

func TestQueryName(t *testing.T) {
	for sql, want := range map[string]string{
		"-- name: LockWalletsByIDs :many\nSELECT ...": "LockWalletsByIDs",
		"-- name: GetUser :one\nSELECT 1":             "GetUser",
		"-- name: \nSELECT 1":                         "other",
		"-- name: Broken":                             "other",
		"begin":                                       "begin",
		"BEGIN ISOLATION LEVEL SERIALIZABLE":          "begin",
		"commit":                                      "commit",
		"rollback":                                    "rollback",
		"-- ping":                                     "other",
		"SELECT * FROM users WHERE email = 'a@b.c'": "other", // SQL mentah tidak pernah jadi label
		"beginning": "other",
	} {
		if got := QueryName(sql); got != want {
			t.Errorf("QueryName(%q) = %q; want %q", sql, got, want)
		}
	}
}

func TestPGTracer_QueryAndAcquire(t *testing.T) {
	m := New()
	tr := m.PGTracer()
	ctx := tr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "-- name: LockWalletsByIDs :many\nSELECT"})
	time.Sleep(20 * time.Millisecond)
	tr.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errors.New("deadlock")})
	ctx = tr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "commit"})
	tr.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	tr.TraceQueryEnd(context.Background(), nil, pgx.TraceQueryEndData{}) // tanpa Start: diabaikan

	out := scrape(t, m)
	if !strings.Contains(out, `paysim_db_query_duration_seconds_bucket{query="LockWalletsByIDs",le="0.01"} 0`) ||
		!strings.Contains(out, `paysim_db_query_duration_seconds_bucket{query="LockWalletsByIDs",le="0.025"} 1`) {
		t.Errorf("durasi query tidak di bucket 10–25 ms:\n%s", grep(out, "LockWalletsByIDs"))
	}
	if got := testutil.ToFloat64(m.dbQueryErrors.WithLabelValues("LockWalletsByIDs")); got != 1 {
		t.Errorf("error query = %v", got)
	}
	if got := testutil.ToFloat64(m.dbQueryErrors.WithLabelValues("commit")); got != 0 {
		t.Errorf("commit sukses dihitung error: %v", got)
	}
	if got := histCount(t, m, "db_query_duration_seconds", `query="commit"`); got != 1 {
		t.Errorf("commit count = %d", got)
	}

	actx := tr.TraceAcquireStart(context.Background(), nil, pgxpool.TraceAcquireStartData{})
	time.Sleep(5 * time.Millisecond)
	tr.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})
	if got := histCount(t, m, "db_pool_acquire_duration_seconds"); got != 1 {
		t.Errorf("acquire count = %d", got)
	}
}

func TestRedisHook(t *testing.T) {
	m := New()
	h := m.RedisHook()
	process := func(err error) goredis.ProcessHook {
		return h.ProcessHook(func(context.Context, goredis.Cmder) error { return err })
	}
	ctx := context.Background()
	_ = process(nil)(ctx, goredis.NewCmd(ctx, "EVALSHA", "abc", 0))
	_ = process(goredis.Nil)(ctx, goredis.NewCmd(ctx, "get", "k"))
	_ = process(errors.New("i/o timeout"))(ctx, goredis.NewCmd(ctx, "evalsha", "abc", 0))
	_ = h.ProcessPipelineHook(func(context.Context, []goredis.Cmder) error { return nil })(ctx, nil)
	dial := h.DialHook(func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("refused") })
	if _, err := dial(ctx, "tcp", "x"); err == nil {
		t.Error("DialHook menelan error")
	}

	if got := histCount(t, m, "redis_command_duration_seconds", `command="evalsha"`); got != 2 {
		t.Errorf("evalsha count = %d; want 2 (nama command dinormalkan huruf kecil)", got)
	}
	if got := testutil.ToFloat64(m.redisErrors.WithLabelValues("evalsha")); got != 1 {
		t.Errorf("error evalsha = %v", got)
	}
	if got := testutil.ToFloat64(m.redisErrors.WithLabelValues("get")); got != 0 {
		t.Errorf("redis.Nil dihitung error: %v", got)
	}
	if got := histCount(t, m, "redis_command_duration_seconds", `command="pipeline"`); got != 1 {
		t.Errorf("pipeline count = %d", got)
	}
}

func TestRedisPoolCollector(t *testing.T) {
	m := New()
	m.RegisterRedisPool(func() *goredis.PoolStats {
		return &goredis.PoolStats{TotalConns: 5, IdleConns: 3, Timeouts: 2, WaitDurationNs: int64(1500 * time.Millisecond)}
	})
	out := scrape(t, m)
	for _, want := range []string{
		`paysim_redis_pool_connections{state="total"} 5`, `paysim_redis_pool_connections{state="idle"} 3`,
		`paysim_redis_pool_timeouts_total 2`, `paysim_redis_pool_wait_seconds_total 1.5`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tidak ada %q", want)
		}
	}
}

type fakeSem struct{ inUse, capacity int }

func (f fakeSem) InUse() int    { return f.inUse }
func (f fakeSem) Capacity() int { return f.capacity }

func TestHasherAndRateLimiterGauges(t *testing.T) {
	m := New()
	m.RegisterHasher(fakeSem{3, 4})
	degraded := false
	m.RegisterRateLimiter(func() bool { return degraded })
	m.HashWaitObserver()(30 * time.Millisecond)

	out := scrape(t, m)
	for _, want := range []string{"paysim_password_hash_in_use 3", "paysim_password_hash_capacity 4", "paysim_ratelimit_store_degraded 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("tidak ada %q", want)
		}
	}
	if got := histCount(t, m, "password_hash_wait_seconds"); got != 1 {
		t.Errorf("hash wait count = %d", got)
	}
	degraded = true
	if !strings.Contains(scrape(t, m), "paysim_ratelimit_store_degraded 1") {
		t.Error("gauge breaker tidak membaca nilai terbaru saat scrape")
	}
}

func TestInstrumentJob(t *testing.T) {
	m := New()
	errBoom := errors.New("db down")
	var next error
	job := m.InstrumentJob(worker.Job{Name: "payment_expiry", Run: func(context.Context) error { return next }})

	_ = job.Run(context.Background())
	next = errBoom
	if err := job.Run(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("error tidak diteruskan: %v", err)
	}
	// Shutdown di tengah putaran: bukan error, tidak dihitung.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	next = context.Canceled
	_ = job.Run(ctx)

	if got := testutil.ToFloat64(m.workerRuns.WithLabelValues("payment_expiry", "ok")); got != 1 {
		t.Errorf("ok = %v", got)
	}
	if got := testutil.ToFloat64(m.workerRuns.WithLabelValues("payment_expiry", "error")); got != 1 {
		t.Errorf("error = %v; want 1 (shutdown tidak dihitung)", got)
	}
	if got := histCount(t, m, "worker_run_duration_seconds", `worker="payment_expiry"`); got != 2 {
		t.Errorf("durasi count = %d; want 2", got)
	}
}

type fakeDeliveryRepo struct {
	domain.WebhookDeliveryRepository
	err error
}

func (f fakeDeliveryRepo) SaveResult(context.Context, domain.WebhookLog) error { return f.err }

type fakeSender struct {
	status int
	err    error
}

func (f fakeSender) Send(context.Context, string, map[string]string, []byte) (int, error) {
	return f.status, f.err
}

func TestWebhookDecorators(t *testing.T) {
	m := New()
	ctx := context.Background()
	w := domain.WebhookLog{EventType: domain.WebhookPaymentSucceeded, Status: domain.WebhookDelivered}
	if err := m.WebhookRepo(fakeDeliveryRepo{}).SaveResult(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := m.WebhookRepo(fakeDeliveryRepo{err: domain.ErrWebhookLeaseLost}).SaveResult(ctx, w); !errors.Is(err, domain.ErrWebhookLeaseLost) {
		t.Fatalf("error repo tidak diteruskan: %v", err)
	}
	if got := testutil.ToFloat64(m.webhookAttempts.WithLabelValues(string(w.EventType), "delivered")); got != 1 {
		t.Errorf("attempts delivered = %v; want 1 (lease hilang tidak dihitung)", got)
	}

	for _, s := range []fakeSender{{200, nil}, {204, nil}, {503, nil}, {0, errors.New("timeout")}, {301, nil}} {
		status, err := m.WebhookSender(s).Send(ctx, "https://x", nil, nil)
		if status != s.status || !errors.Is(err, s.err) {
			t.Errorf("hasil sender diubah: %d %v", status, err)
		}
	}
	for class, want := range map[string]uint64{"2xx": 2, "5xx": 1, "error": 1, "3xx": 1} {
		if got := histCount(t, m, "webhook_send_duration_seconds", `class="`+class+`"`); got != want {
			t.Errorf("class %s = %d; want %d", class, got, want)
		}
	}
	if got := statusClass(999, nil); got != "error" {
		t.Errorf("status di luar rentang = %q", got)
	}
}

func TestWebhookBacklog_ErrorDoesNotFailScrape(t *testing.T) {
	m := New()
	var fail bool
	m.RegisterWebhookBacklog(func(ctx context.Context) (WebhookBacklog, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("query backlog tanpa batas waktu")
		}
		if fail {
			return WebhookBacklog{}, errors.New("db down")
		}
		return WebhookBacklog{Due: 3, Scheduled: 7, OldestDueAge: 90 * time.Second}, nil
	})
	out := scrape(t, m)
	for _, want := range []string{
		`paysim_webhook_backlog{state="due"} 3`, `paysim_webhook_backlog{state="scheduled"} 7`,
		`paysim_webhook_oldest_due_age_seconds 90`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tidak ada %q", want)
		}
	}
	fail = true
	out = scrape(t, m) // tetap 200 (ContinueOnError)
	if strings.Contains(out, "paysim_webhook_backlog{") || !strings.Contains(out, "go_goroutines") {
		t.Errorf("backlog gagal harus dilewati, metrik lain tetap tersaji:\n%s", grep(out, "backlog"))
	}
	out = scrape(t, m) // counter error scrape gagal sebelumnya (scrape ini juga gagal, tercatat sesudah dikumpulkan)
	if !strings.Contains(out, `promhttp_metric_handler_errors_total{cause="gathering"} 1`) {
		t.Errorf("error koleksi tidak tercatat:\n%s", grep(out, "promhttp_metric_handler_errors_total"))
	}
}

func TestServer_OnlyGETMetrics(t *testing.T) {
	srv := httptest.NewServer(New().Server(":0").Handler)
	defer srv.Close()
	for path, want := range map[string]int{"/metrics": 200, "/": 404, "/api/health/live": 404} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET %s = %d; want %d", path, res.StatusCode, want)
		}
	}
	res, err := http.Post(srv.URL+"/metrics", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /metrics = %d", res.StatusCode)
	}
}

func grep(out, s string) string {
	var b strings.Builder
	for line := range strings.Lines(out) {
		if strings.Contains(line, s) {
			b.WriteString(line)
		}
	}
	return b.String()
}

// Label job/instance ditimpa Prometheus dengan label target (label milik aplikasi jadi
// exported_job) — tidak boleh dipakai metrik PaySim.
func TestNoReservedLabels(t *testing.T) {
	m := New()
	_ = m.InstrumentJob(worker.Job{Name: "x", Run: func(context.Context) error { return nil }}).Run(context.Background())
	r := gin.New()
	r.Use(m.HTTP())
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	tr := m.PGTracer()
	tr.TraceQueryEnd(tr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "commit"}), nil, pgx.TraceQueryEndData{Err: errors.New("x")})
	_ = m.RedisHook().ProcessHook(func(context.Context, goredis.Cmder) error { return errors.New("x") })(context.Background(), goredis.NewCmd(context.Background(), "ping"))
	_ = m.WebhookRepo(fakeDeliveryRepo{}).SaveResult(context.Background(), domain.WebhookLog{})
	_, _ = m.WebhookSender(fakeSender{}).Send(context.Background(), "", nil, nil)

	mfs, err := m.Gatherer().Gather()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, mf := range mfs {
		if !strings.HasPrefix(mf.GetName(), "paysim_") {
			continue
		}
		seen++
		for _, x := range mf.GetMetric() {
			for _, l := range x.GetLabel() {
				if l.GetName() == "job" || l.GetName() == "instance" {
					t.Errorf("%s memakai label %q (bentrok label target Prometheus)", mf.GetName(), l.GetName())
				}
			}
		}
	}
	if seen < 10 {
		t.Fatalf("hanya %d metrik paysim_ terkumpul", seen)
	}
}
