package randtoken

import (
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	a, b := New("psk_sb_"), New("psk_sb_")
	if a == b {
		t.Fatal("token harus unik")
	}
	if !strings.HasPrefix(a, "psk_sb_") || len(a) != len("psk_sb_")+43 { // 32 byte → 43 char base64url
		t.Fatalf("format token salah: %q (len %d)", a, len(a))
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("token harus URL-safe tanpa padding: %q", a)
	}
}

func TestHash(t *testing.T) {
	// Vektor uji SHA-256 standar untuk "abc".
	if got := Hash("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("Hash(abc) = %s", got)
	}
}
