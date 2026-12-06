package auth

import (
	"crypto/hmac"
	"encoding/hex"
	"testing"
)

func TestGenerateOTPProducesSixNumericDigits(t *testing.T) {
	for range 100 {
		code, err := generateOTP()
		if err != nil {
			t.Fatal("generateOTP() failed")
		}
		if !isOTPCode(code) {
			t.Fatal("generateOTP() returned a code with an invalid format")
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	normalized, err := NormalizeEmail("  Alice.Example@Example.COM ")
	if err != nil {
		t.Fatal("NormalizeEmail() rejected a valid address")
	}
	if normalized != "alice.example@example.com" {
		t.Fatalf("normalized email = %q, want lowercase trimmed address", normalized)
	}

	for _, invalid := range []string{"", "not-an-email", "Alice <alice@example.com>"} {
		if _, err := NormalizeEmail(invalid); err == nil {
			t.Fatalf("NormalizeEmail(%q) error = nil, want invalid email", invalid)
		}
	}
}

func TestChallengeMACIsBoundToCodeAndChallenge(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	first := challengeMAC(secret, "alice@example.com", "challenge-a", "012345")
	same := challengeMAC(secret, "alice@example.com", "challenge-a", "012345")
	changedCode := challengeMAC(secret, "alice@example.com", "challenge-a", "012346")
	changedChallenge := challengeMAC(secret, "alice@example.com", "challenge-b", "012345")

	if !hmac.Equal(first, same) {
		t.Fatal("identical challenge inputs produced different MACs")
	}
	if hmac.Equal(first, changedCode) || hmac.Equal(first, changedChallenge) {
		t.Fatal("challenge MAC did not bind the code and challenge ID")
	}

	record := encodeChallenge("0123456789abcdef0123456789abcdef", first)
	challengeID, decodedMAC, valid := decodeChallenge(record)
	if !valid || challengeID != "0123456789abcdef0123456789abcdef" || !hmac.Equal(first, decodedMAC) {
		t.Fatal("challenge record did not round-trip")
	}
	if _, err := hex.DecodeString(challengeID); err != nil {
		t.Fatal("challenge ID was not hexadecimal")
	}
}
