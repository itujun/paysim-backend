package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRun_WakeRunsImmediately(t *testing.T) {
	log, _ := observed()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := NewSignal()
	var runs atomic.Int32
	go Run(ctx, log, Job{Name: "t", Interval: time.Hour, Timeout: time.Second, Wake: sig.C(), Run: func(context.Context) error {
		runs.Add(1)
		return nil
	}})
	waitFor(t, "putaran awal", func() bool { return runs.Load() == 1 })
	sig.Notify()
	waitFor(t, "putaran karena sinyal (tanpa menunggu interval 1 jam)", func() bool { return runs.Load() == 2 })
}

func TestSignal_NonBlockingAndCoalesced(t *testing.T) {
	sig := NewSignal()
	done := make(chan struct{})
	go func() {
		for range 100 {
			sig.Notify() // tidak boleh memblok walau tidak ada pembaca
		}
		close(done)
	}()
	recv(t, "Notify tidak memblok", done)
	<-sig.C()
	select {
	case <-sig.C():
		t.Fatal("100 sinyal tidak digabung menjadi satu")
	default:
	}
}

type fakeDeliverer struct{ n int }

func (f fakeDeliverer) DeliverDue(_ context.Context, limit, _ int) (int, error) {
	return min(f.n, limit), nil
}

func TestWebhookDispatch_FullBatchSchedulesNextRun(t *testing.T) {
	log, logs := observed()
	cfg := WebhookDispatchConfig{Interval: time.Minute, Workers: 3, Timeout: 30 * time.Second}

	sig := NewSignal()
	if err := WebhookDispatch(fakeDeliverer{n: 100}, log, sig, cfg).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sig.C():
	default:
		t.Fatal("batch penuh (6) tanpa sinyal putaran berikutnya — antrean menunggu interval")
	}
	if e := logs.FilterMessage("webhook diproses").All(); len(e) != 1 || e[0].ContextMap()["count"] != int64(6) {
		t.Errorf("log = %v", e)
	}

	sig2 := NewSignal()
	_ = WebhookDispatch(fakeDeliverer{n: 2}, log, sig2, cfg).Run(context.Background())
	select {
	case <-sig2.C():
		t.Fatal("batch tidak penuh tetap memicu putaran langsung")
	default:
	}
	_ = WebhookDispatch(fakeDeliverer{}, log, NewSignal(), cfg).Run(context.Background())
	if logs.FilterMessage("webhook diproses").Len() != 2 {
		t.Error("putaran tanpa event menulis log")
	}
}
