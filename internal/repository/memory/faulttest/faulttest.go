// Package faulttest menguji rollback operasi uang di SETIAP langkah transaksinya ("crash at every
// step"): percobaan ke-n menggagalkan panggilan repo ke-n di dalam tx, termasuk COMMIT (memory.Ledger.FailCall).
// Tidak menghafal daftar langkah — langkah baru di usecase otomatis ikut teruji.
package faulttest

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

// maxSteps: batas panggilan repo per operasi — melewatinya berarti op tidak pernah sukses (loop).
const maxSteps = 100

var errInjected = errors.New("faulttest: kegagalan suntikan")

// Run menjalankan op berulang dengan input yang sama; percobaan ke-n gagal di panggilan repo ke-n.
// Setiap percobaan yang gagal wajib:
//  1. meneruskan error suntikan (errors.Is), bukan menelan atau menggantinya;
//  2. meninggalkan seluruh isi Ledger identik dengan sebelum op (rollback total), termasuk total uang;
//  3. tanpa efek samping di luar tx (sideEffects tidak berubah, mis. sinyal worker webhook).
//
// Run berhenti saat op sukses tanpa fault terpicu — sekaligus bukti retry setelah kegagalan
// (reference sama) berhasil — dan mengembalikan jumlah langkah op (panggilan repo + COMMIT).
// Op wajib punya minimal minSteps langkah agar test tidak hijau tanpa menguji apa pun.
func Run(t *testing.T, l *memory.Ledger, minSteps int, op func() error, sideEffects func() int) int {
	t.Helper()
	before, effects := l.State(), sideEffects()
	defer l.FailCall(0, nil)

	for n := 1; n <= maxSteps; n++ {
		l.FailCall(n, errInjected)
		err := op()
		fired := l.FaultFired()
		switch {
		case err == nil && fired:
			t.Fatalf("langkah %d: kegagalan repo ditelan, op tetap sukses", n)
		case err == nil:
			if steps := n - 1; steps < minSteps {
				t.Fatalf("op hanya %d langkah, diharapkan ≥ %d — fault tidak menjangkau tx?", steps, minSteps)
			}
			return n - 1
		case !fired:
			t.Fatalf("langkah %d: op gagal sebelum fault terpicu: %v", n, err)
		case !errors.Is(err, errInjected):
			t.Fatalf("langkah %d: error suntikan tidak diteruskan, didapat: %v", n, err)
		}
		if after := l.State(); !reflect.DeepEqual(before, after) {
			t.Fatalf("langkah %d: rollback tidak total — %s", n, diff(before, after))
		}
		if got := sideEffects(); got != effects {
			t.Fatalf("langkah %d: efek samping %d → %d walau tx gagal", n, effects, got)
		}
	}
	t.Fatalf("op belum sukses setelah %d langkah", maxSteps)
	return 0
}

// diff menyebut bagian State yang berubah; total uang dicantumkan agar kebocoran uang terbaca jelas.
func diff(before, after memory.State) string {
	var changed []string
	bv, av := reflect.ValueOf(before), reflect.ValueOf(after)
	for i := range bv.NumField() {
		if !reflect.DeepEqual(bv.Field(i).Interface(), av.Field(i).Interface()) {
			changed = append(changed, bv.Type().Field(i).Name)
		}
	}
	return fmt.Sprintf("berubah: %v, total uang %s → %s", changed, total(before), total(after))
}

func total(s memory.State) domain.Money {
	var sum domain.Money
	for _, w := range s.Wallets {
		sum += w.Balance
	}
	for _, m := range s.Merchants {
		sum += m.Balance
	}
	return sum
}
