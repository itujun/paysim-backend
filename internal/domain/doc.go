// Package domain berisi entitas inti PaySim dan interface repository.
//
// Aturan: package ini tidak boleh bergantung pada HTTP, database, atau sqlc.
// Satu-satunya dependency luar yang diizinkan adalah github.com/google/uuid,
// karena hanya value type murni tanpa I/O.
package domain
