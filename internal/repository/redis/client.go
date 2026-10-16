// Package redis berisi implementasi store berbasis Redis (idempotency, cache).
package redis

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/itujun/paysim-backend/internal/config"
)

// Client membungkus go-redis supaya memenuhi kontrak health check (Ping(ctx) error).
type Client struct {
	*goredis.Client
}

// NewClient membuat client Redis dari REDIS_URL dan memastikan server bisa dijangkau.
func NewClient(ctx context.Context, cfg config.RedisConfig) (*Client, error) {
	opts, err := goredis.ParseURL(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("redis: parse REDIS_URL: %w", err)
	}

	// Deadline ctx pemanggil berlaku untuk I/O socket (default go-redis hanya memakai
	// Read/WriteTimeout + retry ≈ 10 dtk) — mis. batas Begin idempotency 2 dtk saat Redis hang.
	opts.ContextTimeoutEnabled = true
	c := &Client{Client: goredis.NewClient(opts)}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("redis: ping: %w", err)
	}
	return c, nil
}

func (c *Client) Ping(ctx context.Context) error {
	return c.Client.Ping(ctx).Err()
}
