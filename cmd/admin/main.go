// Command admin membuat akun admin PaySim. Tidak ada endpoint register admin (sengaja): akun
// operator hanya dibuat oleh yang punya akses ke server/DB.
//
//	printf '%s\n' "$PASSWORD" | go run ./cmd/admin -email admin@paysim.id
//
// Password dibaca dari baris pertama stdin (tidak muncul di argumen proses / riwayat shell).
// Memakai konfigurasi yang sama dengan server (internal/config, .env saat dev).
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
	"github.com/itujun/paysim-backend/pkg/password"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "admin:", err)
		os.Exit(1)
	}
}

func run() error {
	email := flag.String("email", "", "email akun admin baru (wajib)")
	flag.Parse()
	if *email == "" {
		return errors.New("flag -email wajib diisi")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return errors.New(`password wajib lewat stdin, contoh: printf '%s\n' "$PASSWORD" | go run ./cmd/admin -email admin@paysim.id`)
	}
	pw := strings.TrimRight(line, "\r\n")

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, cfg.Postgres)
	if err != nil {
		return err
	}
	defer pool.Close()

	svc, err := auth.NewService(auth.Deps{
		Users:  postgres.NewUserRepository(pool),
		Admins: postgres.NewUserRepository(pool),
		Hasher: password.NewHasher(password.DefaultParams, 0),
		Tokens: accesstoken.NewManager(cfg.Auth.JWTSecret, cfg.Auth.JWTIssuer, cfg.Auth.AccessTTL),
	}, auth.Config{RefreshTTL: cfg.Auth.RefreshTTL})
	if err != nil {
		return err
	}
	u, err := svc.RegisterAdmin(ctx, *email, pw)
	if err != nil {
		return err
	}
	fmt.Printf("admin dibuat: %s (%s)\n", u.Email, u.ID)
	return nil
}
