#!/usr/bin/env bash
# Coverage gabungan unit + integration per paket (T4.1), dengan ambang minimum per paket (ratchet).
# -coverpkg: baris yang dijalankan test paket LAIN ikut terhitung (repo postgres diuji suite di
# usecase/*). Tanpa itu angka per paket menyesatkan (postgres terlihat 5%, total 46%).
#
#   make coverage                         # jalankan test + periksa ambang
#   ./scripts/coverage.sh coverage.out    # periksa profile yang sudah ada
#
# Gagal bila: paket di bawah ambang, paket tanpa entri di THRESHOLDS (paket baru wajib diputuskan
# ambangnya — pola sama dengan routePolicy), atau entri untuk paket yang sudah tidak ada.
#
# Ambang = coverage saat ditetapkan, dibulatkan ke bawah (hasil terbukti deterministik antar run).
# Naikkan ambang saat coverage naik; jangan turunkan tanpa alasan di commit. 100% bukan tujuan:
# yang sengaja tidak dites (guard invarian "mustahil kecuali data rusak", propagasi error baca di
# luar tx) dicatat di docs/progress.md, bukan dikejar dengan test yang tidak memeriksa apa pun.
set -euo pipefail
cd "$(dirname "$0")/.."

MODULE=$(go list -m)
# Di luar hitungan: kode generate sqlc, helper test (*test, pgtest), dan cmd/* (wiring, diuji e2e).
mapfile -t PKGS < <(go list ./internal/... ./pkg/... | grep -v -E '/sqlcgen$|test$')

# paket (relatif modul) | ambang % [| alasan bila ambang rendah]
THRESHOLDS=(
	"internal/apidocs|100"
	"internal/config|100"
	"internal/domain|96"
	"internal/external/midtrans|93"
	"internal/external/webhookhttp|91"
	"internal/handler/http|88"
	"internal/handler/http/response|100"
	"internal/middleware|96"
	"internal/observability|99"
	"internal/repository/memory|91"
	"internal/repository/postgres|85"
	"internal/repository/redis|84"
	"internal/usecase/admin|89"
	"internal/usecase/apikey|100"
	"internal/usecase/auth|99"
	"internal/usecase/callbackurl|100"
	"internal/usecase/keyset|100"
	"internal/usecase/merchant|88"
	"internal/usecase/payment|92"
	"internal/usecase/refund|92"
	"internal/usecase/wallet|94"
	"internal/usecase/webhook|84"
	"internal/usecase/webhooksecret|83"
	"internal/worker|100"
	"pkg/accesstoken|94"
	"pkg/logger|0|konstruksi zap dari config; dijalankan setiap startup server"
	"pkg/password|100"
	"pkg/randtoken|100"
	"pkg/secretbox|86"
	"pkg/webhooksig|100"
)

PROFILE=${1:-}
if [[ -z $PROFILE ]]; then
	PROFILE=coverage.out
	go test -tags integration -race -count=1 -timeout 7m \
		-coverpkg="$(IFS=,; echo "${PKGS[*]}")" -coverprofile="$PROFILE" ./...
fi

# Satu blok muncul sekali per binary test: tercakup bila tercakup di salah satunya.
declare -A COVERED TOTAL
while read -r pkg covered total; do
	COVERED[$pkg]=$covered TOTAL[$pkg]=$total
done < <(awk 'NR > 1 { n[$1] = $2; if ($3 > 0) hit[$1] = 1 }
	END { for (k in n) { split(k, a, ":"); p = a[1]; sub(/\/[^\/]+$/, "", p); t[p] += n[k]; if (k in hit) c[p] += n[k] }
	      for (p in t) print p, c[p] + 0, t[p] }' "$PROFILE")

declare -A MIN
for row in "${THRESHOLDS[@]}"; do
	IFS='|' read -r pkg min _ <<<"$row"
	MIN[$pkg]=$min
done

fail=0
printf '%-36s %8s %7s\n' PAKET COVERAGE AMBANG
for full in "${PKGS[@]}"; do
	pkg=${full#"$MODULE"/}
	covered=${COVERED[$full]:-0} total=${TOTAL[$full]:-0}
	pct=$(awk -v c="$covered" -v t="$total" 'BEGIN { printf "%.1f", t ? 100 * c / t : 100 }')
	if [[ -z ${MIN[$pkg]:-} ]]; then
		printf '%-36s %7s%% %7s  ✗ tanpa ambang — tambahkan ke THRESHOLDS\n' "$pkg" "$pct" "-"
		fail=1
	elif awk -v p="$pct" -v m="${MIN[$pkg]}" 'BEGIN { exit !(p < m) }'; then
		printf '%-36s %7s%% %6s%%  ✗ di bawah ambang\n' "$pkg" "$pct" "${MIN[$pkg]}"
		fail=1
	else
		printf '%-36s %7s%% %6s%%\n' "$pkg" "$pct" "${MIN[$pkg]}"
	fi
	unset "MIN[$pkg]"
done
for pkg in "${!MIN[@]}"; do
	echo "✗ ambang untuk paket yang tidak ada: $pkg — hapus dari THRESHOLDS"
	fail=1
done
go tool cover -func="$PROFILE" | tail -1
exit $fail
