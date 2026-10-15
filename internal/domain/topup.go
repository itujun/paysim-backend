package domain

// TopupStatus adalah status top-up Midtrans. Nilainya identik dengan CHECK constraint
// topups.status (dijaga test di repository/postgres).
type TopupStatus string

const (
	TopupPending TopupStatus = "pending"
	TopupSuccess TopupStatus = "success" // wallet sudah di-credit
	TopupFailed  TopupStatus = "failed"  // deny / cancel / failure dari Midtrans
	TopupExpired TopupStatus = "expired"
)

func TopupStatuses() []TopupStatus {
	return []TopupStatus{TopupPending, TopupSuccess, TopupFailed, TopupExpired}
}
