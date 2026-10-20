package apikey

import (
	"strings"
	"testing"

	"github.com/itujun/paysim-backend/pkg/randtoken"
)

func TestNew(t *testing.T) {
	a, ha := New()
	b, _ := New()
	if !strings.HasPrefix(a, Prefix) || a == b || ha != randtoken.Hash(a) || ha == a {
		t.Fatalf("key %q hash %q", a, ha)
	}
}
