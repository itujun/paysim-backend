#!/usr/bin/env bash
# Load/concurrency test (T4.3): k6 (loadtest/paysim.js) ke server sungguhan, lalu rekonsiliasi
# ledger ⇔ saldo di PostgreSQL untuk semua akun milik run ini — bukti independen dari API.
# Opsional: observasi metrik Prometheus (T4.4) selama jendela uji.
#
# Prasyarat server: ENABLE_SIMULATED_TOPUP=true, RATE_LIMIT_ENABLED=false, mis.
#   RATE_LIMIT_ENABLED=false docker compose up -d --build api
#
# Env: BASE_URL (default http://localhost:8080), PG_CONTAINER (paysim-postgres),
#      PROM_URL (http://localhost:9090; kosong = lewati observasi).
set -euo pipefail
cd "$(dirname "$0")/.."

BASE_URL=${BASE_URL:-http://localhost:8080}
PG_CONTAINER=${PG_CONTAINER:-paysim-postgres}
PROM_URL=${PROM_URL-http://localhost:9090}
RUN_ID=$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')
OUT=loadtest/results
mkdir -p "$OUT"

echo "== k6 (RUN_ID=$RUN_ID, $BASE_URL)"
start=$(date +%s)
k6_status=0
k6 run --quiet -e BASE_URL="$BASE_URL" -e RUN_ID="$RUN_ID" \
	--summary-export "$OUT/$RUN_ID-summary.json" loadtest/paysim.js 2>&1 | tee "$OUT/$RUN_ID-k6.log" || k6_status=$?
end=$(date +%s)

echo
echo "== Rekonsiliasi ledger ⇔ saldo (PostgreSQL, akun lt-$RUN_ID-*)"
psql() { docker exec -i "$PG_CONTAINER" psql -U paysim -d paysim -v ON_ERROR_STOP=1 -At "$@"; }
# Setiap baris = satu pelanggaran; kosong = lulus. Tipe kredit/debit = domain.TransactionType.Direction.
violations=$(psql -v run="lt-$RUN_ID-%" <<'SQL'
WITH acct AS (
	SELECT w.id AS wallet_id, NULL::uuid AS merchant_id, w.balance, u.email
	FROM wallets w JOIN users u ON u.id = w.user_id WHERE u.email LIKE :'run'
	UNION ALL
	SELECT NULL, m.id, m.balance, u.email
	FROM merchants m JOIN users u ON u.id = m.user_id WHERE u.email LIKE :'run'
), entry AS (
	SELECT a.email, a.balance, t.amount, t.balance_after, t.created_at, t.id,
	       CASE WHEN t.type IN ('topup','topup_simulated','transfer_in','refund_in','payment_in')
	            THEN t.amount ELSE -t.amount END AS signed
	FROM acct a JOIN transactions t
	  ON t.wallet_id = a.wallet_id OR t.merchant_id = a.merchant_id
), chain AS (
	SELECT email, balance, signed, balance_after,
	       lag(balance_after, 1, 0::numeric) OVER (PARTITION BY email ORDER BY created_at, id) AS prev,
	       row_number() OVER (PARTITION BY email ORDER BY created_at DESC, id DESC) AS from_last
	FROM entry
)
-- 1. saldo tersimpan = jumlah ledger
SELECT 'saldo≠Σledger ' || email || ': ' || balance || ' vs ' || sum(signed)
FROM entry GROUP BY email, balance HAVING balance <> sum(signed)
UNION ALL
-- 2. rantai balance_after: tiap entri = entri sebelumnya ± nominal (serial, tanpa lost update)
SELECT 'rantai putus ' || email || ': ' || prev || ' ± ' || signed || ' ≠ ' || balance_after
FROM chain WHERE prev + signed <> balance_after
UNION ALL
-- 3. snapshot terakhir = saldo tersimpan
SELECT 'snapshot≠saldo ' || email FROM chain WHERE from_last = 1 AND balance_after <> balance
UNION ALL
-- 4. tidak ada saldo negatif
SELECT 'saldo negatif ' || email FROM acct WHERE balance < 0
UNION ALL
-- 5. setiap transfer_out punya tepat satu transfer_in (reference sama, nominal sama, wallet lain)
SELECT 'transfer tanpa pasangan ' || o.reference_id
FROM transactions o JOIN acct a ON a.wallet_id = o.wallet_id
WHERE o.type = 'transfer_out' AND (
	SELECT count(*) FROM transactions i
	WHERE i.type = 'transfer_in' AND i.reference_id = o.reference_id
	  AND i.amount = o.amount AND i.wallet_id <> o.wallet_id) <> 1;
SQL
)
stats=$(psql -v run="lt-$RUN_ID-%" <<'SQL'
SELECT count(DISTINCT u.id) || ' akun, ' || count(t.id) || ' entri ledger'
FROM users u
LEFT JOIN wallets w ON w.user_id = u.id
LEFT JOIN merchants m ON m.user_id = u.id
LEFT JOIN transactions t ON t.wallet_id = w.id OR t.merchant_id = m.id
WHERE u.email LIKE :'run';
SQL
)
echo "$stats"
recon_status=0
if [[ -n "$violations" ]]; then
	echo "✗ pelanggaran:"; echo "$violations" | head -50; recon_status=1
else
	echo "✓ saldo = Σ ledger, rantai balance_after utuh, snapshot = saldo, tanpa saldo negatif, transfer berpasangan"
fi

if [[ -n "$PROM_URL" ]] && curl -sf "$PROM_URL/-/ready" >/dev/null 2>&1; then
	echo
	echo "== Observasi Prometheus (jendela uji $((end - start)) dtk; scrape 5 dtk)"
	sleep 6 # scrape terakhir setelah k6 selesai
	window="$((end - start + 10))s"
	q() {
		curl -s "$PROM_URL/api/v1/query" --data-urlencode "query=$1" --data-urlencode "time=$((end + 5))" |
			python3 -c 'import json,sys; r=json.load(sys.stdin)["data"]["result"]; print("%.1f ms" % (float(r[0]["value"][1])*1000) if r and r[0]["value"][1] not in ("NaN","+Inf") else "-")'
	}
	printf '  %-44s %s\n' \
		"p99 tunggu lock wallet (LockWalletsByIDs)" "$(q "histogram_quantile(0.99, sum by (le) (increase(paysim_db_query_duration_seconds_bucket{query=\"LockWalletsByIDs\"}[$window])))")" \
		"p99 tunggu lock invoice (LockPaymentRequest…)" "$(q "histogram_quantile(0.99, sum by (le) (increase(paysim_db_query_duration_seconds_bucket{query=~\"LockPaymentRequest.*\"}[$window])))")" \
		"p99 antre pool koneksi (acquire)" "$(q "histogram_quantile(0.99, sum by (le) (increase(paysim_db_pool_acquire_duration_seconds_bucket[$window])))")" \
		"p99 server POST /api/wallet/transfer" "$(q "histogram_quantile(0.99, sum by (le) (increase(paysim_http_request_duration_seconds_bucket{route=\"/api/wallet/transfer\"}[$window])))")"
fi

echo
echo "Hasil: k6 exit=$k6_status, rekonsiliasi exit=$recon_status — log & ringkasan di $OUT/$RUN_ID-*"
exit $((k6_status != 0 || recon_status != 0))
