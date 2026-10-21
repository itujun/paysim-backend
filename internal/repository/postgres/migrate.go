package postgres

import (
	"errors"
	"fmt"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5" // driver pgx5://
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/itujun/paysim-backend/db"
)

// Migrate menerapkan semua migrasi ter-embed (db.Migrations) yang belum diterapkan. Aman
// dijalankan serentak: golang-migrate memegang advisory lock Postgres selama migrasi. Sudah
// mutakhir → nil. Mengembalikan versi skema setelahnya.
func Migrate(databaseURL string) (uint, error) {
	m, err := newMigrator(databaseURL)
	if err != nil {
		return 0, err
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return 0, fmt.Errorf("postgres: migrate up: %w", err)
	}
	return schemaVersion(m)
}

// SchemaVersion: versi migrasi terakhir yang diterapkan (0 = belum ada). Dirty = migrasi
// sebelumnya gagal di tengah → error (perlu perbaikan manual sebelum deploy berikutnya).
func SchemaVersion(databaseURL string) (uint, error) {
	m, err := newMigrator(databaseURL)
	if err != nil {
		return 0, err
	}
	defer func() { _, _ = m.Close() }()
	return schemaVersion(m)
}

func schemaVersion(m *migrate.Migrate) (uint, error) {
	v, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("postgres: baca versi skema: %w", err)
	case dirty:
		return v, fmt.Errorf("postgres: skema versi %d dirty (migrasi gagal di tengah) — perbaiki manual lalu force versi", v)
	}
	return v, nil
}

func newMigrator(databaseURL string) (*migrate.Migrate, error) {
	src, err := iofs.New(db.Migrations, "migrations")
	if err != nil {
		return nil, fmt.Errorf("postgres: sumber migrasi: %w", err)
	}
	// Driver pgx5 golang-migrate memakai skema URL pgx5:// (DATABASE_URL = postgres(ql)://).
	_, rest, ok := strings.Cut(databaseURL, "://")
	if !ok {
		return nil, errors.New("postgres: DATABASE_URL harus berbentuk postgres://…")
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, "pgx5://"+rest)
	if err != nil {
		return nil, fmt.Errorf("postgres: init migrate: %w", err)
	}
	return m, nil
}
