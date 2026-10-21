package redis

import (
	"context"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestSetLogger_GoRedisLogsGoToZap(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	SetLogger(zap.New(core))
	t.Cleanup(func() { SetLogger(zap.NewNop()) })

	zapLogging{zap.New(core).With(zap.String("component", "go-redis"))}.
		Printf(context.Background(), "redis: connection pool: failed to dial after %d attempts: %v", 5, "refused")

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log = %d entri; want 1", len(entries))
	}
	e := entries[0]
	if e.Level != zapcore.WarnLevel || e.Message != "redis: connection pool: failed to dial after 5 attempts: refused" ||
		e.ContextMap()["component"] != "go-redis" {
		t.Errorf("entri = %v %q %v", e.Level, e.Message, e.ContextMap())
	}
}
