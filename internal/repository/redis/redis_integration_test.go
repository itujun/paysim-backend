//go:build integration

package redis_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/redis"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

// image sama dengan docker-compose.yml.
const image = "redis:8-alpine"

var client *redis.Client

// TestMain: satu container Redis asli per package (skrip Lua, PEXPIRE, HGETALL diuji di server
// sungguhan, bukan tiruan). Docker tidak tersedia = gagal, sama dengan pgtest.
func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	ctx := context.Background()
	ctr, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("6379/tcp").WithStartupTimeout(time.Minute)),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "redis test: jalankan container:", err)
		return 1
	}
	defer func() { _ = ctr.Terminate(context.Background()) }()
	endpoint, err := ctr.PortEndpoint(ctx, "6379/tcp", "redis")
	if err != nil {
		fmt.Fprintln(os.Stderr, "redis test: endpoint:", err)
		return 1
	}
	client, err = redis.NewClient(ctx, config.RedisConfig{URL: endpoint + "/0"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "redis test:", err)
		return 1
	}
	defer func() { _ = client.Close() }()
	return m.Run()
}

func TestIdempotencyStoreContract_Redis(t *testing.T) {
	repotest.RunIdempotencyStoreContract(t, func(*testing.T) domain.IdempotencyStore {
		return redis.NewIdempotencyStore(client)
	})
}

func TestRateLimiterContract_Redis(t *testing.T) {
	repotest.RunRateLimiterContract(t, func(*testing.T) domain.RateLimiter {
		return redis.NewRateLimiter(client)
	})
}

// Key Redis wajib kedaluwarsa sendiri saat jatah penuh kembali (tanpa job pembersih), dan TAT
// (µs, 16 digit) tersimpan utuh — tostring Lua 5.1 akan membulatkannya ke 14 digit.
func TestRateLimiter_RedisKeyTTLAndPrecision(t *testing.T) {
	ctx := context.Background()
	r := redis.NewRateLimiter(client)
	key := "ratelimit:test:ttl:" + t.Name()
	l := domain.RateLimit{Limit: 3, Period: time.Minute}
	for range 2 {
		if _, err := r.Allow(ctx, key, l); err != nil {
			t.Fatal(err)
		}
	}
	ttl, err := client.PTTL(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	// 2 jatah terpakai → penuh lagi dalam 2 × 20 dtk.
	if ttl <= 39*time.Second || ttl > 40*time.Second {
		t.Fatalf("PTTL = %v; want ≈40s", ttl)
	}
	raw, err := client.Get(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 16 || strings.ContainsAny(raw, ".e") {
		t.Fatalf("TAT tersimpan %q; want integer µs 16 digit", raw)
	}
	for range 2 {
		if err := r.Refund(ctx, key, l); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := client.Exists(ctx, key).Result(); n != 0 {
		t.Fatal("jatah penuh setelah refund: key seharusnya dihapus")
	}
}
