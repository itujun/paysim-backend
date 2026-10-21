package observability

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	goredis "github.com/redis/go-redis/v9"
)

// RedisHook: durasi & error per command (idempotency/rate limit memakai EVALSHA/EVAL, health PING).
// Label = nama command (himpunan kecil & tetap), bukan key.
func (m *Metrics) RedisHook() goredis.Hook { return redisHook{m} }

type redisHook struct{ m *Metrics }

func (redisHook) DialHook(next goredis.DialHook) goredis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) { return next(ctx, network, addr) }
}

func (h redisHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmd)
		h.observe(strings.ToLower(cmd.Name()), start, err)
		return err
	}
}

func (h redisHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmds)
		h.observe("pipeline", start, err)
		return err
	}
}

func (h redisHook) observe(cmd string, start time.Time, err error) {
	h.m.redisDuration.WithLabelValues(cmd).Observe(time.Since(start).Seconds())
	if err != nil && !errors.Is(err, goredis.Nil) { // Nil = key tidak ada, jawaban sah
		h.m.redisErrors.WithLabelValues(cmd).Inc()
	}
}

// RedisPoolStats: snapshot statistik pool go-redis saat scrape.
type RedisPoolStats func() *goredis.PoolStats

func (m *Metrics) RegisterRedisPool(stats RedisPoolStats) { m.Register(redisPoolCollector{stats}) }

var (
	redisConnsDesc = prometheus.NewDesc(namespace+"_redis_pool_connections",
		"Koneksi pool go-redis per state (total, idle).", []string{"state"}, nil)
	redisTimeoutsDesc = prometheus.NewDesc(namespace+"_redis_pool_timeouts_total",
		"Menunggu koneksi Redis melewati PoolTimeout.", nil, nil)
	redisWaitDesc = prometheus.NewDesc(namespace+"_redis_pool_wait_seconds_total",
		"Total waktu menunggu koneksi Redis dari pool.", nil, nil)
)

type redisPoolCollector struct{ stats RedisPoolStats }

func (redisPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- redisConnsDesc
	ch <- redisTimeoutsDesc
	ch <- redisWaitDesc
}

func (c redisPoolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.stats()
	ch <- prometheus.MustNewConstMetric(redisConnsDesc, prometheus.GaugeValue, float64(s.TotalConns), "total")
	ch <- prometheus.MustNewConstMetric(redisConnsDesc, prometheus.GaugeValue, float64(s.IdleConns), "idle")
	ch <- prometheus.MustNewConstMetric(redisTimeoutsDesc, prometheus.CounterValue, float64(s.Timeouts))
	ch <- prometheus.MustNewConstMetric(redisWaitDesc, prometheus.CounterValue, time.Duration(s.WaitDurationNs).Seconds())
}
