// Command migrate menerapkan migrasi skema ter-embed (db.Migrations) — langkah deploy satu kali
// SEBELUM versi API baru dinyalakan, dari image yang sama (versi skema = versi kode).
//
//	paysim-migrate          # = up
//	paysim-migrate up       # terapkan migrasi yang belum ada; sudah mutakhir → sukses
//	paysim-migrate version  # cetak versi skema saat ini
//
// Hanya butuh DATABASE_URL. Gagal → exit 1 dan deploy wajib berhenti (API lama tetap melayani).
// Migrasi wajib kompatibel mundur (expand → contract): API versi sebelumnya harus tetap berjalan
// di atas skema baru. Rollback skema = migrasi maju baru, bukan `down` di production.
package main

import (
	"fmt"
	"os"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "up"
	if len(args) > 0 {
		cmd = args[0]
	}
	pg, err := config.LoadPostgres()
	if err != nil {
		return err
	}
	switch cmd {
	case "up":
		v, err := postgres.Migrate(pg.URL)
		if err != nil {
			return err
		}
		fmt.Printf("skema mutakhir di versi %d\n", v)
	case "version":
		v, err := postgres.SchemaVersion(pg.URL)
		if err != nil {
			return err
		}
		fmt.Println(v)
	default:
		return fmt.Errorf("perintah %q tidak dikenal (up | version)", cmd)
	}
	return nil
}
