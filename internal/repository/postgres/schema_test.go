package postgres

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
)

// checkInValues mengambil daftar nilai `CHECK (<column> IN ('a', 'b', ...))` dari file migrasi.
func checkInValues(t *testing.T, migration, column string) []string {
	t.Helper()
	sql, err := os.ReadFile("../../../db/migrations/" + migration)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)CHECK\s*\(\s*` + column + `\s+IN\s*\(([^)]*)\)`).FindSubmatch(sql)
	if m == nil {
		t.Fatalf("CHECK (%s IN (...)) tidak ditemukan di %s", column, migration)
	}
	var vals []string
	for _, v := range regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(m[1], -1) {
		vals = append(vals, string(v[1]))
	}
	slices.Sort(vals)
	return vals
}

func asStrings[T ~string](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = string(x)
	}
	slices.Sort(out)
	return out
}

// Konstanta domain yang disimpan sebagai TEXT + CHECK harus identik dengan constraint-nya:
// konstanta yang hilang/salah eja baru ketahuan saat INSERT di produksi.
func TestDomainEnumsMatchCheckConstraints(t *testing.T) {
	cases := []struct {
		migration, column string
		domain            []string
	}{
		{"000006_create_transactions.up.sql", "type", asStrings(domain.TransactionTypes())},
		{"000007_create_topups.up.sql", "status", asStrings(domain.TopupStatuses())},
		{"000008_add_topups_source.up.sql", "source", asStrings(domain.TopupSources())},
		{"000009_create_payment_requests.up.sql", "status", asStrings(domain.PaymentStatuses())},
		{"000011_create_webhook_logs.up.sql", "event_type", asStrings(domain.WebhookEventTypes())},
		{"000011_create_webhook_logs.up.sql", "status", asStrings(domain.WebhookStatuses())},
		{"000012_create_refunds.up.sql", "status", asStrings(domain.RefundStatuses())},
		{"000012_create_refunds.up.sql", "failure_code", asStrings([]domain.RefundFailureCode{domain.RefundInsufficientMerchantBalance, domain.RefundWalletBalanceLimit})},
		{"000001_create_users.up.sql", "role", asStrings([]domain.Role{domain.RoleUser, domain.RoleMerchant, domain.RoleAdmin})},
	}
	for _, tc := range cases {
		if got := checkInValues(t, tc.migration, tc.column); !slices.Equal(got, tc.domain) {
			t.Errorf("%s CHECK %s = %v; domain = %v", tc.migration, tc.column, got, tc.domain)
		}
	}
}
