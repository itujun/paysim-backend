package callbackurl

import (
	"errors"
	"strings"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestValidate(t *testing.T) {
	long := "https://toko.id/" + strings.Repeat("a", MaxLen-len("https://toko.id/"))
	cases := []struct {
		raw          string
		requireHTTPS bool
		ok           bool
	}{
		{"https://toko.id/webhook", true, true},
		{"http://localhost:9000/hook", false, true},
		{long, true, true},
		{long + "a", true, false},
		{"http://toko.id/x", true, false},
		{"", false, false},
		{"/webhook", false, false},
		{"toko.id/webhook", false, false},
		{"ftp://toko.id/x", false, false},
		{"https://u:p@toko.id/x", false, false},
		{"https://u@toko.id/x", false, false},
		{"https://", false, false},
		{"https://toko.id/%zz", false, false},
	}
	for _, tc := range cases {
		err := Validate(tc.raw, tc.requireHTTPS)
		if tc.ok != (err == nil) {
			t.Errorf("Validate(%.40q, https=%v) = %v; want ok=%v", tc.raw, tc.requireHTTPS, err, tc.ok)
		}
		var ve *domain.ValidationError
		if err != nil && (!errors.As(err, &ve) || ve.Field != "callback_url") {
			t.Errorf("Validate(%.40q): err = %v; want ValidationError callback_url", tc.raw, err)
		}
	}
}
