package domain

import "errors"

// Sentinel error yang dikembalikan repository. Usecase & handler memetakannya
// ke error bisnis / HTTP status tanpa perlu tahu detail database.
var (
	ErrNotFound           = errors.New("domain: data tidak ditemukan")
	ErrEmailAlreadyExists = errors.New("domain: email sudah terdaftar")
)
