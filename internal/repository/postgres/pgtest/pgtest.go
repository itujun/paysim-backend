//go:build integration

// Package pgtest menyalakan PostgreSQL asli (testcontainers) untuk integration test: satu
// container per package lewat TestMain, migrasi golang-migrate dari db/migrations dijalankan
// sekali. Isolasi antar test lewat data unik (user + wallet baru per test), bukan TRUNCATE.
//
// Hanya dikompilasi dengan build tag `integration` (make test-integration), sehingga
// `make test` tetap cepat dan tanpa Docker.
package pgtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5" // driver pgx5://
	_ "github.com/golang-migrate/migrate/v4/source/file"     // source file://
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	// Image sama dengan docker-compose.yml.
	image = "postgres:18-alpine"

	// MaxConns WAJIB ≥ jumlah goroutine terbanyak di satu skenario (sekarang 100) + margin.
	// Bila lebih kecil, goroutine mengantre di pool — bukan berkontensi di row lock — dan test
	// konkurensi lolos palsu bahkan saat FOR NO KEY UPDATE dihapus. Suite konkurensi juga
	// tidak boleh t.Parallel() satu sama lain karena berbagi pool ini.
	MaxConns = 150
	// maxConnections server > MaxConns (+ koneksi superuser/migrasi).
	maxConnections = 200
)

// Main menyalakan container, menjalankan migrasi, mengisi *pool, lalu menjalankan m.Run.
// Dipanggil dari TestMain: os.Exit(pgtest.Main(m, &pool)). Docker tidak tersedia = GAGAL
// (bukan skip): integration test hanya jalan bila diminta eksplisit lewat build tag.
func Main(m *testing.M, pool **pgxpool.Pool) int {
	ctx := context.Background()
	p, cleanup, err := start(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pgtest:", err)
		return 1
	}
	defer cleanup()
	*pool = p
	return m.Run()
}

func start(ctx context.Context) (*pgxpool.Pool, func(), error) {
	ctr, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithDatabase("paysim_test"),
		tcpostgres.WithUsername("paysim"),
		tcpostgres.WithPassword("paysim"),
		tcpostgres.BasicWaitStrategies(),
		// fsync mati: data test dibuang, I/O disk tidak boleh mendominasi waktu test.
		testcontainers.WithCmd("postgres", "-c", fmt.Sprintf("max_connections=%d", maxConnections), "-c", "fsync=off"),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("jalankan container %s: %w", image, err)
	}
	terminate := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = ctr.Terminate(ctx)
	}

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		terminate()
		return nil, nil, fmt.Errorf("connection string: %w", err)
	}
	if err := migrateUp(dsn); err != nil {
		terminate()
		return nil, nil, err
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		terminate()
		return nil, nil, err
	}
	cfg.MaxConns = MaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		terminate()
		return nil, nil, fmt.Errorf("buat pool: %w", err)
	}
	return pool, func() { pool.Close(); terminate() }, nil
}

// migrateUp menjalankan migrasi yang SAMA dengan production (golang-migrate, db/migrations).
func migrateUp(dsn string) error {
	m, err := migrate.New("file://"+migrationsDir(), "pgx5://"+strings.TrimPrefix(dsn, "postgres://"))
	if err != nil {
		return fmt.Errorf("init migrate: %w", err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// migrationsDir: <root repo>/db/migrations, dihitung dari lokasi file ini (tidak bergantung cwd
// package yang menjalankan test).
func migrationsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "db", "migrations")
}
