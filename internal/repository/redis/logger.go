package redis

import (
	"context"
	"fmt"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// SetLogger mengalihkan log internal go-redis (gagal dial, koneksi pool dibuang, dll.) dari
// package log bawaan Go ke zap — satu format JSON dengan log aplikasi. Global (API go-redis):
// panggil sekali saat startup, sebelum client dibuat.
func SetLogger(l *zap.Logger) {
	// Caller skip 2: zapLogging.Printf + pembungkus atomic go-redis → caller = lokasi di go-redis.
	goredis.SetLogger(zapLogging{l.With(zap.String("component", "go-redis")).WithOptions(zap.AddCallerSkip(2))})
}

type zapLogging struct{ l *zap.Logger }

// Printf: go-redis hanya mencatat kondisi tidak normal (reconnect, error pool) → WARN.
func (z zapLogging) Printf(_ context.Context, format string, v ...any) {
	z.l.Warn(fmt.Sprintf(format, v...))
}
