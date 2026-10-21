//go:build integration

package postgres_test

import (
	"context"
	"io/fs"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/db"
	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
)

// freshDatabase: database kosong di container yang sama (migrasi dari nol, terisolasi dari
// database test bersama yang sudah dimigrasi pgtest).
func freshDatabase(t *testing.T) string {
	t.Helper()
	name := "mig_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)") })
	u, err := url.Parse(pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// latestMigration: versi tertinggi di db.Migrations (NNNNNN_nama.up.sql).
func latestMigration(t *testing.T) uint {
	t.Helper()
	files, err := fs.Glob(db.Migrations, "migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrasi ter-embed kosong: %v", err)
	}
	var latest uint
	for _, f := range files {
		var v uint
		for _, c := range strings.TrimPrefix(f, "migrations/")[:6] {
			v = v*10 + uint(c-'0')
		}
		latest = max(latest, v)
	}
	return latest
}

func TestMigrate_FromScratchIdempotentAndConcurrent_Postgres(t *testing.T) {
	dsn := freshDatabase(t)
	want := latestMigration(t)

	if v, err := postgres.SchemaVersion(dsn); err != nil || v != 0 {
		t.Fatalf("DB kosong: versi %d err %v; want 0", v, err)
	}
	if v, err := postgres.Migrate(dsn); err != nil || v != want {
		t.Fatalf("Migrate dari nol: versi %d err %v; want %d", v, err, want)
	}
	// Deploy berulang tanpa migrasi baru = sukses tanpa perubahan.
	if v, err := postgres.Migrate(dsn); err != nil || v != want {
		t.Fatalf("Migrate ulang: versi %d err %v", v, err)
	}

	// Dua instance deploy menjalankan migrasi bersamaan di DB kosong: advisory lock golang-migrate
	// menyerialkan — keduanya sukses, skema tidak rusak.
	dsn2 := freshDatabase(t)
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { _, errs[i] = postgres.Migrate(dsn2) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("migrasi serentak #%d: %v", i, err)
		}
	}
	if v, err := postgres.SchemaVersion(dsn2); err != nil || v != want {
		t.Errorf("setelah migrasi serentak: versi %d err %v; want %d", v, err, want)
	}
}

// Migrasi yang gagal di tengah meninggalkan skema "dirty": deploy berikutnya wajib berhenti
// (bukan menimpa diam-diam) sampai diperbaiki manual.
func TestMigrate_DirtySchemaStopsDeploy_Postgres(t *testing.T) {
	dsn := freshDatabase(t)
	if _, err := postgres.Migrate(dsn); err != nil {
		t.Fatal(err)
	}
	p, err := postgres.NewPool(context.Background(), config.PostgresConfig{URL: dsn, MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Exec(context.Background(), "UPDATE schema_migrations SET dirty = true"); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.SchemaVersion(dsn); err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Errorf("SchemaVersion pada skema dirty: err %v; want error dirty", err)
	}
	if _, err := postgres.Migrate(dsn); err == nil {
		t.Error("Migrate pada skema dirty harus gagal")
	}
}

func TestMigrate_InvalidURL(t *testing.T) {
	for _, dsn := range []string{"bukan-url", "postgres://u:p@127.0.0.1:1/x?sslmode=disable&connect_timeout=1"} {
		if _, err := postgres.Migrate(dsn); err == nil {
			t.Errorf("Migrate(%q) harus error", dsn)
		}
		if _, err := postgres.SchemaVersion(dsn); err == nil {
			t.Errorf("SchemaVersion(%q) harus error", dsn)
		}
	}
}
