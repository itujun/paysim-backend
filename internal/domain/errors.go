package domain

import (
	"errors"
	"fmt"
)

// Sentinel error yang dikembalikan repository. Usecase & handler memetakannya
// ke error bisnis / HTTP status tanpa perlu tahu detail database.
var (
	ErrNotFound           = errors.New("domain: data tidak ditemukan")
	ErrEmailAlreadyExists = errors.New("domain: email sudah terdaftar")
	// ErrWalletNotFound membungkus ErrNotFound: errors.Is cocok dengan keduanya.
	ErrWalletNotFound = fmt.Errorf("domain: wallet tidak ditemukan: %w", ErrNotFound)
)
