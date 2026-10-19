// Package worker berisi job latar belakang yang berjalan di proses yang sama dengan API
// (architecture Bagian 5): scanner auto-expire invoice (T2.3), lalu pool webhook (T2.7).
// Semua job terikat ke ctx utama dan berhenti saat shutdown.
package worker

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"
)

// Job dijalankan berkala oleh Run. Error dicatat lalu job dijalankan lagi di putaran berikutnya
// (gangguan DB sesaat tidak mematikan scanner).
type Job struct {
	Name     string
	Interval time.Duration
	// Timeout per putaran (ctx turunan ctx utama) — query yang menggantung tidak menahan putaran
	// berikutnya selamanya. Wajib > 0.
	Timeout time.Duration
	Run     func(ctx context.Context) error
	// Wake (opsional): sinyal untuk menjalankan putaran sekarang tanpa menunggu Interval
	// (mis. webhook baru masuk outbox). Putaran tetap tidak tumpang tindih.
	Wake <-chan struct{}
}

// Run menjalankan job sekali saat start, lalu setiap Interval sampai ctx batal. Putaran tidak
// pernah tumpang tindih: putaran yang lebih lama dari Interval menunda putaran berikutnya
// (time.Ticker membuang tick yang terlewat). Kembali setelah putaran yang sedang berjalan selesai.
func Run(ctx context.Context, log *zap.Logger, job Job) {
	if job.Interval <= 0 || job.Timeout <= 0 || job.Run == nil {
		panic("worker.Run: job " + job.Name + " tidak valid")
	}
	log = log.With(zap.String("job", job.Name))
	log.Info("worker started", zap.Duration("interval", job.Interval))
	defer log.Info("worker stopped")

	ticker := time.NewTicker(job.Interval)
	defer ticker.Stop()
	for {
		runOnce(ctx, log, job)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-job.Wake: // nil channel = tidak pernah siap
		}
	}
}

func runOnce(ctx context.Context, log *zap.Logger, job Job) {
	if ctx.Err() != nil {
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, job.Timeout)
	defer cancel()
	err := job.Run(runCtx)
	switch {
	case err == nil:
	case ctx.Err() != nil && errors.Is(err, context.Canceled):
		// Shutdown di tengah putaran: bukan gangguan.
	default:
		log.Error("worker run gagal", zap.Error(err))
	}
}
