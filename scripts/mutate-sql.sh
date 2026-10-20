#!/usr/bin/env bash
# Mutation test SQL (T1.18): rusak satu query → sqlc generate → jalankan integration test yang
# WAJIB menangkapnya → kembalikan lewat git. Membuktikan setiap lock/aturan SQL kritis dijaga test
# di PostgreSQL asli, dan bisa diulang setiap kali query berubah. Tidak dijalankan di CI (lambat:
# satu container per mutasi). File SQL & sqlcgen dicadangkan dari working tree (tar) dan
# dipulihkan setelah setiap mutasi — perubahan yang belum di-commit ikut diuji, tidak hilang.
#
#   make mutate-sql                    # semua mutasi
#   make mutate-sql only=wallet-lock   # satu mutasi (nama di tabel MUTATIONS)
#
# Hasil: TERTANGKAP (test gagal = benar), LOLOS (test tetap hijau = celah), TIDAK-BERLAKU (pola
# tidak cocok — query berubah, perbarui tabel), TANPA-TEST (regex -run tidak cocok test apa pun),
# INVALID (sqlc/compile gagal), EKUIVALEN (mutasi bertanda equiv tetap hijau — sesuai harapan).
# Exit 1 bila ada hasil selain TERTANGKAP/EKUIVALEN. Mutasi equiv yang ternyata TERTANGKAP juga
# lolos (tidak merugikan), tetapi diberi catatan agar tabel/komentarnya diperbarui.
set -euo pipefail
cd "$(dirname "$0")/.."

GUARDED=(db/queries internal/repository/postgres/sqlcgen)
PKG=./internal/repository/postgres/
SQLC=${SQLC:-go tool sqlc}
ONLY=${1:-}

# nama | file | substitusi perl (-0: seluruh file) | regex `go test -run` yang wajib gagal (tanpa
# '|' — pemisah kolom) [| equiv] — equivalent mutant: perilaku teramati identik, test diharapkan TETAP hijau. Tetap
# dijalankan agar status "ekuivalen" terbukti ulang setiap query berubah, bukan sekadar klaim.
MUTATIONS=(
	"wallet-lock|db/queries/wallets.sql|s/\nFOR NO KEY UPDATE OF w;/;/|TestWalletRepoContract_Postgres/lock_wallet"
	"wallet-for-update|db/queries/wallets.sql|s/\nFOR NO KEY UPDATE OF w;/\nFOR UPDATE OF w;/|TestLockByIDs_NotBlockedByChildInsert"
	"wallet-order-desc|db/queries/wallets.sql|s/ORDER BY w\.id\nFOR/ORDER BY w.id DESC\nFOR/|TestWalletRepoContract_Postgres/LockByIDs_urut"
	"wallet-order-hilang|db/queries/wallets.sql|s/ORDER BY w\.id\nFOR/FOR/|TestLockByIDs_OrderIsWalletIDNotPlan"
	"topup-lock|db/queries/topups.sql|s/WHERE order_id = \\\$1 FOR NO KEY UPDATE;/WHERE order_id = \\\$1;/|TestTopupSuite_Postgres/lock_top-up"
	"ledger-now|db/queries/transactions.sql|s/clock_timestamp\(\)\);/now());/|TestWalletRepoContract_Postgres/created_at"
	"user-lock-by-token|db/queries/refresh_tokens.sql|s/token_hash = \\\$1\)\nFOR NO KEY UPDATE;/token_hash = \\\$1);/|TestLogoutVsRotate_Postgres/logout\$"
	"user-lock-by-id|db/queries/refresh_tokens.sql|s/WHERE id = \\\$1 FOR NO KEY UPDATE;/WHERE id = \\\$1;/|TestLogoutVsRotate_Postgres/logout-all"
	# Status pemilik merchant wajib dari JOIN users (bukan konstanta): API key akun nonaktif → 403.
	"merchant-owner-active|db/queries/merchants.sql|s/u\.is_active AS owner_active\nFROM merchants m JOIN users u ON u\.id = m\.user_id\nWHERE m\.api_key_hash/true AS owner_active\nFROM merchants m JOIN users u ON u.id = m.user_id\nWHERE m.api_key_hash/|TestPaymentRepoContract_Postgres/merchant_dibaca"
	"merchant-by-user-owner|db/queries/merchants.sql|s/u\.is_active AS owner_active\nFROM merchants m JOIN users u ON u\.id = m\.user_id\nWHERE m\.user_id/true AS owner_active\nFROM merchants m JOIN users u ON u.id = m.user_id\nWHERE m.user_id/|TestPaymentRepoContract_Postgres/merchant_dibaca"
	# Scanner auto-expire (T2.3): tidak menunggu baris yang dikunci checkout, batas inklusif,
	# paling lama lewat dulu, hanya pending yang dihitung di batch.
	"payment-expire-skip-locked|db/queries/payment_requests.sql|s/FOR NO KEY UPDATE SKIP LOCKED/FOR NO KEY UPDATE/|TestExpireDue_SkipsLockedRows_Postgres"
	"payment-expire-boundary|db/queries/payment_requests.sql|s/expires_at <= \@now/expires_at < \@now/|TestPaymentRepoContract_Postgres/ExpireDue"
	"payment-expire-order|db/queries/payment_requests.sql|s/\n    ORDER BY expires_at//|TestExpireDue_OrderIsExpiresAtNotPlan_Postgres"
	"payment-expire-inner-status|db/queries/payment_requests.sql|s/WHERE status = 'pending' AND expires_at/WHERE expires_at/|TestPaymentRepoContract_Postgres/ExpireDue"
	# Checkout (T2.4): invoice dikunci (satu pembayar menang), saldo merchant dikunci (credit
	# serentak tidak hilang).
	"payment-lock|db/queries/payment_requests.sql|s/WHERE id = \\\$1 FOR NO KEY UPDATE;/WHERE id = \\\$1;/|TestCheckoutSuite_Postgres/20_user"
	"merchant-lock|db/queries/merchants.sql|s/\nFOR NO KEY UPDATE OF m;/;/|TestCheckoutSuite_Postgres/20_invoice"
	# Outbox webhook (T2.7–T2.8): klaim tidak menunggu baris terkunci, lease menyembunyikan event,
	# attempt_count = token percobaan, hasil basi tidak menimpa, hanya event jatuh tempo.
	# Refund (T2.9–T2.11): backstop Idempotency-Key hanya menemukan refund dengan reference yang sama.
	"refund-backstop-ref|db/queries/refunds.sql|s/WHERE reference_id = \\\$1;/WHERE reference_id = \\\$1 OR true;/|TestRefundSuite_Postgres"
	# Lock invoice di refund: 20 refund serentak satu invoice → satu sukses (bukan 500 dari UNIQUE).
	"payment-lock-refund|db/queries/payment_requests.sql|s/WHERE id = \\\$1 FOR NO KEY UPDATE;/WHERE id = \\\$1;/|TestRefundSuite_Postgres/20_refund"
	# Daftar invoice merchant (T3.7): keyset eksklusif, pemecah seri id, filter pemilik, event terbaru.
	"merchant-list-cursor-inklusif|db/queries/payment_requests.sql|s/\(p\.created_at, p\.id\) < \(/(p.created_at, p.id) <= (/|TestPaymentRepoContract_Postgres/ListForMerchant"
	"merchant-list-tanpa-pemecah|db/queries/payment_requests.sql|s/ORDER BY p\.created_at DESC, p\.id DESC/ORDER BY p.created_at DESC/|TestPaymentRepoContract_Postgres/ListForMerchant"
	"merchant-list-tanpa-pemilik|db/queries/payment_requests.sql|s/WHERE p\.merchant_id = \@merchant_id\n  AND/WHERE (p.merchant_id = \@merchant_id OR true)\n  AND/|TestPaymentRepoContract_Postgres/ListForMerchant"
	"merchant-list-event-terlama|db/queries/payment_requests.sql|s/ORDER BY w\.created_at DESC, w\.id DESC/ORDER BY w.created_at, w.id/|TestWebhookRepoContract_Postgres/daftar"
	"webhook-claim-skip-locked|db/queries/webhook_logs.sql|s/FOR NO KEY UPDATE SKIP LOCKED/FOR NO KEY UPDATE/|TestClaimDue_SkipsLockedRows_Postgres"
	"webhook-claim-lease|db/queries/webhook_logs.sql|s/next_retry_at = \@lease_until::timestamptz/next_retry_at = LEAST(\@lease_until::timestamptz, \@now::timestamptz)/|TestWebhookRepoContract_Postgres/klaim"
	"webhook-claim-attempt|db/queries/webhook_logs.sql|s/attempt_count = w\.attempt_count \+ 1/attempt_count = w.attempt_count/|TestWebhookRepoContract_Postgres"
	"webhook-save-guard|db/queries/webhook_logs.sql|s/ AND attempt_count = \@attempt_count;/ AND (attempt_count = \@attempt_count OR true);/|TestWebhookRepoContract_Postgres/SaveResult"
	"webhook-claim-due|db/queries/webhook_logs.sql|s/AND next_retry_at <= \@now::timestamptz//|TestWebhookRepoContract_Postgres"
	# Panel admin (T3.10): retry hanya event failed & attempt_count (token lease) tidak di-reset,
	# keyset/rentang eksklusif, pemilik ledger merchant ikut (COALESCE), filter role & status.
	"admin-retry-status|db/queries/admin.sql|s/WHERE id = \@id AND status = 'failed'/WHERE id = \@id/|TestAdminRepoContract_Postgres/ListWebhooks"
	"admin-retry-reset-attempt|db/queries/admin.sql|s/SET status = 'retrying', next_retry_at/SET status = 'retrying', attempt_count = 0, next_retry_at/|TestAdminRepoContract_Postgres/ListWebhooks"
	"admin-tx-cursor-inklusif|db/queries/admin.sql|s/\(t\.created_at, t\.id\) < \(/(t.created_at, t.id) <= (/|TestAdminRepoContract_Postgres/ListTransactions"
	"admin-tx-to-inklusif|db/queries/admin.sql|s/t\.created_at < sqlc\.narg\(to_time\)/t.created_at <= sqlc.narg(to_time)/|TestAdminRepoContract_Postgres/ListTransactions"
	"admin-tx-owner-merchant|db/queries/admin.sql|s/COALESCE\(w\.user_id, m\.user_id\)/w.user_id/|TestAdminRepoContract_Postgres/ListTransactions"
	"admin-webhook-status|db/queries/admin.sql|s/\(sqlc\.narg\(status\)::text IS NULL OR w\.status = sqlc\.narg\(status\)\)/(sqlc.narg(status)::text IS NULL OR true)/|TestAdminRepoContract_Postgres/ListWebhooks"
	"account-role|db/queries/users.sql|s/OR u\.role = sqlc\.narg\(role\)\)/OR true)/|TestAccountRepoContract_Postgres/ListAccounts"
	"account-cursor-inklusif|db/queries/users.sql|s/\(u\.created_at, u\.id\) < \(/(u.created_at, u.id) <= (/|TestAccountRepoContract_Postgres/ListAccounts"
	# Pengaturan merchant (US5.3): UPDATE per baris; riwayat refund (US5.4): filter merchant,
	# keyset eksklusif, filter status.
	"merchant-apikey-semua|db/queries/merchants.sql|s/UPDATE merchants SET api_key_hash = \\\$2, updated_at = now\\(\\) WHERE id = \\\$1;/UPDATE merchants SET api_key_hash = \\\$2, updated_at = now() WHERE id = \\\$1 OR true;/|TestPaymentRepoContract_Postgres/API_key"
	"merchant-callback-semua|db/queries/merchants.sql|s/UPDATE merchants SET callback_url = \\\$2, updated_at = now\\(\\) WHERE id = \\\$1;/UPDATE merchants SET callback_url = \\\$2, updated_at = now() WHERE id = \\\$1 OR true;/|TestPaymentRepoContract_Postgres/API_key"
	"refund-list-tanpa-merchant|db/queries/refunds.sql|s/OR r\\.merchant_id = sqlc\\.narg\\(merchant_id\\)\\)/OR true OR r.merchant_id = sqlc.narg(merchant_id))/|TestRefundListContract_Postgres"
	"refund-list-cursor-inklusif|db/queries/refunds.sql|s/\\(r\\.processed_at, r\\.id\\) < \\(/(r.processed_at, r.id) <= (/|TestRefundListContract_Postgres"
	"refund-list-status|db/queries/refunds.sql|s/OR r\\.status = sqlc\\.narg\\(status\\)\\)/OR true OR r.status = sqlc.narg(status))/|TestRefundListContract_Postgres"
	# T4.1: transisi top-up di luar tx hanya dari pending (timeout Snap terlambat tidak boleh
	# menggagalkan top-up yang sudah dikredit); filter riwayat wallet dievaluasi di SQL.
	"topup-mark-failed-status|db/queries/topups.sql|s/WHERE id = \\\$1 AND status = 'pending';/WHERE id = \\\$1;/|TestWalletRepoContract_Postgres/AttachPayment"
	"topup-attach-status|db/queries/topups.sql|s/WHERE id = \@id AND status = 'pending';/WHERE id = \@id;/|TestWalletRepoContract_Postgres/AttachPayment"
	"history-type-diabaikan|db/queries/transactions.sql|s/OR t\\.type = ANY\\(\@types::text\\[\\]\\)\\)/OR true OR t.type = ANY(\@types::text[]))/|TestHistory_Postgres/filter_type"
	"history-from-eksklusif|db/queries/transactions.sql|s/t\\.created_at >= sqlc\\.narg\\(from_time\\)/t.created_at > sqlc.narg(from_time)/|TestHistory_Postgres/filter_type"
	"history-to-inklusif|db/queries/transactions.sql|s/t\\.created_at < sqlc\\.narg\\(to_time\\)/t.created_at <= sqlc.narg(to_time)/|TestHistory_Postgres/filter_type"
	# EKUIVALEN: ESCAPE '\' = escape default LIKE di Postgres; dipertahankan agar eksplisit (repo
	# meng-escape %, _ dan \ dengan backslash — dikunci contract "wildcard dicocokkan apa adanya").
	"account-like-escape|db/queries/users.sql|s/ LIKE \@email_pattern ESCAPE '\\\\'/ LIKE \@email_pattern/|TestAccountRepoContract_Postgres/ListAccounts|equiv"
	# EKUIVALEN: lock baris token (OF rt) di GetRefreshTokenWithOwnerForUpdate. Rotate sudah
	# mengunci baris users (LockUserByRefreshTokenHash) sebelum query ini, dan semua jalur yang
	# mengubah refresh_tokens (Rotate, logout, logout-all) mengambil lock users yang sama → rotasi
	# kedua dengan token sama sudah antre di users dan membaca revoked = true. Dipertahankan
	# sebagai lapisan kedua untuk jalur masa depan yang mengubah token tanpa lock users; bila
	# jalur seperti itu ditambah, test-nya harus membuat mutasi ini TERTANGKAP lalu hapus "equiv".
	# Regex Rotate_Postgres = TestRotate_Postgres + TestLogoutVsRotate_Postgres.
	"token-lock-of-rt|db/queries/refresh_tokens.sql|s/\nFOR NO KEY UPDATE OF rt;/;/|Rotate_Postgres|equiv"
)

logs=$(mktemp -d)
echo "mutate-sql: log di $logs"
tar -cf "$logs/orig.tar" "${GUARDED[@]}"
restore() {
	rm -rf "${GUARDED[@]}"
	tar -xf "$logs/orig.tar"
}
trap restore EXIT

# Baseline: tanpa mutasi semua harus hijau — kalau tidak (Docker mati, test rusak), setiap
# mutasi akan terbaca "TERTANGKAP" palsu.
if ! go test -tags integration -count=1 "$PKG" >"$logs/baseline.log" 2>&1; then
	echo "mutate-sql: baseline gagal tanpa mutasi — lihat $logs/baseline.log" >&2
	exit 2
fi

fail=0
printf '%-22s %s\n' MUTASI HASIL
for m in "${MUTATIONS[@]}"; do
	IFS='|' read -r name file expr run expect <<<"$m"
	[[ -n $ONLY && $ONLY != "$name" ]] && continue
	log="$logs/$name.log"

	# Dibandingkan dengan salinan sebelum mutasi (bukan git diff): query yang belum di-commit /
	# file baru yang belum di-track ikut bisa diuji.
	cp "$file" "$logs/before"
	perl -0pi -e "$expr" "$file"
	if cmp -s "$file" "$logs/before"; then
		result=TIDAK-BERLAKU
	elif ! { $SQLC generate && go vet -tags integration "$PKG"; } >"$log" 2>&1; then
		result=INVALID
	elif go test -tags integration -count=1 -run "$run" "$PKG" >>"$log" 2>&1; then
		# regex tidak mencocokkan test apa pun → hijau tanpa menguji apa-apa
		if grep -q "no tests to run" "$log"; then result=TANPA-TEST; else result=LOLOS; fi
	else
		result=TERTANGKAP
	fi
	restore

	note=
	if [[ $expect == equiv ]]; then
		case $result in
		LOLOS) result=EKUIVALEN ;;
		TERTANGKAP) note=" (ditandai equiv tetapi tertangkap — perbarui tabel)" ;;
		esac
	fi
	[[ $result == TERTANGKAP || $result == EKUIVALEN ]] || fail=1
	printf '%-22s %s%s\n' "$name" "$result" "$note"
done
exit $fail
