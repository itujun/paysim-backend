// Package db menyimpan migrasi SQL ter-embed: satu sumber untuk binary paysim-migrate (image
// production) dan pgtest (integration test) — skema yang diuji = skema yang dideploy.
package db

import "embed"

// Migrations: file golang-migrate (NNNNNN_nama.up.sql / .down.sql) di bawah "migrations/".
//
//go:embed migrations/*.sql
var Migrations embed.FS
