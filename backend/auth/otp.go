package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"strings"
)

const otpCodeLength = 6

var ErrInvalidEmail = errors.New("invalid email address")

func generateEnrollmentToken() (string, error) {
	return generateOpaqueToken()
}

func generateOpaqueToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", errors.New("generate opaque token")
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func decodeOpaqueToken(token string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != token {
		return nil, errors.New("invalid opaque token")
	}
	return raw, nil
}

func NormalizeEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 254 {
		return "", ErrInvalidEmail
	}

	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return "", ErrInvalidEmail
	}

	return strings.ToLower(email), nil
}

func generateOTP() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", errors.New("generate one-time code")
	}
	return fmt.Sprintf("%06d", value.Int64()), nil
}

func generateChallengeID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", errors.New("generate one-time challenge")
	}
	return hex.EncodeToString(value), nil
}

func challengeMAC(secret []byte, email, challengeID, code string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "otp-code-v1\x00%s\x00%s\x00%s", email, challengeID, code)
	return mac.Sum(nil)
}

func keyedDigest(secret []byte, purpose, value string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%s\x00%s", purpose, value)
	return hex.EncodeToString(mac.Sum(nil))
}

func encodeChallenge(challengeID string, mac []byte) string {
	return "v1:" + challengeID + ":" + hex.EncodeToString(mac)
}

func decodeChallenge(value string) (string, []byte, bool) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 || parts[0] != "v1" || len(parts[1]) != 32 {
		return "", nil, false
	}
	challengeID, err := hex.DecodeString(parts[1])
	if err != nil || len(challengeID) != 16 {
		return "", nil, false
	}
	mac, err := hex.DecodeString(parts[2])
	if err != nil || len(mac) != sha256.Size {
		return "", nil, false
	}
	return parts[1], mac, true
}

func isOTPCode(code string) bool {
	if len(code) != otpCodeLength {
		return false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}
