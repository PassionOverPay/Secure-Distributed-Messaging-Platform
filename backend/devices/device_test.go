package devices

import (
	"bytes"
	"testing"
)

func TestNormalizeRegistrationValidatesFields(t *testing.T) {
	validKey := bytes.Repeat([]byte{1}, 32)
	valid := Registration{
		Name:              "  phone  ",
		IdentityKeyPublic: validKey,
		RegistrationID:    1,
	}
	normalized, err := NormalizeRegistration(valid)
	if err != nil {
		t.Fatalf("NormalizeRegistration() rejected valid input: %v", err)
	}
	if normalized.Name != "phone" || !bytes.Equal(normalized.IdentityKeyPublic, validKey) {
		t.Fatal("NormalizeRegistration() did not normalize the device name")
	}

	tests := []struct {
		name         string
		registration Registration
	}{
		{
			name: "empty name",
			registration: Registration{
				Name: " \t ", IdentityKeyPublic: validKey, RegistrationID: 1,
			},
		},
		{
			name: "oversized name",
			registration: Registration{
				Name:              string(bytes.Repeat([]byte("a"), MaxDeviceNameBytes+1)),
				IdentityKeyPublic: validKey, RegistrationID: 1,
			},
		},
		{
			name: "control character in name",
			registration: Registration{
				Name: "device\nname", IdentityKeyPublic: validKey, RegistrationID: 1,
			},
		},
		{
			name: "wrong public key length",
			registration: Registration{
				Name: "phone", IdentityKeyPublic: validKey[:31], RegistrationID: 1,
			},
		},
		{
			name: "non-positive registration ID",
			registration: Registration{
				Name: "phone", IdentityKeyPublic: validKey, RegistrationID: 0,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NormalizeRegistration(test.registration); err != ErrInvalidRegistration {
				t.Fatalf("NormalizeRegistration() error = %v, want invalid registration", err)
			}
		})
	}
}
