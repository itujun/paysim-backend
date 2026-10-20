package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func observed() (*zap.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zap.DebugLevel)
	return zap.New(core), logs
}

// recv menunggu ch tertutup/terisi dengan deadline — test gagal cepat, bukan menggantung.
func recv(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout menunggu: %s", what)
	}
}

// waitFor: polling ber-deadline (tanpa sleep tetap) sampai cond benar.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout menunggu: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRun_ImmediatelyThenEveryInterval_StopsOnCancel(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, log, Job{Name: "t", Interval: 10 * time.Millisecond, Timeout: time.Second, Run: func(context.Context) error {
			runs.Add(1)
			return nil
		}})
	}()
	waitFor(t, "putaran pertama langsung saat start", func() bool { return runs.Load() >= 1 })
	waitFor(t, "putaran berkala", func() bool { return runs.Load() >= 3 })
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run tidak berhenti setelah ctx batal")
	}
	after := runs.Load()
	time.Sleep(30 * time.Millisecond)
	if runs.Load() != after {
		t.Error("job tetap berjalan setelah Run kembali")
	}
}

func TestRun_FirstRunIsImmediate(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan struct{}, 1)
	go Run(ctx, log, Job{Name: "t", Interval: time.Hour, Timeout: time.Second, Run: func(context.Context) error {
		ran <- struct{}{}
		return nil
	}})
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("putaran pertama menunggu interval (1 jam)")
	}
}

// Shutdown sudah dimulai → tidak ada putaran baru. Di loop, ctx batal bersamaan dengan tick siap
// bisa memilih tick (select acak); ctx yang batal sejak awal menguji cabang itu secara deterministik.
func TestRun_NoRunAfterShutdownStarted(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var runs atomic.Int32
	Run(ctx, log, Job{Name: "t", Interval: time.Hour, Timeout: time.Second, Run: func(context.Context) error {
		runs.Add(1)
		return nil
	}})
	if n := runs.Load(); n != 0 {
		t.Fatalf("job dijalankan %d kali setelah ctx batal; want 0", n)
	}
}

func TestRun_WaitsForRunningJobOnShutdown(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var finished atomic.Bool
	go func() {
		defer close(done)
		Run(ctx, log, Job{Name: "t", Interval: time.Hour, Timeout: time.Hour, Run: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			<-release // putaran masih membereskan pekerjaan setelah shutdown diminta
			finished.Store(true)
			return ctx.Err()
		}})
	}()
	recv(t, "putaran pertama dimulai", started)
	cancel()
	select {
	case <-done:
		t.Fatal("Run kembali sebelum putaran yang berjalan selesai (pool DB bisa ditutup di tengah query)")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	recv(t, "Run kembali setelah putaran selesai", done)
	if !finished.Load() {
		t.Fatal("putaran tidak selesai")
	}
}

// Putaran lebih lama dari interval tidak boleh tumpang tindih (dua UPDATE batch serentak).
func TestRun_RunsNeverOverlap(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	var active, maxActive, runs atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, log, Job{Name: "t", Interval: time.Millisecond, Timeout: time.Second, Run: func(context.Context) error {
			n := active.Add(1)
			for {
				m := maxActive.Load()
				if n <= m || maxActive.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			active.Add(-1)
			runs.Add(1)
			return nil
		}})
	}()
	waitFor(t, "beberapa putaran", func() bool { return runs.Load() >= 4 })
	cancel()
	recv(t, "Run berhenti", done)
	if m := maxActive.Load(); m != 1 {
		t.Fatalf("putaran serentak maksimum = %d; want 1", m)
	}
}

func TestRun_ErrorLoggedAndRetried_TimeoutPerRun(t *testing.T) {
	log, logs := observed()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	var deadlineOK atomic.Bool
	go Run(ctx, log, Job{Name: "scan", Interval: 5 * time.Millisecond, Timeout: 50 * time.Millisecond, Run: func(ctx context.Context) error {
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= 50*time.Millisecond {
			deadlineOK.Store(true)
		}
		runs.Add(1)
		return errors.New("db mati")
	}})
	waitFor(t, "job diulang setelah error", func() bool { return runs.Load() >= 2 })
	cancel()
	waitFor(t, "log ERROR", func() bool {
		return logs.FilterMessage("worker run gagal").FilterLevelExact(zapcore.ErrorLevel).Len() >= 2
	})
	if !deadlineOK.Load() {
		t.Error("ctx putaran tanpa deadline Timeout")
	}
	entry := logs.FilterMessage("worker run gagal").All()[0]
	if entry.ContextMap()["job"] != "scan" {
		t.Errorf("log tanpa nama job: %v", entry.ContextMap())
	}
}

func TestRun_CancelDuringRunIsNotAnError(t *testing.T) {
	log, logs := observed()
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, log, Job{Name: "t", Interval: time.Hour, Timeout: time.Hour, Run: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}})
	}()
	recv(t, "putaran pertama dimulai", started)
	cancel()
	recv(t, "Run kembali setelah shutdown", done)
	if n := logs.FilterLevelExact(zapcore.ErrorLevel).Len(); n != 0 {
		t.Errorf("%d log ERROR saat shutdown; want 0", n)
	}
}

func TestRun_InvalidJobPanics(t *testing.T) {
	log, _ := observed()
	for name, job := range map[string]Job{
		"interval 0": {Name: "x", Timeout: time.Second, Run: func(context.Context) error { return nil }},
		"timeout 0":  {Name: "x", Interval: time.Second, Run: func(context.Context) error { return nil }},
		"tanpa Run":  {Name: "x", Interval: time.Second, Timeout: time.Second},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: tidak panic", name)
				}
			}()
			Run(context.Background(), log, job)
		}()
	}
}

type fakeExpirer struct {
	n   int
	err error
}

func (f fakeExpirer) ExpireDue(context.Context, int) (int, error) { return f.n, f.err }

func TestPaymentExpiry_LogsCountAndPassesError(t *testing.T) {
	log, logs := observed()
	job := PaymentExpiry(fakeExpirer{n: 4}, log, time.Minute, 500)
	if job.Timeout != 30*time.Second || job.Interval != time.Minute {
		t.Errorf("timeout/interval = %v/%v", job.Timeout, job.Interval)
	}
	if err := job.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := logs.FilterMessage("invoice kedaluwarsa ditandai expired").All(); len(e) != 1 || e[0].ContextMap()["count"] != int64(4) {
		t.Errorf("log count salah: %v", e)
	}
	// Tidak ada yang kedaluwarsa → tanpa log (scanner tiap menit tidak membanjiri log).
	if err := PaymentExpiry(fakeExpirer{}, log, time.Minute, 500).Run(context.Background()); err != nil || logs.Len() != 1 {
		t.Errorf("err=%v, log=%d; want tanpa log tambahan", err, logs.Len())
	}
	boom := errors.New("x")
	if err := PaymentExpiry(fakeExpirer{n: 2, err: boom}, log, 5*time.Second, 1).Run(context.Background()); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
	if got := PaymentExpiry(fakeExpirer{}, log, 5*time.Second, 1).Timeout; got != 5*time.Second {
		t.Errorf("timeout interval pendek = %v; want = interval", got)
	}
}
