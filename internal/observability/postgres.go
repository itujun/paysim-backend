package observability

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// PGTracer: tracer pgx (pgx.QueryTracer + pgxpool.AcquireTracer) — dipasang di config pool, jadi
// setiap query terukur tanpa satu baris pun di repository. Dua antrean yang ingin dibedakan saat
// "kadang lambat": menunggu KONEKSI (acquire pool) vs menunggu ROW LOCK (durasi query Lock*).
type PGTracer struct{ m *Metrics }

func (m *Metrics) PGTracer() *PGTracer { return &PGTracer{m: m} }

var (
	_ pgx.QueryTracer       = (*PGTracer)(nil)
	_ pgxpool.AcquireTracer = (*PGTracer)(nil)
)

const (
	queryOther     = "other"
	sqlcNamePrefix = "-- name: "
)

var txStatements = []string{"begin", "commit", "rollback"}

type ctxKey int

const (
	queryStartKey ctxKey = iota
	acquireStartKey
)

type queryStart struct {
	name string
	at   time.Time
}

func (t *PGTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, queryStartKey, queryStart{name: QueryName(data.SQL), at: time.Now()})
}

func (t *PGTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	s, ok := ctx.Value(queryStartKey).(queryStart)
	if !ok {
		return
	}
	t.m.dbQueryDuration.WithLabelValues(s.name).Observe(time.Since(s.at).Seconds())
	if data.Err != nil {
		t.m.dbQueryErrors.WithLabelValues(s.name).Inc()
	}
}

func (t *PGTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return context.WithValue(ctx, acquireStartKey, time.Now())
}

func (t *PGTracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireEndData) {
	if at, ok := ctx.Value(acquireStartKey).(time.Time); ok {
		t.m.dbAcquireWait.Observe(time.Since(at).Seconds())
	}
}

// QueryName: label query dari komentar sqlc ("-- name: LockWalletsByIDs :many"), atau statement
// transaksi (begin/commit/rollback). Selain itu "other" — SQL mentah tidak pernah jadi label
// (jumlah seri tak terbatas, bisa memuat data).
func QueryName(sql string) string {
	if rest, ok := strings.CutPrefix(sql, sqlcNamePrefix); ok {
		name, _, _ := strings.Cut(rest, " ")
		if isIdent(name) && name != rest {
			return name
		}
		return queryOther
	}
	head := strings.ToLower(strings.TrimSpace(sql))
	for _, s := range txStatements {
		if head == s || strings.HasPrefix(head, s+" ") {
			return s
		}
	}
	return queryOther
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r == '_', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// PoolStats: snapshot statistik pool pgx saat scrape. Fungsi (bukan *pgxpool.Pool) agar bisa diuji.
type PoolStats func() *pgxpool.Stat

// RegisterPGPool: gauge koneksi + counter acquire yang harus menunggu (pool kosong).
func (m *Metrics) RegisterPGPool(stats PoolStats) { m.Register(pgPoolCollector{stats}) }

var (
	pgConnsDesc = prometheus.NewDesc(namespace+"_db_pool_connections",
		"Koneksi pool pgx per state (acquired = sedang dipakai, idle, constructing).", []string{"state"}, nil)
	pgMaxConnsDesc = prometheus.NewDesc(namespace+"_db_pool_max_connections", "Batas koneksi pool pgx (DATABASE_MAX_CONNS).", nil, nil)
	pgAcquiresDesc = prometheus.NewDesc(namespace+"_db_pool_acquires_total", "Total acquire koneksi.", nil, nil)
	pgEmptyDesc    = prometheus.NewDesc(namespace+"_db_pool_empty_acquires_total",
		"Acquire tanpa koneksi idle: menunggu koneksi baru dibuat, atau koneksi dilepas bila pool penuh.", nil, nil)
	pgEmptyWaitDesc = prometheus.NewDesc(namespace+"_db_pool_empty_acquire_wait_seconds_total",
		"Total waktu acquire tanpa koneksi idle (termasuk membuat koneksi baru).", nil, nil)
	pgCanceledDesc = prometheus.NewDesc(namespace+"_db_pool_canceled_acquires_total",
		"Acquire yang dibatalkan (ctx request selesai saat masih antre koneksi).", nil, nil)
)

type pgPoolCollector struct{ stats PoolStats }

func (pgPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{pgConnsDesc, pgMaxConnsDesc, pgAcquiresDesc, pgEmptyDesc, pgEmptyWaitDesc, pgCanceledDesc} {
		ch <- d
	}
}

func (c pgPoolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.stats()
	ch <- prometheus.MustNewConstMetric(pgConnsDesc, prometheus.GaugeValue, float64(s.AcquiredConns()), "acquired")
	ch <- prometheus.MustNewConstMetric(pgConnsDesc, prometheus.GaugeValue, float64(s.IdleConns()), "idle")
	ch <- prometheus.MustNewConstMetric(pgConnsDesc, prometheus.GaugeValue, float64(s.ConstructingConns()), "constructing")
	ch <- prometheus.MustNewConstMetric(pgMaxConnsDesc, prometheus.GaugeValue, float64(s.MaxConns()))
	ch <- prometheus.MustNewConstMetric(pgAcquiresDesc, prometheus.CounterValue, float64(s.AcquireCount()))
	ch <- prometheus.MustNewConstMetric(pgEmptyDesc, prometheus.CounterValue, float64(s.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(pgEmptyWaitDesc, prometheus.CounterValue, s.EmptyAcquireWaitTime().Seconds())
	ch <- prometheus.MustNewConstMetric(pgCanceledDesc, prometheus.CounterValue, float64(s.CanceledAcquireCount()))
}
