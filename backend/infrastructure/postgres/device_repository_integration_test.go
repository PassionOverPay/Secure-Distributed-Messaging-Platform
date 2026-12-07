package postgres

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
)

func TestDeviceRepositoryBackfillsLegacyEncryptionKeyOnce(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	userID := newTestUUID(t, pool)
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO users (id, email) VALUES ($1, $2)
	`, userID, userID+"@example.test"); err != nil {
		t.Fatal("create test user:", err)
	}
	identityPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate test identity key:", err)
	}
	deviceID := newTestUUID(t, pool)
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO devices (
			id, user_id, device_name, identity_key_public, encryption_key_public, registration_id
		)
		VALUES ($1, $2, 'legacy device', $3, NULL, 77)
	`, deviceID, userID, identityPublic); err != nil {
		t.Fatal("create legacy device:", err)
	}

	firstEncryptionKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate first encryption key:", err)
	}
	registration := devices.Registration{
		Name:                "legacy device",
		IdentityKeyPublic:   identityPublic,
		EncryptionKeyPublic: firstEncryptionKey.PublicKey().Bytes(),
		RegistrationID:      77,
	}
	repository := NewDeviceRepository(pool)
	registered, err := repository.Register(context.Background(), userID, registration)
	if err != nil || registered.ID != deviceID ||
		string(registered.EncryptionKeyPublic) != string(registration.EncryptionKeyPublic) {
		t.Fatalf("backfilled registration = %+v, %v", registered, err)
	}
	if _, err := repository.Register(context.Background(), userID, registration); err != nil {
		t.Fatalf("idempotent registration failed: %v", err)
	}

	secondEncryptionKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate conflicting encryption key:", err)
	}
	registration.EncryptionKeyPublic = secondEncryptionKey.PublicKey().Bytes()
	if _, err := repository.Register(context.Background(), userID, registration); !errors.Is(err, devices.ErrRegistrationConflict) {
		t.Fatalf("changed encryption key registration error = %v, want %v",
			err, devices.ErrRegistrationConflict)
	}
}
