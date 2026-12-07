package devices

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxDeviceNameBytes = 128

var (
	ErrInvalidRegistration  = errors.New("invalid device registration")
	ErrRegistrationConflict = errors.New("device registration conflict")
	ErrUserUnavailable      = errors.New("device owner unavailable")
)

type Registration struct {
	Name                string
	IdentityKeyPublic   []byte
	EncryptionKeyPublic []byte
	RegistrationID      int32
}

type Device struct {
	ID                  string
	UserID              string
	Name                string
	IdentityKeyPublic   []byte
	EncryptionKeyPublic []byte
	RegistrationID      int32
}

type Repository interface {
	Register(context.Context, string, Registration) (Device, error)
}

func NormalizeRegistration(registration Registration) (Registration, error) {
	if !utf8.ValidString(registration.Name) {
		return Registration{}, ErrInvalidRegistration
	}
	registration.Name = strings.TrimSpace(registration.Name)
	if len(registration.Name) == 0 || len(registration.Name) > MaxDeviceNameBytes {
		return Registration{}, ErrInvalidRegistration
	}
	for _, character := range registration.Name {
		if unicode.IsControl(character) {
			return Registration{}, ErrInvalidRegistration
		}
	}
	if len(registration.IdentityKeyPublic) != ed25519.PublicKeySize || registration.RegistrationID <= 0 {
		return Registration{}, ErrInvalidRegistration
	}
	if _, err := ecdh.P256().NewPublicKey(registration.EncryptionKeyPublic); err != nil {
		return Registration{}, ErrInvalidRegistration
	}

	registration.IdentityKeyPublic = append([]byte(nil), registration.IdentityKeyPublic...)
	registration.EncryptionKeyPublic = append([]byte(nil), registration.EncryptionKeyPublic...)
	return registration, nil
}
