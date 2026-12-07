package postgres

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/conversations"
)

func TestConversationRepositoryPostgresIntegration(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	repository := NewConversationRepository(pool)
	service := conversations.NewService(repository)

	aliceID, _ := createUserAndDevice(t, pool)
	bobID, bobDeviceID := createUserAndDevice(t, pool)
	charlieID, _ := createUserAndDevice(t, pool)
	outsiderID, _ := createUserAndDevice(t, pool)

	direct, err := service.Create(context.Background(), aliceID, conversations.CreateRequest{
		Type:           conversations.TypeDirect,
		ParticipantIDs: []string{bobID},
	})
	if err != nil {
		t.Fatal("create direct conversation:", err)
	}
	assertConversation(t, direct, conversations.TypeDirect, aliceID, map[string]string{
		aliceID: "owner",
		bobID:   "member",
	})

	group, err := service.Create(context.Background(), aliceID, conversations.CreateRequest{
		Type:           conversations.TypeGroup,
		ParticipantIDs: []string{bobID, charlieID},
	})
	if err != nil {
		t.Fatal("create group conversation:", err)
	}
	assertConversation(t, group, conversations.TypeGroup, aliceID, map[string]string{
		aliceID:   "owner",
		bobID:     "member",
		charlieID: "member",
	})

	conversationsForAlice, err := service.List(context.Background(), aliceID)
	if err != nil || len(conversationsForAlice) != 2 {
		t.Fatalf("alice conversations = %d, %v; want 2", len(conversationsForAlice), err)
	}
	conversationsForCharlie, err := service.List(context.Background(), charlieID)
	if err != nil || len(conversationsForCharlie) != 1 ||
		conversationsForCharlie[0].ID != group.ID {
		t.Fatalf("charlie conversations = %+v, %v; want only group", conversationsForCharlie, err)
	}

	details, err := service.Get(context.Background(), aliceID, group.ID)
	if err != nil || len(details.Participants) != 3 {
		t.Fatalf("group details participants = %d, %v; want 3", len(details.Participants), err)
	}

	if _, err := pool.Exec(context.Background(), `
		UPDATE conversation_members
		SET left_at = NOW()
		WHERE conversation_id = $1 AND user_id = $2
	`, group.ID, bobID); err != nil {
		t.Fatal("mark group participant as left:", err)
	}
	conversationsForBob, err := service.List(context.Background(), bobID)
	if err != nil || len(conversationsForBob) != 1 ||
		conversationsForBob[0].ID != direct.ID {
		t.Fatalf("bob conversations after leaving group = %+v, %v; want only direct", conversationsForBob, err)
	}
	if _, err := service.Get(context.Background(), bobID, group.ID); !errors.Is(err, conversations.ErrForbidden) {
		t.Fatalf("left participant Get() error = %v, want %v", err, conversations.ErrForbidden)
	}

	details, err = service.Get(context.Background(), aliceID, group.ID)
	if err != nil || len(details.Participants) != 2 {
		t.Fatalf("group details after leave = %+v, %v; want two active participants", details, err)
	}
	if _, err := service.Get(context.Background(), outsiderID, group.ID); !errors.Is(err, conversations.ErrForbidden) {
		t.Fatalf("outsider Get() error = %v, want %v", err, conversations.ErrForbidden)
	}
	directory, err := service.GetDirectKeyDirectory(context.Background(), aliceID, direct.ID)
	if err != nil || directory.ConversationID != direct.ID ||
		directory.Recipient.UserID != bobID || directory.Recipient.DeviceID != bobDeviceID ||
		directory.Recipient.IdentityKeyPublic == "" || directory.Recipient.EncryptionKeyPublic == "" ||
		directory.Recipient.IdentityFingerprint == "" || directory.Recipient.EncryptionFingerprint == "" {
		t.Fatalf("direct key directory = %+v, %v", directory, err)
	}
	if _, err := service.GetDirectKeyDirectory(context.Background(), aliceID, group.ID); !errors.Is(err, conversations.ErrUnsupportedKeyDirectory) {
		t.Fatalf("group key directory error = %v, want %v", err, conversations.ErrUnsupportedKeyDirectory)
	}
	if _, err := service.GetDirectKeyDirectory(context.Background(), outsiderID, direct.ID); !errors.Is(err, conversations.ErrForbidden) {
		t.Fatalf("outsider key directory error = %v, want %v", err, conversations.ErrForbidden)
	}
	secondEncryptionKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate second test encryption key:", err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO devices (
			id, user_id, device_name, identity_key_public, encryption_key_public, registration_id
		)
		VALUES (gen_random_uuid(), $1, 'second test device', $2, $3, 2)
	`, bobID, make([]byte, 32), secondEncryptionKey.PublicKey().Bytes()); err != nil {
		t.Fatal("add second active recipient device:", err)
	}
	if _, err := service.GetDirectKeyDirectory(context.Background(), aliceID, direct.ID); !errors.Is(err, conversations.ErrMultipleRecipientDevices) {
		t.Fatalf("multiple recipient devices error = %v, want %v", err, conversations.ErrMultipleRecipientDevices)
	}
	if _, err := pool.Exec(context.Background(), `
		UPDATE devices SET revoked_at = NOW()
		WHERE user_id = $1 AND registration_id = 2
	`, bobID); err != nil {
		t.Fatal("revoke second recipient device:", err)
	}
	if _, err := pool.Exec(context.Background(), `
		UPDATE devices SET encryption_key_public = NULL WHERE id = $1
	`, bobDeviceID); err != nil {
		t.Fatal("remove recipient encryption key:", err)
	}
	if _, err := service.GetDirectKeyDirectory(context.Background(), aliceID, direct.ID); !errors.Is(err, conversations.ErrKeyDirectoryUnavailable) {
		t.Fatalf("missing recipient key error = %v, want %v", err, conversations.ErrKeyDirectoryUnavailable)
	}
	if _, err := pool.Exec(context.Background(), `
		UPDATE users SET disabled_at = NOW() WHERE id = $1
	`, outsiderID); err != nil {
		t.Fatal("disable conversation participant:", err)
	}
	if _, err := service.Create(context.Background(), aliceID, conversations.CreateRequest{
		Type:           conversations.TypeDirect,
		ParticipantIDs: []string{outsiderID},
	}); !errors.Is(err, conversations.ErrInvalidParticipants) {
		t.Fatalf("disabled participant Create() error = %v, want %v",
			err, conversations.ErrInvalidParticipants)
	}
	if _, err := service.Get(context.Background(), aliceID, newTestUUID(t, pool)); !errors.Is(err, conversations.ErrNotFound) {
		t.Fatalf("missing conversation Get() error = %v, want %v", err, conversations.ErrNotFound)
	}

	missingParticipantID := newTestUUID(t, pool)
	if _, err := service.Create(context.Background(), aliceID, conversations.CreateRequest{
		Type:           conversations.TypeDirect,
		ParticipantIDs: []string{missingParticipantID},
	}); !errors.Is(err, conversations.ErrInvalidParticipants) {
		t.Fatalf("missing participant Create() error = %v, want %v", err, conversations.ErrInvalidParticipants)
	}
}

func assertConversation(
	t *testing.T,
	conversation conversations.Conversation,
	conversationType, creatorID string,
	expectedRoles map[string]string,
) {
	t.Helper()
	if conversation.ID == "" || conversation.Type != conversationType ||
		conversation.CreatedBy != creatorID || conversation.GroupEpoch != 0 ||
		conversation.LastMessageSeq != 0 || len(conversation.Participants) != len(expectedRoles) {
		t.Fatalf("conversation metadata = %+v", conversation)
	}
	for _, participant := range conversation.Participants {
		if expectedRoles[participant.UserID] != participant.Role {
			t.Errorf("participant %s role = %q, want %q",
				participant.UserID, participant.Role, expectedRoles[participant.UserID])
		}
		delete(expectedRoles, participant.UserID)
	}
	if len(expectedRoles) != 0 {
		t.Fatalf("missing participants/roles: %+v", expectedRoles)
	}
}
