// Package memory berisi implementasi in-memory dari interface repository domain,
// untuk test tanpa database (unit test usecase & test alur HTTP end-to-end).
//
// Perilakunya mengikuti kontrak yang sama dengan repository Postgres — termasuk aturan
// domain (CheckUsable, Successor, RevokesSession, Debit/Credit, Transaction.Validate) —
// sehingga test yang lolos di sini menguji logika yang sama. Kesamaan perilaku wallet/ledger
// dikunci contract test di repository/repotest. Hal yang hanya bisa dibuktikan di Postgres
// asli (lock baris, isolasi transaksi) tetap diuji lewat integration test (T1.18).
// Aman dipakai konkuren.
package memory
