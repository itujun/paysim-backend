//go:build integration

package redis_test

import (
	"context"
	"fmt"
	"os"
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
