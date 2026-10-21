// Package postgres berisi implementasi repository domain berbasis PostgreSQL (pgx + sqlc).
package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/config"
)

// PoolOption mengatur pool opsional saat dibuat.
type PoolOption func(*pgxpool.Config)

// WithTracer: tracer pgx (query, dan acquire pool bila tracer juga pgxpool.AcquireTracer) —
// metrik dipasang dari luar tanpa repository bergantung pada library metrik.
func WithTracer(t pgx.QueryTracer) PoolOption {
	return func(c *pgxpool.Config) { c.ConnConfig.Tracer = t }
}

// NewPool membuat connection pool pgx dan memastikan database bisa dijangkau.
func NewPool(ctx context.Context, cfg config.PostgresConfig, opts ...PoolOption) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse DATABASE_URL: %w", err)
	}
	poolCfg.MaxConns = cfg.MaxConns
	poolCfg.MinConns = cfg.MinConns
	poolCfg.MaxConnIdleTime = 5 * time.Minute
	for _, o := range opts {
		o(poolCfg)
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: buat pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return pool, nil
}
